// Package ledger 是假期余额台账（design D19，2026-11-24 决策 21~31）。
//
// 三张表：
//   - leave_balance：年假（入职周年一期，单位天）与病假（考勤周期一期，单位小时）的余额台账；
//   - comp_grant：调休额度（单位天），加班单审批通过后自动发放，或 HR 手工发放；
//   - leave_deduction：一张需要扣额度的请假单一行，预占 → 已扣；单据表不加任何额度列。
//
// 余额口径：剩余 = 已发放（granted + adjust，调休为 days）− 已用（used / used_days）− 预占
// （同一额度行下状态为预占的扣减 amount 之和）。审批中的单据在提交时插入预占，所以会占住额度。
//
// 事务约定：本组件的写方法都**必须在调用方的事务里调用**（调用方用 dao.Xxx.Transaction 闭包开事务，
// 把闭包收到的 ctx 传进来；GoFrame 按 ctx 传递事务，本组件的 DAO 调用自动加入同一事务）。本组件自己不开事务，
// 这样「单据状态条件更新 + 额度变化」才能原子提交（决策 19）。读额度行时加行锁（FOR UPDATE），
// 防止两张单据同时审批通过时重复扣同一行。
//
// 本组件只管额度，不管单据状态与时间重叠；后者在单据写入与审批同步组件里。
package ledger

import (
	"context"
	"time"

	"lina-plugin-linapro-attend/backend/internal/docenum"
)

// 调休额度发放规则（决策 26）。
const (
	// MinCompGrantDays 是一笔调休额度的最小天数；加班单天数不足时不发放并告警。
	MinCompGrantDays = 0.5
	// compGrantValidDays 是调休额度有效天数：从加班日次日起算 180 天（含首尾），
	// 即 valid_from = 加班日 + 1，expire_at = 加班日 + 180。
	compGrantValidDays = 180
)

// Service 是假期余额台账。
type Service interface {
	// Reserve 校验额度并插入一条「预占」扣减（提交请假单时调用，必须在调用方事务内）。
	//
	// 按假期类型分三种：
	//   - 年假 / 病假：取覆盖 StartDate 的那一行台账（valid_from ≤ StartDate ≤ valid_to），剩余不足返回
	//     CodeBalanceInsufficient，没有覆盖的台账返回 CodeBalanceNotFound；不允许超额（决策 22）；
	//   - 调休：只能选一笔额度（决策 28），CompGrantID 必填；额度必须属于本人且状态正常（否则按不存在
	//     CodeCompGrantNotFound），StartDate 不得晚于到期日（CodeCompGrantExpired），剩余（扣掉预占）必须
	//     不少于 Amount（CodeBalanceInsufficient）；扣减数量就是请假时长；
	//   - 事假 / 婚假 / 陪产假：不扣余额，直接返回 nil、不写行。
	// Amount 单位随假期类型（年假 / 调休天，病假小时），必须为正数，由调用方先校验。
	Reserve(ctx context.Context, in ReserveInput) error

	// Deduct 审批通过：把该单据的预占改为已扣，并把数量累加进额度行的已用（必须在调用方事务内）。
	//
	// 单据没有扣减行（不扣余额的类型）时返回 Deducted=false 且不报错。额度在此刻已不足（例如期间 HR 调减）时
	// 不扣、删除预占行并返回 Shortage=true，由调用方照飞书结果置为已通过并告警（决策 23）。
	Deduct(ctx context.Context, tenantID int, docNo string) (*DeductResult, error)

	// Release 审批拒绝或撤回：删除该单据的预占行，额度恢复可用（必须在调用方事务内）。没有预占行时不报错。
	Release(ctx context.Context, tenantID int, docNo string) error

	// Refund 已通过单据被撤销：按扣减行把数量从额度行的已用里减回，再删除扣减行（必须在调用方事务内）。
	// 没有扣减行（不扣余额的类型、或通过时因余额不足未扣）时不报错。
	Refund(ctx context.Context, tenantID int, docNo string) error

	// GrantFromOvertime 加班单审批通过、补偿方式含调休时发放一笔调休额度（必须在调用方事务内）。
	//
	// 天数取本地单据行上已换算好的天数（飞书事件不带表单内容）；不足 0.5 天时不发放、返回 BelowMin=true，
	// 由调用方告警。有效期从加班日次日起 180 天。同一加班单只发一笔：部分唯一索引兜底，重复调用返回
	// Granted=false 且不报错。
	GrantFromOvertime(ctx context.Context, in OvertimeGrantInput) (*GrantResult, error)

	// VoidOvertimeGrant 已通过的加班单被撤销：作废它发放的调休额度（必须在调用方事务内）。
	//
	// 额度已被使用（已用大于 0，或有审批中的调休请假正预占它）时不作废、返回 Used=true，由调用方告警，
	// 本地不做额度处理（决策 30）。没有对应额度（补偿方式为加班费，或当时天数不足未发放）时返回 Found=false。
	VoidOvertimeGrant(ctx context.Context, tenantID int, docNo string) (*VoidResult, error)
}

// ReserveInput 是一次预占的输入。
type ReserveInput struct {
	// TenantID 是员工租户。
	TenantID int
	// EmpID 是员工 EmpID。
	EmpID int64
	// DocNo 是请假单号，与扣减行一一对应。
	DocNo string
	// LeaveType 是假期类型，决定扣哪张表、数量单位。
	LeaveType docenum.LeaveType
	// StartDate 是请假开始时间：年假 / 病假取覆盖它的台账行，调休校验它不晚于到期日。
	StartDate time.Time
	// Amount 是请假时长，单位随假期类型。
	Amount float64
	// CompGrantID 是员工选择的调休额度 id；仅调休使用。
	CompGrantID int64
}

// DeductResult 是审批通过时的扣减结果。
type DeductResult struct {
	// Deducted 为 true 表示已扣减。
	Deducted bool
	// Shortage 为 true 表示额度不足、未扣减（预占已删除），调用方需告警。
	Shortage bool
	// Available 是扣减前（不含本单预占）的可用数量，供告警正文对账。
	Available float64
	// Amount 是本单要扣的数量。
	Amount float64
}

// OvertimeGrantInput 是一次加班调休额度发放的输入。
type OvertimeGrantInput struct {
	// TenantID 是员工租户。
	TenantID int
	// EmpID 是员工 EmpID。
	EmpID int64
	// DocNo 是加班单号，写入 source_doc_no。
	DocNo string
	// OTDate 是加班日期；有效期从次日起算。
	OTDate time.Time
	// Days 是本地单据行上已换算好的加班天数。
	Days float64
}

// GrantResult 是一次发放的结果。
type GrantResult struct {
	// Granted 为 true 表示本次新发放了一笔。
	Granted bool
	// BelowMin 为 true 表示天数不足 0.5，未发放。
	BelowMin bool
	// ExpireAt 是发放额度的到期日（含）；未发放时为零值。
	ExpireAt time.Time
}

// VoidResult 是一次作废的结果。
type VoidResult struct {
	// Found 为 true 表示存在该加班单发放的额度。
	Found bool
	// Voided 为 true 表示已作废。
	Voided bool
	// Used 为 true 表示额度已被使用（或正被预占），未作废。
	Used bool
}

// serviceImpl 是 Service 的默认实现：数据访问走本插件 DAO，无外部运行期依赖。
type serviceImpl struct{}

// 编译期断言：Service 只有一个实现。
var _ Service = (*serviceImpl)(nil)

// New 构造假期余额台账服务。
func New() Service {
	return &serviceImpl{}
}
