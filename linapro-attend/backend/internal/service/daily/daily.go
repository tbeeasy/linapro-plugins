// Package daily 装配、判定并写回每日考勤记录（任务 5.2～5.9、8.4f）。
//
// 写每日记录的入口有六个（design D22），它们共用三个写入函数与一段判定，职责互不越界：
//
//   - 预建（Prebuild）：只插入新行，按排班三态写班次快照与初值，已有行一律不动；
//   - 刷新排班快照（RefreshSnapshot）：班次 id 变了或强制刷新时按当前镜像重写快照并重算；
//   - 刷新归属（RefreshAttribution）：只写上下班卡、打卡时间、外勤标记、备注与判定结果，
//     改不到班次快照；考勤日缺行时调用预建补建，再把标记推迟或丢弃；
//   - 判定（judgeRow）：只读本行快照、前一天记录与已通过单据，三条路径共用。
//
// 另提供审批后的批量重算 Rejudge（任务 6.3，design D18）：单据审批结果变化后，按已有每日记录的
// 班次快照在本机重算受影响的日期，与归属写入共用同一段判定，不调飞书。
//
// 另提供窗口关闭结算 SettleUndecided（任务 5.8）：扫描下班打卡窗口已关闭、仍待处理的记录，
// 先重拉这批人的排班与 user_tasks（复用「刷新排班快照」与「刷新归属」），再只把判定状态为 0
// （未判定）的一端结算为缺卡，已有结论的一端不变。「已完成」不冻结结果——任何新打卡都会让
// 归属 worker 重算，所以结算结果之后仍可能被补卡等改写。
//
// 本组件调的外部依赖都是注入的：班次镜像缺行时按 id 补拉飞书班次（shiftSource）、结算前重拉用的
// 飞书查询（taskSource）与员工到飞书 user_id 的解析（larkUserResolver）、运维告警（opsalert）；
// 数据访问集中在 store 接口后面。其余输入全部来自入参（user_tasks 结果与标记）。
package daily

import (
	"context"
	"time"

	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/opsalert"
	"lina-plugin-linapro-attend/backend/internal/service/attribution"
)

// Service 装配、判定并写回每日考勤记录。
type Service interface {
	// Prebuild 为一批人预建考勤日的每日记录（design D22 ①）。
	//
	// 只插入、不覆盖，因此不需要行锁；返回值与 inputs 等长、按下标对应，标明新建、已存在或
	// 这次没建（排到默认班次 "9"、班次补不进镜像）。读写出错返回错误，此时没有任何行被写入。
	Prebuild(ctx context.Context, inputs []PrebuildInput) ([]PrebuildOutcome, error)

	// RefreshSnapshot 按排班结果刷新每日记录的班次快照并重算（design D22 ②）。
	//
	// 班次 id 没变且不强制刷新时不动；变了（含未排班变有班、有班变休息）或强制刷新时按当前镜像
	// 重写快照再重算。补拉不到班次时保留原快照、记告警、等下一次。已有记录缺失的人不做处理
	// （缺行由预建负责，见 8.4c）。入参带 OnlyIfWindowOpen 时下班窗口已关的记录本轮不刷新
	// （排班刷新任务的约束，见 8.4c）。
	RefreshSnapshot(ctx context.Context, inputs []SnapshotInput) ([]SnapshotOutcome, error)

	// RefreshAttribution 把一批员工在 user_tasks 里的归属写进已有每日记录并重算（design D22 ③）。
	//
	// 是 affiliation worker 的写入契约（attribution.DailyWriter）实现。subjects 中每个元素是一名
	// 员工的一个待归属考勤日；返回值与 subjects 等长、按下标对应：
	//   - nil：归属已写入；
	//   - attribution.ErrSubjectPostponed：记录刚被预建补上，本次没写归属，标记应推迟到下一轮；
	//   - attribution.ErrSubjectDropped：预建判定这个人当天不应有记录，标记应移出队列；
	//   - 其他错误：读写出错，worker 按失败推迟。
	// 只写归属列，绝不改班次快照、班次 id、应上下班时间。
	RefreshAttribution(ctx context.Context, subjects []attribution.Subject) []error

	// Rejudge 重算一名员工在 [from, to]（按考勤日，含两端）内已有的每日记录（任务 6.3，design D18）。
	//
	// 用途：请假 / 弹性调休单据的审批结果变化后，让每日记录的单据覆盖与判定跟上。调用方按
	// [单据开始日期 − 1, 单据结束日期] 传入（跨天班的下班端可能落在前一天）。
	// 固定 4 次数据库交互，与日期数无关：加锁读取区间 1 次（按 id 升序 FOR UPDATE，读回最新行）、
	// 读范围前一天记录 1 次（晚走晚到要用）、读单据 1 次、整行覆盖 upsert 1 次（没有可重算的行时不写）。
	// 全部步骤在同一个事务里，判定一律基于加锁后读到的最新行重算（design D22「行锁」）。
	// 跳过规则：没有每日记录的日期不建；班次快照不完整的待处理记录不动，留给后续打卡与每日对账；
	// 只因窗口未关而待处理的记录照常重算（2026-11-24 用户修正）；休息日 / 未排班不受单据影响，不动。
	// 只在本机计算，不调飞书。from 晚于 to 时返回空结果；读写失败返回错误，已提交的单据状态不受影响。
	Rejudge(ctx context.Context, tenantID int, empID int64, from, to time.Time) (*RejudgeResult, error)

	// SettleUndecided 把下班打卡窗口已关闭、仍待处理的记录中未判定的一端结算为缺卡（任务 5.8）。
	//
	// 结算前先重拉这批人的排班与 user_tasks（design D22「窗口关闭结算的口径」）：重拉后仍没打卡的
	// 一端记缺卡，已有结论的一端与覆盖类型、单据号不动；重拉后新窗口还没关的记录保持待处理。
	// 飞书调用全部在行锁事务之外，与重拉人数相关的调用按每 50 人一批。
	// 结算后记录置为已完成；「已完成」不冻结结果，补卡等任何新打卡都会让归属 worker 重新整行重算。
	SettleUndecided(ctx context.Context) (*SettleResult, error)
}

