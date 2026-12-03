// Package daytask 编排每日考勤记录的三个定时任务（design D22 时间表，任务 8.4 / 8.4b / 8.4c）。
//
// 三个任务都只做取数与分批，写每日记录全部调用 service/daily 的共用函数：
//   - 预建（Prebuild）：每天 00:05（`0 5 0 * * *`）先同步考勤组与班次镜像，再为各考勤组的
//     需打卡成员预建当天记录；
//   - 排班刷新（RefreshShifts）：每小时 :15、:45（`0 15,45 * * * *`）只处理排班制（group_type=2）
//     考勤组的需打卡成员；班次变了才刷新快照（由 daily 判断），当天缺记录时补预建；
//   - 每日对账（Reconcile）：每天 04:10（`0 10 4 * * *`）先回填 emp_id=0 的流水，再对各考勤组的
//     需打卡成员重拉最近 7 天 + 今天的排班与 user_tasks，刷新快照与归属；今天缺记录时补预建。
//
// 另提供管理端手动重拉（Repull，任务 8.4d）：同步镜像 → 补拉区间内 user_flows 入库 → 与每日对账同一段
// 重拉与重算，可选「强制按当前班次刷新快照」（只允许当前考勤周期，design D6 / D22）。
//
// 取数口径（design D22、spec「预建与排班刷新」）：
//   - 成员来自飞书 groups/{id}/list_user，member_clock_type=1（只需打卡）；不在任何考勤组、
//     无需打卡的成员不建记录；
//   - 排班来自 user_daily_shifts，按应用按每批 ≤50 人查询；查不到某个人的行按「未排班」处理；
//   - 员工身份（EmpID / 租户）由 empcap 的批量只读接口一次解析（plugin.go 注入），不逐人查目录；
//   - 休息日与未排班照建、创建即已完成，由 daily 的预建负责。
//
// 失败口径（design D16、D22）：
//   - 预建：某个应用镜像同步失败时用它现有镜像继续并告警；某个飞书接口重试用尽（首次 + 3 次、
//     间隔 30 秒）只跳过对应部分并告警；
//   - 排班刷新：任何失败只记日志、等下一轮，不告警、不返回错误；
//   - 每日对账：某个应用失败只跳过该应用失败的部分，其余照常；全部应用对完后对失败的应用发一条告警，
//     并返回错误让宿主把这一轮记为失败；
//   - 预建只有数据库读写失败才让任务失败（返回错误，由宿主记为任务失败）。
//
// 三个任务都不做主节点判断：插件按单节点部署设计，宿主托管任务按单实例执行（见 service/cron）。
package daytask

import (
	"context"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/opsalert"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
	"lina-plugin-linapro-attend/backend/internal/service/larksvc"
	"lina-plugin-linapro-attend/backend/internal/service/period"
	"lina-plugin-linapro-attend/backend/internal/service/shiftsync"
)

const (
	// batchSize 是单次排班查询的人数上限（design D22「每 50 人查一次当天排班」）。
	batchSize = 50
	// retryTimes 是单个飞书接口失败后的最多重试次数（不含首次调用），与 shiftsync 同一口径。
	retryTimes = 3
	// defaultRetryDelay 是两次重试之间的固定间隔。
	defaultRetryDelay = 30 * time.Second
	// RepullMaxDays 是手动重拉单次区间的天数上限（含两端，design D22「手动重拉」）。
	RepullMaxDays = 31
	// RepullMaxEmployees 是手动重拉一次最多指定的工号数；不指定表示全体。
	RepullMaxEmployees = 200
)

// groupType 是飞书考勤组类型，取值与飞书 group_type 一致（design D16）。
//
// 一期只有固定班制与排班制；自由班次（3）不在本插件范围内，不单独定义常量。
type groupType int

const (
	// groupTypeScheduled 是排班制：排班刷新只处理这类考勤组的需打卡成员。
	groupTypeScheduled groupType = 2
)

