// Package document 是请假 / 加班 / 弹性调休单据的本地写入与查询（任务 6.1、6.2d，design D9 / D10 / D17）。
//
// 写入（Create）顺序固定（决策 10、17）：
//  1. 本地校验：必填、时长单位与假期类型一致、弹性调休「调休时长 ≤ 加班时长」、加班补偿规则；
//     飞书不校验必填（实测空表单也能创建），本地必须校验；
//  2. 抢员工锁（internal/doclock，`SET doc:<tenant>:<emp> 1 NX PX 30000`）；
//  3. 一个事务内：校验与同员工有效单据（审批中 + 已通过）时间不重叠 → 插入审批中的单据 → 需要扣额度的请假单插入预占；
//  4. 提交事务后才释放锁。
//
// 创建飞书审批实例（6.2）不在本组件：它依赖 linapro-lark-sdk-approval 与 employee-core 的 token 改动，
// 尚未实施；届时由提交编排在 Create 成功之后调用，失败时单据保持审批中，员工重试走同一单据号（uuid 防重）。
//
// 查询（List / Get）一律经 empscope.ApplyEmpScope 把数据范围下推到 SQL：员工端只看本人，管理端按租户；
// 详情在同一范围内查，范围外按不存在处理。列表的员工姓名取单据上的快照列，不回查员工目录（无 N+1）。
package document

import (
	"context"
	"time"

	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/doclock"
	"lina-plugin-linapro-attend/backend/internal/empscope"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/service/ledger"
)

// Service 是单据的本地写入与查询。
type Service interface {
	// Create 校验并写入一张审批中的单据，返回写入后的单据（含生成的单据号）。
	//
	// 错误：校验失败返回本组件的参数类错误码；与同员工有效单据时间重叠返回 CodeOverlap；抢不到员工锁返回
	// doclock.CodeDocBusy；额度不足等返回 ledger 的错误码。任一失败都不会留下单据或预占行（事务回滚）。
	// 本方法不调飞书（见包注释）。
	Create(ctx context.Context, in CreateInput) (*entity.Document, error)

	// List 按数据范围与筛选条件分页查询单据，按创建时间倒序。固定 2 次查询（计数 + 当页），与页大小无关。
	List(ctx context.Context, scope empscope.Scope, query ListQuery) (*ListResult, error)

	// Get 在数据范围内按单据号查询一张单据；范围外或不存在都返回 CodeDocumentNotFound。
	Get(ctx context.Context, scope empscope.Scope, docNo string) (*entity.Document, error)
}

// CreateInput 是写入一张单据的输入；字段含义随单据类型不同（见 design D9 控件表）。
type CreateInput struct {
	// TenantID / EmpID 是申请人，取自员工 JWT（员工端）或管理端指定。
	TenantID int
	EmpID    int64
	// EmployeeNo / EmployeeName 是申请人工号与姓名快照。
	EmployeeNo   string
	EmployeeName string
	// Position 是员工手填的职务，落快照。
	Position string
	// AppID 是提交审批使用的飞书应用（员工登录所在企业的身份应用）。
	AppID string
	// DocType 是单据类型。
	DocType docenum.DocType
	// LeaveType 是假期类型；仅请假单。
	LeaveType docenum.LeaveType
	// StartTime / EndTime：请假为请假时段，加班为上下班打卡时间，弹性调休为调休时段。
	StartTime time.Time
	EndTime   time.Time
	// DurationDays / DurationHours：请假按假期类型只填一个；加班单填已换算好的加班天数。
	DurationDays  float64
	DurationHours float64
	// OTDate 是加班日期（加班单、弹性调休）。
	OTDate time.Time
	// OTHours 是弹性调休的加班小时数（向下取整后的整数）。
	OTHours float64
	// OTComp 是加班补偿方式；法定节假日加班时由本组件强制改为两者都要。
	OTComp docenum.OTComp
	// Reason 是请假 / 加班事由。
	Reason string
	// Attachments 是附件与图片的 JSON（飞书审批文件 code 与文件名）；6.2 接入上传前为空。
	Attachments string
	// CompGrantID 是员工选择的调休额度；仅调休请假。
	CompGrantID int64
}

// ListQuery 是单据列表的筛选与分页条件；零值字段表示不筛选。
type ListQuery struct {
	// EmpID 只看某个员工；员工端范围已限定本人，此条件只对管理端有意义。
	EmpID int64
	// DocType / Status 按单据类型与状态筛选。
	DocType docenum.DocType
	Status  docenum.DocStatus
	// From / To 按单据时段筛选：与 [From, To) 有交集的单据。
	From time.Time
	To   time.Time
	// Page 从 1 开始；Size 为每页条数，上限 maxPageSize。
	Page int
	Size int
}

// ListResult 是一页单据。
type ListResult struct {
	// Items 是当页单据，按创建时间倒序。
	Items []*entity.Document
	// Total 是满足条件的总数。
	Total int
}

// serviceImpl 是 Service 的默认实现。
type serviceImpl struct {
	// lock 是单据员工锁，与待归属队列共用插件的 Redis 连接池。
	lock *doclock.Locker
	// ledger 是假期余额台账，在写入事务内预占额度。
	ledger ledger.Service
	// now 返回当前时间，测试可替换。
	now func() time.Time
	// afterOverlapCheck 在事务内「重叠校验之后、插入之前」调用，生产为空；并发测试用它拉长临界区，
	// 证明真正挡住并发重复提交的是员工锁（去掉锁时两次提交都会通过重叠校验）。
	afterOverlapCheck func()
}

// 编译期断言：Service 只有一个实现。
var _ Service = (*serviceImpl)(nil)

// New 构造单据服务；lock 与 ledgerSvc 都是插件注册期构造的共享实例，由调用方逐项传入。
func New(lock *doclock.Locker, ledgerSvc ledger.Service) Service {
	return &serviceImpl{lock: lock, ledger: ledgerSvc, now: time.Now}
}
