// 本文件实现单据查询：列表与详情都经 empscope.ApplyEmpScope 把数据范围下推到 SQL（design D10，决策 3、4）。
package document

import (
	"context"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/bizerr"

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

// List 按数据范围与筛选条件分页查询单据。
//
// 先在数据库侧完成范围、筛选、排序、分页，再返回当页；员工姓名取单据上的快照列，不按行回查。
func (s *serviceImpl) List(ctx context.Context, scope empscope.Scope, query ListQuery) (*ListResult, error) {
	page, size := query.Page, query.Size
	if page <= 0 {
		page = 1
	}
	if size <= 0 {
		size = defaultPageSize
	}
	if size > maxPageSize {
		size = maxPageSize
	}
	cols := dao.Document.Columns()
	model := empscope.ApplyEmpScope(dao.Document.Ctx(ctx), cols.TenantId, cols.EmpId, scope)
	if query.EmpID > 0 {
		model = model.Where(cols.EmpId, query.EmpID)
	}
	if query.DocType > 0 {
		model = model.Where(cols.DocType, int(query.DocType))
	}
	if query.Status > 0 {
		model = model.Where(cols.Status, int(query.Status))
	}
	if !query.To.IsZero() {
		model = model.WhereLT(cols.StartTime, query.To)
	}
	if !query.From.IsZero() {
		model = model.WhereGT(cols.EndTime, query.From)
	}
	var (
		rows  []*entity.Document
		total int
	)
	if err := model.Page(page, size).OrderDesc(cols.CreatedAt).OrderDesc(cols.Id).ScanAndCount(&rows, &total, false); err != nil {
		return nil, gerror.Wrap(err, "查询单据列表失败")
	}
	return &ListResult{Items: rows, Total: total}, nil
}

// Get 在数据范围内按单据号查询一张单据。
func (s *serviceImpl) Get(ctx context.Context, scope empscope.Scope, docNo string) (*entity.Document, error) {
	if docNo == "" {
		return nil, bizerr.NewCode(CodeDocumentNotFound)
	}
	var (
		cols = dao.Document.Columns()
		row  *entity.Document
	)
	if err := empscope.ApplyEmpScope(dao.Document.Ctx(ctx), cols.TenantId, cols.EmpId, scope).
		Where(cols.DocNo, docNo).
		Scan(&row); err != nil {
		return nil, gerror.Wrap(err, "查询单据失败")
	}
	if row == nil {
		return nil, bizerr.NewCode(CodeDocumentNotFound)
	}
	return row, nil
}
