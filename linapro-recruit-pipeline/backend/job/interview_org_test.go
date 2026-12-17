// interview_org_test.go 验证 interview_org.go 的组织归属取值（FB-9/FB-10，design D12）：
//   - buildOrgIndex 按 applicationId 建索引、按推荐时间升序，兼容科学计数法与空/0/「-」推荐时间，跳过脏值与空单元格；
//   - orgIndex.find 取推荐时间严格早于面试时间的最近一条，一次推荐下多轮面试共用同一条；
//   - fillOrgBlanks 只补空：现有行已有非空值的列不覆盖，新建行全部写入；
//   - loadOrgIndex 在列未配置、报表未配置时降级返回 nil。
//
// syncUnarchived 写入组织归属的端到端用例位于 interview_sync_test.go。
// 测试自包含且顺序无关：每个测试自行构造报表记录、索引与列配置。

package job

import (
	"context"
	"strconv"
	"testing"
	"time"

	"lina-plugin-linapro-recruit-pipeline/backend/config"
	lark "linapro-lark-sdk/larkbitable"
)

// orgTestCols 是测试用的组织归属列名，与默认映射一致。
var orgTestCols = []string{"工作室", "项目组", "具体部门"}

// bjMs 返回 2026 年某月某日北京时间 10:00 的 Unix 毫秒。
func bjMs(month, day int) int64 {
	return time.Date(2026, time.Month(month), day, 10, 0, 0, 0, beijingLocation).UnixMilli()
}

// orgReportRecord 构造一条人才台账报表记录。
func orgReportRecord(appID, rec, studio, group, dept string) lark.ExistingRecord {
	return lark.ExistingRecord{Fields: lark.Row{
		"applicationId":   appID,
		"recommendedTime": rec,
		"工作室":             studio,
		"项目组":             group,
		"具体部门":            dept,
	}}
}

// TestBuildOrgIndex 验证索引按推荐时间升序、科学计数法归一、空/「-」推荐时间按 0、脏值与空申请跳过、空单元格不收录。
func TestBuildOrgIndex(t *testing.T) {
	sep1, oct1 := bjMs(9, 1), bjMs(10, 1)
	records := map[string]lark.ExistingRecord{
		"recB": orgReportRecord("123", strconv.FormatFloat(float64(oct1), 'e', -1, 64), "室B", "组B", ""),
		"recA": orgReportRecord("1.23e+02", strconv.FormatInt(sep1, 10), "室A", "组A", "部A"),
		"recC": orgReportRecord("456", "-", "室C", "组C", "部C"),
		"recD": orgReportRecord("789", "abc", "室D", "组D", "部D"), // 脏值，跳过
		"recE": orgReportRecord("", "0", "室E", "组E", "部E"),      // 无申请，跳过
	}
	idx := buildOrgIndex(context.Background(), records, "applicationId", "recommendedTime", orgTestCols)

	if len(idx) != 2 {
		t.Fatalf("索引应含 123、456 两个申请, got %v", idx)
	}
	recs := idx["123"]
	if len(recs) != 2 || recs[0].recommendedMs != sep1 || recs[1].recommendedMs != oct1 {
		t.Fatalf("123 应按推荐时间升序且科学计数法归一: %+v", recs)
	}
	if _, ok := recs[1].values["具体部门"]; ok {
		t.Fatalf("空单元格不应收录: %v", recs[1].values)
	}
	if got := idx["456"]; len(got) != 1 || got[0].recommendedMs != 0 {
		t.Fatalf("「-」推荐时间应按 0 收录: %+v", got)
	}
}

// TestOrgIndexFind 验证按面试前最近一次推荐匹配：推荐 9/1、10/1 时，9/10、9/20 配 9/1，10/20 配 10/1；
// 早于全部推荐的面试、不在报表的申请返回 nil；推荐时间为 0 的单条记录匹配全部面试；nil 索引返回 nil。
func TestOrgIndexFind(t *testing.T) {
	idx := orgIndex{
		"123": {
			{recommendedMs: bjMs(9, 1), values: map[string]string{"工作室": "室A"}},
			{recommendedMs: bjMs(10, 1), values: map[string]string{"工作室": "室B"}},
		},
		"456": {{recommendedMs: 0, values: map[string]string{"工作室": "室C"}}},
	}
	cases := []struct {
		name        string
		appID       int64
		interviewMs int64
		want        string // 期望工作室，空串表示无匹配
	}{
		{"9/10 配 9/1", 123, bjMs(9, 10), "室A"},
		{"9/20 配 9/1", 123, bjMs(9, 20), "室A"},
		{"10/20 配 10/1", 123, bjMs(10, 20), "室B"},
		{"早于全部推荐", 123, bjMs(8, 20), ""},
		{"推荐时间为 0 匹配全部", 456, bjMs(1, 1), "室C"},
		{"不在报表", 999, bjMs(10, 20), ""},
	}
	for _, c := range cases {
		got := idx.find(c.appID, c.interviewMs)
		if c.want == "" {
			if got != nil {
				t.Errorf("%s: 应无匹配, got %v", c.name, got)
			}
			continue
		}
		if got["工作室"] != c.want {
			t.Errorf("%s: got %v want 工作室=%s", c.name, got, c.want)
		}
	}
	var nilIdx orgIndex
	if got := nilIdx.find(123, bjMs(10, 20)); got != nil {
		t.Fatalf("nil 索引应返回 nil, got %v", got)
	}
}

// TestFillOrgBlanks 验证只补空（FB-10）：
//   - 新建行（existing 为零值）三列全部写入；
//   - 现有行「工作室」有人工值时不覆盖，「项目组」为纯空白、「具体部门」缺失均视为空并补写；
//   - 三列都有值时一列都不写。
func TestFillOrgBlanks(t *testing.T) {
	org := map[string]string{"工作室": "室C", "项目组": "组C", "具体部门": "部C"}
	cases := []struct {
		name     string
		existing existingRow
		want     map[string]string
	}{
		{"新建行全部写入", existingRow{}, org},
		{"已有值不覆盖、空白与缺失补写",
			existingRow{fields: lark.Row{"工作室": "人工室", "项目组": "  "}},
			map[string]string{"项目组": "组C", "具体部门": "部C"}},
		{"三列都有值不写",
			existingRow{fields: lark.Row{"工作室": "人工室", "项目组": "人工组", "具体部门": "人工部"}},
			map[string]string{}},
	}
	for _, c := range cases {
		row := lark.WriteRow{}
		fillOrgBlanks(row, org, c.existing)
		if len(row) != len(c.want) {
			t.Errorf("%s: got %v want %v", c.name, row, c.want)
			continue
		}
		for col, v := range c.want {
			if asString(row[col]) != v {
				t.Errorf("%s: %s got %v want %s", c.name, col, row[col], v)
			}
		}
	}
}

// TestLoadOrgIndex_Degrades 验证降级分支在访问飞书前返回 nil：组织归属列均未配置、report_bitable_table_id 未配置。
func TestLoadOrgIndex_Degrades(t *testing.T) {
	ctx := context.Background()
	if idx := loadOrgIndex(ctx, &config.Config{ReportBitableTableID: "tblReport"}, nil, nil); idx != nil {
		t.Fatalf("组织归属列均未配置应返回 nil, got %v", idx)
	}
	if idx := loadOrgIndex(ctx, &config.Config{}, nil, orgTestCols); idx != nil {
		t.Fatalf("report_bitable_table_id 未配置应返回 nil, got %v", idx)
	}
}