// Service 编排预建、排班刷新、每日对账三个定时任务与管理端手动重拉。
type Service interface {
	// Prebuild 执行一轮考勤日预建（每天 00:05）。
	//
	// 步骤固定：同步考勤组与班次镜像 → 从镜像列出各应用的考勤组 → 逐组查需打卡成员
	// （member_clock_type=1）→ 每 50 人查一次当天排班 → 调「按人预建」。
	// 飞书接口失败按 design D16 / D22 的重试与告警口径处理；只有数据库读写失败返回错误，
	// 由宿主把这一轮记为任务失败。
	Prebuild(ctx context.Context) (*PrebuildResult, error)

	// RefreshShifts 执行一轮排班刷新（每小时 :15、:45）。
	//
	// 只处理排班制（group_type=2）考勤组的需打卡成员，查今天与昨天的排班；下班窗口尚未关闭的记录
	// 才刷新快照，班次没变不写；当天没有记录的人当场补预建。任何失败只记日志、等下一轮：
	// 不返回错误，由宿主把这一轮记为成功。
	RefreshShifts(ctx context.Context) (*RefreshResult, error)

	// Reconcile 执行一轮每日对账（每天 04:10）。
	//
	// 步骤固定：回填最近 7 天 emp_id=0 的流水（员工目录不可用时跳过）→ 从镜像列出各应用的考勤组 →
	// 逐组查需打卡成员 → 每 50 人一次查最近 7 天 + 今天的排班与 user_tasks → 逐人逐日调「刷新排班快照」
	// （班次 id 没变就保留原快照）与「刷新归属」；今天缺记录时调「按人预建」，过去几天只更新已有记录。
	// 不同步镜像（预建负责）、不把窗口已关的记录标为已完成（窗口关闭结算负责）。
	// 某个应用失败不影响其他应用；有应用失败时告警并返回错误，统计仍随结果返回。
	Reconcile(ctx context.Context) (*ReconcileResult, error)

	// Repull 执行一次管理端「按日期区间重拉」（任务 8.4d，design D22「手动重拉」）。
	//
	// 步骤固定：同步考勤组与班次镜像（失败的应用用现有镜像继续）→ 从镜像列出全部考勤组、逐组查需打卡成员 →
	// 只保留属于 in.TenantID、且在 in.EmployeeNos 内（为空表示全体）的成员 → 每 50 人一批：补拉区间内的
	// user_flows 按 record_id 幂等入库，再与每日对账走同一段「刷新排班快照 → 今天缺行补建 → 刷新归属」。
	// in.Force 为 true 时刷新快照不比较班次 id、一律按当前镜像重写（D5「快照不追溯」的唯一例外）。
	// 过去几天缺记录只计数、不新建（与每日对账一致）。
	//
	// 入参校验失败返回业务错误、不做任何写入：开始晚于结束（CodeRepullRangeInvalid）、结束晚于今天
	// （CodeRepullFutureDate）、超过 RepullMaxDays 天（CodeRepullRangeTooLong）、工号超过 RepullMaxEmployees 个
	// （CodeRepullTooManyEmployees）、强制刷新但区间不全在当前考勤周期内（CodeRepullForceOutsidePeriod）。
	// 飞书或写库的部分失败不让整个请求失败：失败的应用与原因列在结果的 Failures 里；只有读镜像失败返回错误。
	// 不发运维告警（操作者在页面上直接看到结果）。
	Repull(ctx context.Context, in RepullInput) (*RepullResult, error)

	// PrebuildMember 为一名刚同步进员工目录的员工预建当天记录（入职事件，任务 8.4e，design D22「入职事件」）。
	//
	// 不跑一整轮预建：只枚举 in.AppID 的各考勤组需打卡成员（member_clock_type=1），in.LarkUserID 不在其中时
	// 不建、结果的 Member 为 false；在其中时单人查当天排班，拼入参调「按人预建」，结果的 Outcome 即其返回值。
	// 已有记录不覆盖（PrebuildExists），班次镜像缺行、默认班次 "9" 沿用「按人预建」的口径（PrebuildSkipped）。
	// 飞书接口重试用尽（含有考勤组读不到、无法确认是不是需打卡成员）时本次不建、发 KindPrebuildSkipped 告警，
	// 不返回错误；只有读镜像或写库失败返回错误。
	PrebuildMember(ctx context.Context, in MemberInput) (MemberResult, error)
}

// MemberInput 是一次入职预建的入参。
type MemberInput struct {
	// AppID 是推送入职事件的飞书应用 app_id。
	AppID string
	// LarkUserID 是该员工在此应用的飞书 user_id（取自员工同步结果）。
	LarkUserID string
	// Employee 是员工同步后读回的身份（EmpID / 租户）。
	Employee Employee
}

// MemberResult 是一次入职预建的结果。
type MemberResult struct {
	// Member 为 true 表示该员工是此应用某考勤组的需打卡成员；为 false 时没有建记录。
	Member bool
	// Outcome 是「按人预建」的结果；Member 为 false 或排班查询失败时为 PrebuildSkipped。
	Outcome daily.PrebuildOutcome
}

// Employee 是一个飞书 user_id 解析出的员工身份。
type Employee struct {
	// EmpID 是员工内部 EmpID，写进每日记录。
	EmpID int64
	// TenantID 是员工所属租户，写进每日记录做租户隔离。
	TenantID int
	// EmployeeNo 是员工工号，手动重拉按它筛选指定人员。
	EmployeeNo string
}

