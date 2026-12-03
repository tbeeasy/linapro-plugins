// 本文件实现流水列表：范围、区间、员工、排序、分页全在数据库侧完成，当页员工信息一次批量补齐。
//
// 固定开销：指定工号时解析 1 次（员工目录），列表加计数 1 次（ScanAndCount），当页员工 1 次（员工目录）；
// 与页大小、流水条数无关。
package flowquery

import (
	"context"
	"strings"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/bizerr"
	"lina-core/pkg/logger"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/empscope"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// 分页参数。
const (
	// defaultPageSize 是未指定页大小时的每页条数。
	defaultPageSize = 20
	// maxPageSize 是每页条数上限，防止一次拉全量。
	maxPageSize = 100
)

// List 按数据范围分页查询打卡流水。
func (s *serviceImpl) List(ctx context.Context, scope empscope.Scope, query ListQuery) (*ListResult, error) {
	from, to := dayStart(query.From), dayStart(query.To)
	if from.After(to) {
		return nil, bizerr.NewCode(CodeRangeInvalid)
	}
	if from.AddDate(0, 0, MaxDays-1).Before(to) {
		return nil, bizerr.NewCode(CodeRangeTooLong, bizerr.P("max", MaxDays))
	}
	page, size := normalizePage(query.Page, query.Size)

	var (
		cols  = dao.Flow.Columns()
		model = empscope.ApplyEmpScope(dao.Flow.Ctx(ctx), cols.TenantId, cols.EmpId, scope).
			WhereGTE(cols.CheckTime, from).
			WhereLT(cols.CheckTime, to.AddDate(0, 0, 1))
	)
	if employeeNo := strings.TrimSpace(query.EmployeeNo); employeeNo != "" {
		empID, found, err := s.resolveEmployee(ctx, scope.TenantID(), employeeNo)
		if err != nil {
			return nil, gerror.Wrapf(err, "按工号 %s 解析员工失败", employeeNo)
		}
		if !found {
			return &ListResult{Items: []*Item{}}, nil
		}
		model = model.Where(cols.EmpId, empID)
	}
	var (
		rows  []*entity.Flow
		total int
	)
	if err := model.Page(page, size).
		OrderDesc(cols.CheckTime).
		OrderDesc(cols.Id).
		ScanAndCount(&rows, &total, false); err != nil {
		return nil, gerror.Wrap(err, "查询打卡流水列表失败")
	}
	return &ListResult{Items: s.attachEmployees(ctx, rows), Total: total}, nil
}

// attachEmployees 一次批量读取当页员工的姓名与工号；目录不可用时留空，不让列表失败。
func (s *serviceImpl) attachEmployees(ctx context.Context, rows []*entity.Flow) []*Item {
	items := make([]*Item, 0, len(rows))
	var (
		seen   = make(map[int64]struct{}, len(rows))
		empIDs = make([]int64, 0, len(rows))
	)
	for _, row := range rows {
		if row.EmpId <= 0 {
			continue
		}
		if _, dup := seen[row.EmpId]; dup {
			continue
		}
		seen[row.EmpId] = struct{}{}
		empIDs = append(empIDs, row.EmpId)
	}
	var employees map[int64]Employee
	if len(empIDs) > 0 {
		loaded, err := s.loadEmployees(ctx, empIDs)
		if err != nil {
			logger.Warningf(ctx, "linapro-attend：读取打卡流水当页员工信息失败，姓名与工号留空：%v", err)
		} else {
			employees = loaded
		}
	}
	for _, row := range rows {
		items = append(items, &Item{Flow: row, Employee: employees[row.EmpId]})
	}
	return items
}

// normalizePage 把页码与页大小归一到合法范围。
func normalizePage(page, size int) (int, int) {
	if page <= 0 {
		page = 1
	}
	if size <= 0 {
		size = defaultPageSize
	}
	if size > maxPageSize {
		size = maxPageSize
	}
	return page, size
}

// dayStart 返回该日期在本地时区的 0 点，与每日记录的考勤日口径一致。
func dayStart(day time.Time) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.Local)
}