// shiftSource 按 id 取班次详情：先查镜像，镜像缺行就按 id 调飞书补进镜像（design D22 ①）。
//
// 生产实现是 shiftsync.Service；预建与排班刷新都只在镜像缺行时用它，属于罕见路径。
type shiftSource interface {
	LoadShift(ctx context.Context, appID, shiftID string) (*entity.Shift, error)
}

// taskSource 是窗口关闭结算重拉时用到的最小飞书能力：查排班与查打卡结果。
//
// 生产实现是 larksvc.Service（按应用路由共享客户端）；测试注入替身，便于构造限流与其他错误的场景。
// 只声明重拉用到的两个方法，不把整个飞书路由层塞进本组件。
type taskSource interface {
	// QueryUserDailyShifts 按人批量查询排班，日期为 yyyyMMdd 整数。
	QueryUserDailyShifts(ctx context.Context, appID string, userIDs []string, dateFrom, dateTo int) ([]larkattend.UserDailyShift, error)
	// QueryUserTasks 按人批量查询打卡结果（上下班卡归属），日期为 yyyyMMdd 整数。
	QueryUserTasks(ctx context.Context, appID string, userIDs []string, dateFrom, dateTo int) (*larkattend.UserTaskQueryResult, error)
}

// larkUserResolver 把一批员工 EmpID 解析为某个飞书应用下的 user_id。
//
// 每日记录只带内部 EmpID，而 user_tasks 与排班接口都要飞书 user_id。生产实现走 employee-core 的
// 身份映射（plugin.go 注入）；解析不到的员工不出现在返回的映射里，调用方据此跳过这人的重拉。
type larkUserResolver func(ctx context.Context, appID string, empIDs []int64) (map[int64]string, error)

// RejudgeResult 是一次批量重算的结果。
type RejudgeResult struct {
	// Loaded 是范围内读到的已有每日记录数。
	Loaded int
	// Rewritten 是实际重算并写回的记录数。
	Rewritten int
	// Skipped 是因待处理、休息 / 未排班或快照不完整而跳过的记录数。
	Skipped int
}

// SettleResult 是一次窗口关闭结算的结果。
type SettleResult struct {
	// Scanned 是本轮读到的待处理记录数。
	Scanned int
	// Requeried 是结算前实际重拉了排班与打卡归属的记录数。
	Requeried int
	// Deferred 是因飞书瞬时故障（限流等）留到下一轮的记录数，本轮不结算。
	Deferred int
	// Marked 是实际结算为缺卡的记录数。
	Marked int64
}

// serviceImpl 是 Service 的默认实现。
type serviceImpl struct {
	// store 是每日记录判定所需的批量读写入口。生产实现走 DAO，测试注入替身。
	store store
	// shifts 在班次镜像缺行时按 id 补拉；为 nil 时预建与排班刷新遇到缺行就跳过并告警。
	shifts shiftSource
	// lark 是窗口关闭结算重拉时查询排班与打卡结果的入口；与 users 任一为 nil 时跳过重拉。
	lark taskSource
	// users 把员工 EmpID 解析为飞书 user_id；为 nil 时跳过重拉。
	users larkUserResolver
	// alert 是运维告警出口；为 nil 时只写 WARN 日志（见 alertRepullFailed）。
	alert opsalert.Service
	// now 返回当前时间，测试可替换。
	now func() time.Time
}

// 编译期断言：Service 只有一个实现。
var _ Service = (*serviceImpl)(nil)

// New 构造每日记录服务。
//
// 数据访问固定使用本插件的 DAO；shifts 是插件注册期构造的班次同步服务（镜像缺行补拉），
// lark 与 users 是窗口关闭结算重拉用的飞书查询与身份解析，alert 是运维告警出口。
// 全部由调用方传入，本函数不创建实例；lark / users / alert 为 nil 时对应能力退化为跳过。
func New(shifts shiftSource, lark taskSource, users larkUserResolver, alert opsalert.Service) Service {
	return newService(dailyStoreDAO{}, shifts, lark, users, alert)
}

// newService 用给定 store 与外部依赖构造实现体，供同包测试注入替身与替换时钟。
func newService(
	st store, shifts shiftSource, lark taskSource, users larkUserResolver, alert opsalert.Service,
) *serviceImpl {
	return &serviceImpl{store: st, shifts: shifts, lark: lark, users: users, alert: alert, now: time.Now}
}