// userResolver 把一批飞书 user_id 解析为某个应用下的员工身份。
//
// 生产实现走 empcap 的两个批量只读接口（plugin.go 注入）：一次查询覆盖整批，不逐人查目录。
// 解析不到的成员不出现在返回的映射里，调用方据此跳过（不建记录）。
type userResolver func(ctx context.Context, appID string, userIDs []string) (map[string]Employee, error)

// store 读取考勤组镜像，生产实现走 DAO。
type store interface {
	// LoadGroups 读取未删除的考勤组镜像；groupTypes 为空表示不限组类型。
	//
	// 镜像表按应用归属、不分租户，软删除由 GoFrame 自动过滤（design D16）。
	LoadGroups(ctx context.Context, groupTypes []int) ([]*entity.Group, error)
}

// PrebuildResult 是一轮预建的统计，计数单位是人。
type PrebuildResult struct {
	// Groups 是本次枚举到的考勤组数。
	Groups int
	// Members 是各考勤组需打卡成员数，跨组去重。
	Members int
	// Created 是实际新建的每日记录数。
	Created int
	// Existing 是本来就有记录、本次未改动的人数。
	Existing int
	// Skipped 是这次没建的人数（排到默认班次 "9"、班次补不进镜像等）。
	Skipped int
}

// RefreshResult 是一轮排班刷新的统计，计数单位是人员 × 考勤日。
type RefreshResult struct {
	// Groups 是本次枚举到的排班制考勤组数。
	Groups int
	// Members 是这些考勤组的需打卡成员数，跨组去重。
	Members int
	// Rewritten 是班次变了、重写了快照并重算的记录数。
	Rewritten int
	// Unchanged 是班次没变、本次未写的记录数。
	Unchanged int
	// WindowClosed 是下班窗口已关、本轮不刷新的记录数。
	WindowClosed int
	// Skipped 是排到默认班次 "9" 或班次补不进镜像而跳过的记录数。
	Skipped int
	// Missing 是没有任何记录的考勤日数（昨天缺行的不在本任务补建）。
	Missing int
	// Prebuilt 是当天缺记录时当场补建的行数。
	Prebuilt int
}

// ReconcileResult 是一轮每日对账的统计；除注明外，计数单位是人员 × 考勤日。
type ReconcileResult struct {
	// BackfilledFlows 是回填了员工身份的流水行数。
	BackfilledFlows int
	// Groups 是本次枚举到的考勤组数。
	Groups int
	// Members 是各考勤组需打卡成员数（人），跨组去重。
	Members int
	// Rewritten 是班次变了、重写了快照并重算的记录数。
	Rewritten int
	// Unchanged 是班次没变、保留原快照的记录数。
	Unchanged int
	// Skipped 是排到默认班次 "9" 或班次补不进镜像而保留原样的记录数。
	Skipped int
	// MissingPast 是过去几天没有记录、按口径不新建的考勤日数。
	MissingPast int
	// Prebuilt 是今天缺记录、当场补建的行数。
	Prebuilt int
	// Attributed 是重写了上下班卡并重算的记录数。
	Attributed int
	// FailedApps 是本轮有部分没对完的应用 app_id，按处理顺序排列。
	FailedApps []string
}

// RepullInput 是一次手动重拉的入参。
type RepullInput struct {
	// TenantID 是发起重拉的管理员所在租户：只处理该租户的员工（数据范围，design D10）。
	TenantID int
	// From / To 是重拉的考勤日区间（含两端），只看日期部分。
	From time.Time
	To   time.Time
	// EmployeeNos 是指定的员工工号；为空表示该租户全体需打卡成员。
	EmployeeNos []string
	// Force 为 true 时强制按当前班次定义刷新区间内全部记录的快照（只允许当前考勤周期）。
	Force bool
}

// RepullResult 是一次手动重拉的统计；除注明外，计数单位是人员 × 考勤日。
type RepullResult struct {
	// From / To 是实际处理的考勤日区间（当天 0 点）。
	From time.Time
	To   time.Time
	// MirrorFailedApps 是镜像同步失败、改用现有镜像继续的应用 app_id。
	MirrorFailedApps []string
	// Members 是参与重拉的需打卡成员数（人，按应用计）。
	Members int
	// FetchedFlows 是从飞书补拉到的流水条数。
	FetchedFlows int
	// InsertedFlows 是本地原来没有、本次新写入的流水条数（按 record_id 幂等，已有的不动）。
	InsertedFlows int
	// Rewritten 是重写了快照并重算的记录数。
	Rewritten int
	// Unchanged 是班次没变、保留原快照的记录数（强制刷新时为 0）。
	Unchanged int
	// Skipped 是排到默认班次 "9" 或班次补不进镜像而保留原样的记录数。
	Skipped int
	// MissingPast 是过去几天没有记录、按口径不新建的考勤日数。
	MissingPast int
	// Prebuilt 是今天缺记录、当场补建的行数。
	Prebuilt int
	// Attributed 是重写了上下班卡并重算的记录数。
	Attributed int
	// NotFoundEmployeeNos 是指定了、但不在本租户任何考勤组需打卡成员里的工号，这些人没有重拉。
	NotFoundEmployeeNos []string
	// Failures 是没做完的部分，按应用列出原因；为空表示全部完成。
	Failures []RepullFailure
}

