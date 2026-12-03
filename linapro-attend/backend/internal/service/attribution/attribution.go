// Package attribution 是打卡流水的归属 worker：把 Redis 待归属标记换成飞书 user_tasks 的归属结果，
// 交给每日记录写入（design D3「队列读写与重试口径」）。
//
// 一轮处理（由 service/cron 每分钟触发一次 Run）：
//  1. 用 pendingq.FetchDue 取分数已到期的标记，单轮最多 fetchLimit 条；
//  2. 反解 member，格式非法的移出并告警；
//  3. 按（应用, 考勤日）分组、按人去重，每批 ≤50 人，用标记里的 lark_user_id 调 user_tasks，
//     日期区间为「考勤日前一天 ~ 考勤日」（跨天班的卡可能归到前一天）；
//  4. 把结果交给 DailyWriter 写每日记录并重算；
//  5. 收尾：成功与需移出的标记「分数没变才删」，失败的标记「分数没变才推迟」到 now + 固定推迟时长。
//
// 失败与放弃（design D3）：
//   - 失败 = 整批调 user_tasks 出错（限流重试用尽、网络、取 token 失败），或某人的每日记录写入出错；
//     批内只有写入失败的人被推迟，其他人照常移除；
//   - 推迟时长固定（pendingq.Config.RetryDelay，默认 30 秒），不分层级、不翻倍：标记里没有失败次数，
//     也不另建计数结构；
//   - 失败时如果当前时间已超出该标记考勤日的实时归属范围（只含考勤日当天，即到了考勤日次日 0 点），
//     不再推迟，移出并告警，交给每日对账；成功的标记不受此限制（补卡带来的旧考勤日照常处理）；
//   - 能确定是单人永久错误的直接移出并告警：飞书判为无效 / 无权限的 user_id；整批永久错误
//     （应用已不在配置里）整批移出。
//
// Redis 故障（design D15）：Redis 是硬依赖，未配置时插件注册即失败；运行中读取失败时整轮静默跳过、
// 不返回错误，只在「可用 → 不可用」时记一次告警、恢复时记一次信息，避免每轮刷一条。
//
// 本组件只编排，不直接读写 Redis 与数据库：队列原语在 internal/pendingq，飞书调用在 larksvc，
// 每日记录的装配与判定在 DailyWriter 的实现里（任务 5.2～5.6）。
package attribution

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"

	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/pendingq"
	"lina-plugin-linapro-attend/backend/internal/service/larksvc"
)

// fetchLimit 是单轮最多读取的到期标记数。
//
// 取 500：单租户约 488 人，早高峰一分钟内打卡的人通常少于此，正常情况下一轮能取完全部到期标记；
// 500 条按 50 人一批最多 10 批 user_tasks 调用，正常耗时远小于 1 分钟的 tick。积压（例如飞书长时间故障后
// 恢复）时剩余标记仍是到期状态，下一轮按分数先后继续取，不会饿死。
const fetchLimit = 500

// Service 是归属 worker。
type Service interface {
	// Run 执行一轮归属并返回本轮统计。
	//
	// 不返回错误：运行中 Redis 不可用时 Skipped 为 true（design D15）；飞书或写入失败只影响
	// 对应标记的推迟与移出，结果体现在统计里，原因写日志。调用方（定时任务）无需区分处理。
	Run(ctx context.Context) RoundResult
}

// DailyWriter 把一批员工的 user_tasks 归属结果写入每日记录，并触发这些员工这些考勤日的本地重算。
//
// 由每日记录服务实现（service/daily 的 RefreshAttribution）；worker 只依赖这个契约。
type DailyWriter interface {
	// RefreshAttribution 把一批员工的归属写进已有每日记录（design D22 ③）。
	//
	// subjects 中每个元素是一名员工的一个待归属考勤日；返回值必须与 subjects 等长、按下标对应：
	//   - nil：该员工归属已写入；
	//   - ErrSubjectPostponed（可 errors.Is 判断）：记录刚被「按人预建」补上，本轮没写归属，
	//     标记推迟到下一轮；
	//   - ErrSubjectDropped（可 errors.Is 判断）：预建判定该员工该考勤日不应有记录（不在考勤组、
	//     排到默认班次 "9"、班次补不到），标记移出队列、不重试；
	//   - 其他错误：读写出错，按失败推迟。
	// 整批无法写入（例如数据库不可用）时给每个元素填同一个错误即可。subjects 为空时返回空切片。
	RefreshAttribution(ctx context.Context, subjects []Subject) []error
}

