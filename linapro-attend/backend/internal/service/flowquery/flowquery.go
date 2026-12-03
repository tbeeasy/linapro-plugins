// Package flowquery 提供管理端「打卡流水」查询（任务 9.5）。
//
// 数据范围（design D10）：管理端只接受「全部 / 本租户」，条件经 empscope.ApplyEmpScope 下推到 SQL，
// 先在数据库侧完成范围、日期区间、员工、排序与分页，再对当页按员工批量补姓名与工号。
// 员工目录属于 linapro-employee-core，经 empcap 的批量只读接口访问（plugin.go 注入两个函数），
// 本组件不直接依赖 empcap，也不逐行查询目录。
//
// 查询路径走流水表的 (tenant_id, check_time) 与 (tenant_id, emp_id, check_time) 两条索引；
// 日期区间必填且最多 31 天，保证单次计数与分页的扫描范围有界。
package flowquery

import (
	"context"
	"time"

	"lina-plugin-linapro-attend/backend/internal/empscope"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// Service 是管理端打卡流水查询。
type Service interface {
	// List 按数据范围分页查询打卡流水，按打卡时间倒序。
	//
	// query.From / To 是打卡日期区间（含两端，只看日期部分），必填且最多 MaxDays 天：开始晚于结束返回
	// CodeRangeInvalid，超过上限返回 CodeRangeTooLong。query.EmployeeNo 非空时先在 scope 的租户里解析成员工，
	// 解析不到返回空页（不区分「不存在」与「不在本租户」）。当页员工的姓名与工号一次批量取自员工目录；
	// 目录不可用时姓名与工号留空、不让列表失败。数据库读取失败返回错误。
	List(ctx context.Context, scope empscope.Scope, query ListQuery) (*ListResult, error)
}

// MaxDays 是一次查询的日期区间上限（含两端）。
const MaxDays = 31

// ListQuery 是流水列表的筛选与分页条件。
type ListQuery struct {
	// From / To 是打卡日期区间（含两端）。
	From time.Time
	To   time.Time
	// EmployeeNo 只看某个员工的工号；为空表示范围内全部员工。
	EmployeeNo string
	// Page 从 1 开始；Size 为每页条数，上限 100。
	Page int
	Size int
}

// ListResult 是一页流水。
type ListResult struct {
	// Items 是当页流水，按打卡时间倒序。
	Items []*Item
	// Total 是满足条件的总数。
	Total int
}

// Item 是一条流水与其员工的展示信息。
type Item struct {
	// Flow 是流水行。
	Flow *entity.Flow
	// Employee 是员工目录里的姓名与工号；查不到时为零值。
	Employee Employee
}

// Employee 是员工目录投影，只含列表展示需要的字段。
type Employee struct {
	// EmployeeNo 是工号。
	EmployeeNo string
	// Name 是姓名。
	Name string
}

// employeeIDResolver 在某个租户内按工号解析员工 EmpID；查不到时 found 为 false。
type employeeIDResolver func(ctx context.Context, tenantID int, employeeNo string) (empID int64, found bool, err error)

// employeeLoader 按一批 EmpID 批量读取员工展示信息；查不到的不出现在返回的映射里。
type employeeLoader func(ctx context.Context, empIDs []int64) (map[int64]Employee, error)

// serviceImpl 是 Service 的默认实现。
type serviceImpl struct {
	// resolveEmployee 按工号解析员工（筛选用）。
	resolveEmployee employeeIDResolver
	// loadEmployees 批量读取当页员工的姓名与工号。
	loadEmployees employeeLoader
}

// 编译期断言：Service 只有一个实现。
var _ Service = (*serviceImpl)(nil)

// New 构造流水查询服务。两个员工目录函数由插件注册期传入（生产实现走 empcap 的批量只读接口）。
func New(resolveEmployee employeeIDResolver, loadEmployees employeeLoader) Service {
	return &serviceImpl{resolveEmployee: resolveEmployee, loadEmployees: loadEmployees}
}
