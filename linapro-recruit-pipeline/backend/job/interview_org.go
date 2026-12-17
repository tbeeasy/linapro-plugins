// interview_org.go 实现面试状态同步（需求2 路径一）的组织归属取值（FB-9，design D12）：
// 每轮只读一次人才台账报表，按 applicationId 建立按推荐时间升序排列的通过记录索引；
// 逐条面试取「recommendedTime < 面试时间」中推荐时间最大的一条（即面试前最近一次推荐），
// 写入其工作室、项目组、具体部门。推荐时间为空、0 或「-」按 0 参与比较。
// 报表未配置或读取失败时返回 nil 索引，三列本轮跳过，不阻断面试同步其余列。

package job

import (
	"context"
	"lina-core/pkg/logger"
	"sort"
	"strconv"
	"strings"

	"lina-plugin-linapro-recruit-pipeline/backend/config"
	lark "linapro-lark-sdk/larkbitable"
)

// orgRecord 是人才台账报表中一条通过记录的组织归属投影。
type orgRecord struct {
	recommendedMs int64             // 推荐时间（Unix 毫秒；空、0 或「-」为 0）
	values        map[string]string // 组织归属列名 → 非空值；空单元格不收录，写入时不清空面试表已有值
}

// orgIndex 是 applicationId（归一化）→ 按推荐时间升序排列的通过记录。nil 表示本轮不写组织归属列。
type orgIndex map[string][]orgRecord

// orgColumns 返回已配置的组织归属列名（工作室、项目组、具体部门），未配置的列跳过。
// 两张表列名一致，同一组列名既用于读取人才台账报表，也用于写入面试状态表。
func (c interviewColumns) orgColumns() []string {
	var out []string
	for _, col := range []string{c.studio, c.projectGroup, c.department} {
		if col != "" {
			out = append(out, col)
		}
	}
	return out
}

// loadOrgIndex 读取人才台账报表（ListFields + ListRecordsByID 各一次）并建立组织归属索引。
// 组织归属列均未配置、report_bitable_table_id 未配置或读取失败时返回 nil 并记日志，调用方据此跳过三列。
// applicationId / recommendedTime 列名沿用 report_field_mapping 解析出的组合键列，与报表回写口径一致。
func loadOrgIndex(ctx context.Context, cfg *config.Config, lc *lark.Client, orgCols []string) orgIndex {
	if len(orgCols) == 0 {
		return nil
	}
	if cfg.ReportBitableTableID == "" {
		logger.Warningf(ctx, "interview-sync: report_bitable_table_id 未配置, 工作室/项目组/具体部门列本轮跳过")
		return nil
	}
	table := lark.Table{AppToken: cfg.BitableAppToken, TableID: cfg.ReportBitableTableID}
	fieldTypes, err := lc.ListFields(ctx, table)
	if err != nil {
		logger.Warningf(ctx, "interview-sync: 读取人才台账报表字段类型失败, 工作室/项目组/具体部门列本轮跳过: %v", err)
		return nil
	}
	records, err := lc.ListRecordsByID(ctx, table, fieldTypes)
	if err != nil {
		logger.Warningf(ctx, "interview-sync: 读取人才台账报表记录失败, 工作室/项目组/具体部门列本轮跳过: %v", err)
		return nil
	}
	rc := resolveReportColumns(cfg.ReportFieldMapping)
	idx := buildOrgIndex(ctx, records, rc.appLarkCol, rc.recLarkCol, orgCols)
	logger.Infof(ctx, "interview-sync: 人才台账报表 %d 条记录, 组织归属索引 %d 个申请", len(records), len(idx))
	return idx
}

// buildOrgIndex 把人才台账报表记录投影为组织归属索引：applicationId 为空的行跳过；
// 推荐时间为非数字脏值的行跳过并汇总记 warning；每个申请的记录按推荐时间升序排列（同值按 recordID 稳定排序）。
func buildOrgIndex(ctx context.Context, records map[string]lark.ExistingRecord, appCol, recCol string, orgCols []string) orgIndex {
	recordIDs := make([]string, 0, len(records))
	for id := range records {
		recordIDs = append(recordIDs, id)
	}
	sort.Strings(recordIDs)

	var (
		idx     = make(orgIndex)
		invalid []string
	)
	for _, recordID := range recordIDs {
		rec := records[recordID]
		appID := normalizeID(rec.Fields[appCol])
		if appID == "" {
			continue
		}
		ms, ok := recommendMsFromCell(rec.Fields[recCol])
		if !ok {
			invalid = append(invalid, recordID)
			continue
		}
		values := make(map[string]string, len(orgCols))
		for _, col := range orgCols {
			if v := strings.TrimSpace(rec.Fields[col]); v != "" {
				values[col] = v
			}
		}
		idx[appID] = append(idx[appID], orgRecord{recommendedMs: ms, values: values})
	}
	for _, recs := range idx {
		sort.SliceStable(recs, func(i, j int) bool { return recs[i].recommendedMs < recs[j].recommendedMs })
	}
	if len(invalid) > 0 {
		logger.Warningf(ctx, "interview-sync: 人才台账报表 %d 条记录的 %s 列不是数字, 不参与组织归属匹配; recordID 样例(最多 %d 个)=%v",
			len(invalid), recCol, reportOnlySampleSize, head(invalid, reportOnlySampleSize))
	}
	return idx
}

// fillOrgBlanks 把匹配到的组织归属写入期望行，只补空（FB-10，design D12）：现有行该列已有非空值
// （含人工维护）时跳过，不覆盖；新建行（existing 为零值）全部写入。改期导致的归属过期不纠正，
// 清空单元格后下一轮按当前规则重算。
func fillOrgBlanks(row lark.WriteRow, org map[string]string, existing existingRow) {
	for col, v := range org {
		if strings.TrimSpace(existing.fields[col]) != "" {
			continue
		}
		row[col] = v
	}
}

// find 返回某场面试应写入的组织归属：在该申请的通过记录中取推荐时间严格小于面试时间的最大一条。
// 无匹配（申请不在报表中，或所有推荐时间都不早于面试时间）返回 nil；匹配到的记录单元格全空时返回空映射。
func (idx orgIndex) find(appID, interviewMs int64) map[string]string {
	var hit map[string]string
	for _, r := range idx[strconv.FormatInt(appID, 10)] {
		if r.recommendedMs >= interviewMs {
			break
		}
		hit = r.values
	}
	return hit
}