// RepullFailure 是手动重拉中一个应用没做完的部分。
type RepullFailure struct {
	// AppID 是飞书应用 app_id。
	AppID string
	// Reason 是失败原因，多条以「；」连接。
	Reason string
}

// flowStore 是每日对账回填 emp_id=0 流水与手动重拉补拉流水用到的读写，生产实现走 DAO。
type flowStore interface {
	// ListUnresolvedFlowUsers 列出 since 之后打卡、tenant_id=0 且 emp_id=0 的流水涉及的
	// (app_id, lark_user_id)，已去重；lark_user_id 为空的行无法解析，不返回。
	ListUnresolvedFlowUsers(ctx context.Context, since time.Time) ([]flowUser, error)
	// BackfillFlowEmployee 把一名飞书用户 since 之后仍未解析的流水补上员工与租户，返回改动的行数。
	//
	// 条件固定带 tenant_id=0 AND emp_id=0：已有员工的行一律不动，重复执行结果不变。
	BackfillFlowEmployee(ctx context.Context, user flowUser, emp Employee, since time.Time) (int, error)
	// InsertFlowsIgnore 批量写入流水，record_id 已存在的行跳过不改（ON CONFLICT DO NOTHING），返回新写入的行数。
	InsertFlowsIgnore(ctx context.Context, rows []*do.Flow) (int, error)
}

// flowUser 是一名未解析流水的飞书用户。
type flowUser struct {
	// appID 是推送流水的飞书应用 app_id。
	appID string
	// larkUserID 是飞书 user_id。
	larkUserID string
}

// serviceImpl 是 Service 的默认实现。
type serviceImpl struct {
	// lark 是飞书考勤接口的按应用路由层（共享客户端实例）。
	lark larksvc.Service
	// shifts 是考勤组与班次同步服务：预建的第一步先调它。
	shifts shiftsync.Service
	// daily 提供「按人预建」「刷新排班快照」「刷新归属」三个共用函数。
	daily daily.Service
	// users 把飞书 user_id 解析为员工身份。
	users userResolver
	// periods 计算租户的当前考勤周期：手动重拉校验强制刷新的区间。
	periods period.Service
	// alert 是运维告警出口：预建的镜像同步失败、接口重试用尽时告警。
	alert opsalert.Service
	// store 读取考勤组镜像。
	store store
	// flows 是每日对账回填 emp_id=0 流水的读写。
	flows flowStore
	// retryDelay 是飞书接口两次重试之间的间隔，生产固定为 30 秒。
	retryDelay time.Duration
	// now 返回当前时间，测试可替换。
	now func() time.Time
}

// 编译期断言：Service 只有一个实现。
var _ Service = (*serviceImpl)(nil)

// New 构造每日记录任务编排组件。
//
// lark、shifts、daily、periods 是插件注册期构造的共享实例，users 是员工身份解析，alert 是运维告警出口，
// 全部由调用方逐项传入，本函数不创建任何实例。任一依赖缺失时返回错误，由插件注册入口决定是否中止。
func New(
	lark larksvc.Service, shifts shiftsync.Service, dailySvc daily.Service,
	users userResolver, periods period.Service, alert opsalert.Service,
) (Service, error) {
	if lark == nil || shifts == nil || dailySvc == nil || users == nil || periods == nil {
		return nil, gerror.New("linapro-attend：每日记录任务缺少依赖（飞书路由层、镜像同步、每日记录服务、员工解析或考勤周期）")
	}
	return newService(lark, shifts, dailySvc, users, periods, alert, groupStoreDAO{}), nil
}

// newService 用给定 store 与外部依赖构造实现体，供同包测试注入替身与替换时钟。
func newService(
	lark larksvc.Service, shifts shiftsync.Service, dailySvc daily.Service,
	users userResolver, periods period.Service, alert opsalert.Service, st store,
) *serviceImpl {
	return &serviceImpl{
		lark:       lark,
		shifts:     shifts,
		daily:      dailySvc,
		users:      users,
		periods:    periods,
		alert:      alert,
		store:      st,
		flows:      flowStoreDAO{},
		retryDelay: defaultRetryDelay,
		now:        time.Now,
	}
}