// ErrSubjectPostponed 表示每日记录刚被补建、本轮没有写入归属，worker 应把标记推迟到下一轮。
var ErrSubjectPostponed = errors.New("linapro-attend：每日记录刚补建，下一轮再归属")

// ErrSubjectDropped 表示该员工该考勤日不应有每日记录（不在考勤组、无需打卡、排到默认班次 "9"、
// 班次补不到），worker 应把标记移出队列而不是无限推迟（spec「待归属标记与批量归属」）。
var ErrSubjectDropped = errors.New("linapro-attend：该考勤日不应有每日记录，标记移出")

// Subject 是交给 DailyWriter 的一名员工的归属输入。
type Subject struct {
	// Marker 是触发本次归属的待归属标记：EmpID 定员工与租户，WorkDate 是打卡日。
	Marker pendingq.Marker
	// Tasks 是该员工在「WorkDate 前一天 ~ WorkDate」的 user_tasks 结果，可能 0~2 条（每个考勤日一条）；
	// 飞书没有返回该员工时为空。每条的 Day 是飞书给出的归属日，写入方据此定位每日记录。
	Tasks []larkattend.UserTask
}

// Config 是 worker 的纯值配置。
type Config struct {
	// RetryDelay 是失败标记的固定推迟时长；非正数时用 pendingq.DefaultRetryDelay（30 秒）。
	RetryDelay time.Duration
}

// RoundResult 是一轮归属的统计，计数单位是标记（员工 × 考勤日）。
type RoundResult struct {
	// Skipped 为 true 表示运行中 Redis 不可用，本轮未处理任何标记。
	Skipped bool
	// Fetched 是本轮读到的到期标记数。
	Fetched int
	// Batches 是本轮调用 user_tasks 的批数。
	Batches int
	// Succeeded 是归属并写入成功的标记数。
	Succeeded int
	// Failed 是失败的标记数（含随后被推迟与因超出实时范围被放弃的）。
	Failed int
	// Postponed 是实际推迟的标记数；处理期间被新打卡刷新过分数的不计入。
	Postponed int
	// Dropped 是移出队列且未成功归属的标记数：格式非法、单人永久错误、整批永久错误、超出实时范围。
	Dropped int
}

// serviceImpl 是 Service 的默认实现。
type serviceImpl struct {
	// lark 是飞书考勤接口的按应用路由层（共享客户端实例）。
	lark larksvc.Service
	// queue 是待归属队列（共享 Redis 连接池）。
	queue *pendingq.Queue
	// writer 写每日记录并触发重算。
	writer DailyWriter
	// retryDelay 是失败标记的固定推迟时长。
	retryDelay time.Duration
	// now 返回当前时间，测试可替换。
	now func() time.Time
	// redisDown 记录上一轮是否因 Redis 不可用而跳过，用于只在状态切换时记日志。
	redisDown atomic.Bool
}

// 编译期断言：Service 只有一个实现。
var _ Service = (*serviceImpl)(nil)

// New 构造归属 worker。
//
// lark、queue 是插件注册期构造的共享实例；writer 是每日记录写入服务。三者都由调用方逐项传入，
// 本函数不创建任何服务实例。任一依赖为 nil 时返回错误，由插件注册入口决定是否中止。
// queue 未配置 Redis（降级状态）不算缺失：worker 照常构造，每轮静默跳过。
func New(lark larksvc.Service, queue *pendingq.Queue, writer DailyWriter, cfg Config) (Service, error) {
	if lark == nil || queue == nil || writer == nil {
		return nil, gerror.New("linapro-attend：归属 worker 缺少依赖（飞书客户端、待归属队列或每日记录写入）")
	}
	return newService(lark, queue, writer, cfg), nil
}

// newService 构造实现体，供同包测试替换时钟。
func newService(lark larksvc.Service, queue *pendingq.Queue, writer DailyWriter, cfg Config) *serviceImpl {
	retryDelay := cfg.RetryDelay
	if retryDelay <= 0 {
		retryDelay = pendingq.DefaultRetryDelay
	}
	return &serviceImpl{
		lark:       lark,
		queue:      queue,
		writer:     writer,
		retryDelay: retryDelay,
		now:        time.Now,
	}
}
