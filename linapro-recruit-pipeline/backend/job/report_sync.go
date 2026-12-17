// Package job 实现 linapro-recruit-pipeline 插件的人才台账报表回写定时任务（需求3）。
// 人才台账报表的一行对应一条「通过记录」，唯一键为 applicationId + recommendedTime（推荐时间）+ 通过时间（handleTime），
// 由以下数据合并而成：
//   - 基础字段与名单：EhrApplications 按「面试阶段 × 归档状态」两次拉取（未归档全量、已归档回溯 2 天），
//     列映射来自 config.ReportAPIFieldMapping；招聘HR 走 basicInfo.owner.employeeId → empcap 解析 open_id 的人员列旁路。
//   - 通过记录：get_handle_Result 中 accept 的结果按「申请 + 推荐时间 + 通过时间」分组，每组一行；推荐时间为 0、
//     通过时间缺失时该分量按 0（等于按剩余分量定位）。同一推荐时间下的多次部门回复因通过时间不同各占一行。
//     基础字段与招聘HR 在同一申请的各行重复；通过日期即该条记录的 handleTime，只补空不覆盖；
//     没有任何 accept 的申请不写入；get_handle_Result 失败时本轮不写入。
//   - 评分字段：Moka 招聘报表（GetReportData），按「申请」「推荐时间」「用人部门回复时间」三列定位到行，列映射来自
//     config.ReportFieldMapping（key 为 Moka 报表列标题、value 为飞书目标列名）。
//
// 推荐时间与通过时间的各来源（接口毫秒/日期字符串、报表北京时间字符串、飞书数字列/日期列回读）统一归一为秒级
// Unix 时间再拼键；接口 0 或空、报表空或「-」、飞书空 / 0 / 「-」都归一为 0。组合键缺分量的表内行（含改键前写入的
// 存量行）按已存在的分量由本轮最早一条通过记录认领并补写缺失分量；三分量都已知的行不认领。
// 名单以通过记录为准：报表独有的组合键若在表中已存在（或可认领），只更新其评分列；否则只记 warning，不新建。
// 两路合并为期望行后统一经 planDiff 比差，最终至多一次 BatchCreate + 一次 BatchUpdate。
package job

import (
	"context"
	"fmt"
	"lina-core/pkg/logger"
	"maps"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-plugin-linapro-recruit-pipeline/backend/config"
	lark "linapro-lark-sdk/larkbitable"

	mokabackend "linapro-moka-recruit/moka"
)

const (
	// handleResultBatchSize 是 get_handle_Result 每批查询的 applicationId 上限。
	handleResultBatchSize = 50
	// handleTimeLayout 是 get_handle_Result 返回的 handleTime 与报表「推荐时间」的格式（无时区，按北京时间解释）。
	handleTimeLayout = "2006-01-02 15:04:05"
	// noRecommendedTimeMark 是报表与飞书单元格中表示「无推荐时间」的占位值，与空值同义，归一为推荐时间 0。
	noRecommendedTimeMark = "-"
	// defaultReportAppColumn 是 report_field_mapping 未配置「申请」目标列时的组合键飞书列名。
	defaultReportAppColumn = "applicationId"
	// defaultReportRecColumn 是 report_field_mapping 未配置「推荐时间」目标列时的组合键飞书列名（数字列，存毫秒）。
	defaultReportRecColumn = "recommendedTime"
	// reportOnlySampleSize 是「报表独有」「无通过记录」等 warning 中最多列出的样例个数：
	// 数量可能上百，全量打印会让单行日志过长，只留样例供比对口径。
	reportOnlySampleSize = 10
	// reportSampleSize 是「报表与名单零交集」warning 中两侧各自最多列出的样例个数。
	reportSampleSize = 5
	// keyLabelSep 是组合键在日志中的可读分隔符（组合键内部用不可见字符 compositeKeySep 拼接）。
	keyLabelSep = "@"
	// sourceNameBoss 是 Boss直聘渠道在 basicInfo.sourceName 中的原始取值。
	sourceNameBoss = "Boss直聘"
	// sourceNameBossSearchSuffix / sourceNameBossApplySuffix 是 Boss直聘按 sourceType
	// 细分后追加的后缀：1 主动搜索、2 主动投递。
	sourceNameBossSearchSuffix = "-搜"
	sourceNameBossApplySuffix  = "-投"
)

// reportColumns 保存从 report_field_mapping 解析出的人才台账报表列映射。
// report_field_mapping 的 key 为 Moka 报表列标题（源），value 为飞书目标列名，
// 按 key 定位 Moka 列 dataIndex、按 value 回写飞书列。
type reportColumns struct {
	// appLarkCol 是组合键中 applicationId 对应的飞书目标列名（report_field_mapping 中「申请」的 value）。
	appLarkCol string
	// recLarkCol 是组合键中推荐时间对应的飞书目标列名（report_field_mapping 中「推荐时间」的 value）。
	recLarkCol string
	// values 是评分列映射：Moka 报表列标题（源）→ 飞书目标列名，不含「申请」「推荐时间」两个组合键列。
	values map[string]string
}

// reportAPIColumns 保存从 report_api_field_mapping 解析出的基础字段飞书列名。
// 列名为空表示该列未配置，本任务跳过该列。
// 岗位级别（jobInfo.jobRanksInfo）按业务要求不再同步，故无对应列。
type reportAPIColumns struct {
	name           string // 姓名
	jobTitle       string // 岗位名称
	academicDegree string // 学历
	experience     string // 从业年限
	contact        string // 联系方式（只写手机号）
	email          string // 个人邮箱（只写邮箱）
	source         string // 简历来源
	recruitHR      string // 招聘HR（人员列）
	passDate       string // 通过日期（日期列）
}

// reportApplicationQuery 描述一次 EhrApplications 拉取的阶段、归档状态与申请时间回溯窗口。
// lookback 为 0 表示不限申请时间（不传 applicationAppliedAtStartTime，全量拉取）。
type reportApplicationQuery struct {
	stageID  int64
	archived bool
	lookback time.Duration
}

// acceptRecord 是一条通过记录：同一申请、同一推荐时间、同一通过时间（均为秒级，0 表示该分量缺失）下的
// 全部 accept 结果归并而成。
type acceptRecord struct {
	appID         int64 // 申请 ID
	recommendedMs int64 // 推荐时间原值（Unix 毫秒，同秒内取最小；0 表示无推荐时间，不写 recommendedTime 列）
	passMs        int64 // 通过时间（handleTime）毫秒，即该记录的通过日期；0 表示 handleTime 缺失或无法解析
}

// reportSyncStats 是一轮规划的名单统计，用于排障日志。
type reportSyncStats struct {
	applications int // 接口名单申请数（EhrApplications 去重后的 applicationId 数）
	listed       int // 通过记录行数（名单内按「申请 + 推荐时间」展开后的行数）
	noAccept     int // 名单内没有任何 accept 处理结果、本轮不写入的申请数
	reportHit    int // 报表命中数（成功取到评分的组合键数，含名单内与表内已有）
	scoreOnly    int // 其中仅因「表内已存在或已认领」而只更新评分列的条数
	reportOnly   int // 报表独有数（报表有、名单与表内都匹配不到的组合键数，不新建）
}

// reportScoreStats 是报表评分归并的细分统计，供调用方汇总进 reportSyncStats。
type reportScoreStats struct {
	listHit  int // 名单内命中
	tableHit int // 名单外但表内已有（或可认领）：仅更新评分列
	dropped  int // 名单与表内都没有：丢弃，不新建
}

// resolveReportColumns 从 report_field_mapping 解析人才台账报表列映射。
// 「申请」「推荐时间」的 value 作为组合键前两段的飞书列名（未配置分别回退「applicationId」「recommendedTime」），
// 其余键作为评分列。第三段「用人部门回复时间」的飞书列取 report_api_field_mapping 的通过日期列，
// 即使 report_field_mapping 里配了同名源列也按键列处理、不进评分列；value 为空的项跳过（未映射目标列）。
func resolveReportColumns(m map[string]string) reportColumns {
	cols := reportColumns{
		appLarkCol: m[config.ReportSourceApplicationTitle],
		recLarkCol: m[config.ReportSourceRecommendedTimeTitle],
		values:     make(map[string]string, len(m)),
	}
	if cols.appLarkCol == "" {
		cols.appLarkCol = defaultReportAppColumn
	}
	if cols.recLarkCol == "" {
		cols.recLarkCol = defaultReportRecColumn
	}
	for mokaTitle, larkCol := range m {
		if mokaTitle == config.ReportSourceApplicationTitle || mokaTitle == config.ReportSourceRecommendedTimeTitle ||
			mokaTitle == config.ReportSourceReplyTimeTitle || larkCol == "" {
			continue
		}
		cols.values[mokaTitle] = larkCol
	}
	return cols
}

// resolveReportAPIColumns 从 report_api_field_mapping 解析基础字段飞书列名。
// 逻辑字段键复用 config 包的 ReportFieldKey* 常量，未配置的键得到空列名并被跳过。
func resolveReportAPIColumns(m map[string]string) reportAPIColumns {
	return reportAPIColumns{
		name:           m[config.ReportFieldKeyName],
		jobTitle:       m[config.ReportFieldKeyJobTitle],
		academicDegree: m[config.ReportFieldKeyAcademicDegree],
		experience:     m[config.ReportFieldKeyExperience],
		contact:        m[config.ReportFieldKeyContact],
		email:          m[config.ReportFieldKeyEmail],
		source:         m[config.ReportFieldKeySource],
		recruitHR:      m[config.ReportFieldKeyRecruitHR],
		passDate:       m[config.ReportFieldKeyPassDate],
	}
}

// recommendKey 生成 applicationId + 推荐时间 + 通过时间（后两段为秒级 Unix）三段组合键，applicationId 做数值归一化
// （兼容飞书数字列回读的科学计数法）。推荐时间或通过时间非正时该段归一为 0，表示该分量缺失、由其余分量定位；
// applicationId 为空时返回空串，表示该行无法定位。
func recommendKey(appVal string, recommendedSec, passSec int64) string {
	appID := normalizeID(appVal)
	if appID == "" {
		return ""
	}
	return appID + compositeKeySep + strconv.FormatInt(max(recommendedSec, 0), 10) +
		compositeKeySep + strconv.FormatInt(max(passSec, 0), 10)
}

// splitRecommendKey 拆出组合键中的 applicationId、秒级推荐时间与秒级通过时间；格式不符时 ok 为 false。
func splitRecommendKey(key string) (appID string, recommendedSec, passSec int64, ok bool) {
	parts := strings.SplitN(key, compositeKeySep, 3)
	if len(parts) != 3 {
		return "", 0, 0, false
	}
	rec, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return "", 0, 0, false
	}
	pass, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return "", 0, 0, false
	}
	return parts[0], rec, pass, true
}

// recommendSecFromCell 把飞书 recommendedTime 列回读值（Unix 毫秒，数字列回读可能为科学计数法）归一为秒级。
// 空串、「-」或非正数视为无推荐时间，返回 (0, true)；非数字的脏值返回 false，调用方不应以此定位行。
func recommendSecFromCell(s string) (int64, bool) {
	ms, ok := recommendMsFromCell(s)
	return ms / 1000, ok
}

// recommendMsFromCell 把飞书 recommendedTime 列回读值归一为 Unix 毫秒（消化科学计数法）。
// 空串、「-」或非正数视为无推荐时间，返回 (0, true)；非数字的脏值返回 false。
// 面试同步按毫秒与面试时间比较（FB-9），报表回写按秒拼组合键（经 recommendSecFromCell）。
func recommendMsFromCell(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == noRecommendedTimeMark {
		return 0, true
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	if f <= 0 {
		return 0, true
	}
	return int64(f), true
}

// parseReportTimeSec 把报表组合键时间列（「推荐时间」「用人部门回复时间」，yyyy-MM-dd HH:mm:ss，无时区）
// 按北京时间解析为秒级 Unix 时间。空串或「-」视为该分量缺失，返回 (0, true)；其余格式不符的值返回 false。
// 不走共享库 ParseEpochMillisUTC：它把无时区字符串当 UTC，会与接口毫秒差 8 小时。
func parseReportTimeSec(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == noRecommendedTimeMark {
		return 0, true
	}
	t, err := time.ParseInLocation(handleTimeLayout, s, beijingLocation)
	if err != nil {
		return 0, false
	}
	return t.Unix(), true
}

// keyLabels 把组合键转成日志可读形式（applicationId@推荐时间秒，0 表示无推荐时间），不改动入参。
func keyLabels(keys []string) []string {
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, strings.ReplaceAll(key, compositeKeySep, keyLabelSep))
	}
	return out
}

// buildReportExistingRows 按三段组合键索引人才台账报表现有记录：推荐时间、通过时间（通过日期列）为空、0 或「-」时
// 该段按 0 归一（含改键前写入的存量行）。applicationId 为空的行不进索引；任一键列出现非数字脏值时该行不进索引
// 并汇总记 warning；同一组合键有多行时按 recordID 取首条，其余汇总记 warning、不改动。
func buildReportExistingRows(ctx context.Context, records map[string]lark.ExistingRecord, appCol, recCol, passCol string) map[string]existingRow {
	recordIDs := make([]string, 0, len(records))
	for id := range records {
		recordIDs = append(recordIDs, id)
	}
	sort.Strings(recordIDs)

	var (
		keyed      = make(map[string]existingRow, len(records))
		invalidRec []string
		duplicated []string
	)
	for _, recordID := range recordIDs {
		rec := records[recordID]
		recSec, ok := recommendSecFromCell(rec.Fields[recCol])
		if !ok {
			invalidRec = append(invalidRec, recordID)
			continue
		}
		passSec, ok := recommendSecFromCell(rec.Fields[passCol])
		if !ok {
			invalidRec = append(invalidRec, recordID)
			continue
		}
		key := recommendKey(rec.Fields[appCol], recSec, passSec)
		if key == "" {
			continue
		}
		if _, dup := keyed[key]; dup {
			duplicated = append(duplicated, recordID)
			continue
		}
		keyed[key] = existingRow{recordID: recordID, fields: rec.Fields, personIDs: personIDsOf(rec.Persons)}
	}
	if len(invalidRec) > 0 {
		logger.Warningf(ctx, "report-sync: %d 条记录的 %s 或 %s 列不是数字, 不参与匹配; recordID 样例(最多 %d 个)=%v",
			len(invalidRec), recCol, passCol, reportOnlySampleSize, head(invalidRec, reportOnlySampleSize))
	}
	if len(duplicated) > 0 {
		logger.Warningf(ctx, "report-sync: %d 条记录与其它记录组合键重复(同一 applicationId + 推荐时间 + 通过时间), 只按 recordID 最小的一条匹配, 其余不改动; recordID 样例(最多 %d 个)=%v",
			len(duplicated), reportOnlySampleSize, head(duplicated, reportOnlySampleSize))
	}
	return keyed
}

// RunReportSync 执行需求3 人才台账报表回写：拉取 EhrApplications 名单与基础字段、按通过记录展开为行、
// 合并报表评分，与人才台账报表现有记录做字段级比对后统一批量写入。
//   - report_bitable_table_id 未配置 → 记录 warn 并跳过本轮，不发起任何网络调用、不回退候选人决策表；
//   - EhrApplications 或 GetHandleResult 任一次调用失败 → 返回 error，本轮不写入（名单或行键不完整时不做部分回写）；
//   - recruit_report_ids 为空、单个报表失败、招聘HR 解析失败 → 记录 warn 后降级，不阻断其余列写入。
func RunReportSync(ctx context.Context, cfg *config.Config, mokaClient *mokabackend.Client) error {
	// 人才台账报表不回退候选人决策表：未配置 report_bitable_table_id 时直接跳过，
	// 避免把报表评分误写进候选人决策表。
	if cfg.ReportBitableTableID == "" {
		logger.Warningf(ctx, "report-sync: report_bitable_table_id 未配置, 跳过本轮")
		return nil
	}

	apps, err := fetchReportApplications(ctx, cfg, mokaClient, time.Now())
	if err != nil {
		return err
	}
	if len(apps) == 0 {
		logger.Infof(ctx, "report-sync: 接口名单为空, 本轮无需回写")
		return nil
	}

	// 客户端只负责序列化：招聘HR 人员列的 open_id 由本插件解析后经 Persons 旁路传入，
	// 故声明 user_id_type=open_id，与旁路 id 的签发作用域一致。
	lc := lark.NewClient(cfg.LarkAppID, cfg.LarkAppSecret).
		WithEncoder(lark.Encoder{UserIDType: lark.UserIDTypeOpenID})
	table := lark.Table{AppToken: cfg.BitableAppToken, TableID: cfg.ReportBitableTableID}
	// 先取字段类型再读记录：cellToString 按列类型解码（人员列回读姓名、富文本列拼接），
	// 必须把 ListFields 的结果传给读取函数，否则人员单元格会被按键名嗅探误判。
	fieldTypes, err := lc.ListFields(ctx, table)
	if err != nil {
		return gerror.Wrap(err, "report-sync: 读取字段类型失败")
	}
	existing, err := lc.ListRecordsByID(ctx, table, fieldTypes)
	if err != nil {
		return gerror.Wrap(err, "report-sync: 读取 Bitable 记录失败")
	}
	cols := resolveReportColumns(cfg.ReportFieldMapping)
	apiCols := resolveReportAPIColumns(cfg.ReportAPIFieldMapping)
	// 三段组合键的第三段取通过日期列：未配置时该段恒为 0，同一推荐时间下的多条回复会重新挤在一行，记 warning 便于发现。
	if apiCols.passDate == "" {
		logger.Warningf(ctx, "report-sync: report_api_field_mapping 未配置 %q, 组合键缺少通过时间分量, 同一推荐时间下的多条通过记录会互相覆盖",
			config.ReportFieldKeyPassDate)
	}
	// 按 applicationId + 推荐时间 + 通过时间组合键索引现有行（兼容数字/日期列回读的科学计数法，缺失分量按 0 归一）；
	// 人员列 open_id 集合旁路随之携带。
	existingRows := buildReportExistingRows(ctx, existing, cols.appLarkCol, cols.recLarkCol, apiCols.passDate)
	logger.Infof(ctx, "report-sync: Bitable 已有 %d 条记录, 组合键索引 %d 项", len(existing), len(existingRows))

	// 招聘HR：工号直接取本轮名单的 basicInfo.owner.employeeId（与「简历归属者」同一取值口径）。
	// 列未配置时不建映射；映射为空时不加载解析器，避免无谓查询。
	var (
		ownerMap  map[string]string
		resolveHR func(employeeNos []string) []string
	)
	if resolveReportAPIColumns(cfg.ReportAPIFieldMapping).recruitHR != "" {
		ownerMap = buildOwnerMap(apps)
		if len(ownerMap) > 0 {
			resolveHR = loadOwnerResolver(ctx, cfg)
		}
	}

	res, stats, err := planReportSync(ctx, cfg, mokaClient, apps, existingRows, fieldTypes, ownerMap, resolveHR)
	if err != nil {
		return err
	}
	logger.Infof(ctx, "report-sync: 接口名单 %d 个申请, 通过记录 %d 行, 无 accept 记录 %d 个申请, 报表命中 %d 条, 报表独有 %d 条",
		stats.applications, stats.listed, stats.noAccept, stats.reportHit, stats.reportOnly)
	if len(res.creates) == 0 && len(res.updates) == 0 {
		logger.Infof(ctx, "report-sync: 全部冻结（frozen=%d）, 本轮无需回写", res.frozen)
		return nil
	}

	// 写入前把各行 Fields 按飞书列类型转成强类型（数字列如 recommendedTime → float64、日期列如通过日期 → int64 毫秒，
	// 其余保持文本），共享库只序列化、不再解析。先建后更。
	typeCreateFields(res.creates, fieldTypes)
	typeUpdateFields(res.updates, fieldTypes)
	if len(res.creates) > 0 {
		if _, err := lc.BatchCreate(ctx, table, res.creates, fieldTypes); err != nil {
			return gerror.Wrap(err, "report-sync: 批量新建失败")
		}
	}
	if len(res.updates) > 0 {
		if err := lc.BatchUpdate(ctx, table, res.updates, fieldTypes); err != nil {
			return gerror.Wrap(err, "report-sync: 批量更新失败")
		}
	}
	logger.Infof(ctx, "report-sync: 新建 %d 条, 更新 %d 条, 冻结 %d 条", len(res.creates), len(res.updates), res.frozen)
	return nil
}

// planReportSync 是一轮报表回写的规划编排（不读写飞书）：
//  1. 由 apps 装配按申请的基础字段行，招聘HR 按本轮唯一工号集合解析后分发到人员列旁路；
//  2. 分批查 get_handle_Result 归并通过记录，按通过记录展开为期望行（失败返回 error）；
//  3. 拉取报表评分并按组合键合并进期望行，表内不存在且不可认领的报表独有组合键只记 warning；
//  4. 表内组合键缺分量的行由本轮该申请中分量一致、且最早的期望行认领并补写缺失分量；
//     认领后仍无现有行的仅评分行丢弃；
//  5. 通过日期只补空写入，统一经 planDiff 与现有行比差。
//
// existingRows 为组合键索引（推荐时间或通过时间为空的行对应分量按 0 归一）。
// ownerMap 为 applicationId → HR 工号，resolveHR 为工号 → open_id 解析闭包；任一为空时招聘HR 列跳过。
// planDiff 的跳过列只放 applicationId：recommendedTime 正常命中时两侧数值相等被冻结，认领时随更新补写；
// 推荐时间为 0 的期望行不带该列，不会清空或改写表内值。
func planReportSync(
	ctx context.Context,
	cfg *config.Config,
	mokaClient *mokabackend.Client,
	apps []mokabackend.EhrApplication,
	existingRows map[string]existingRow,
	fieldTypes map[string]int,
	ownerMap map[string]string,
	resolveHR func(employeeNos []string) []string,
) (planResult, reportSyncStats, error) {
	var (
		reportCols = resolveReportColumns(cfg.ReportFieldMapping)
		apiCols    = resolveReportAPIColumns(cfg.ReportAPIFieldMapping)
		baseRows   = buildReportBasicRows(apps, apiCols, reportCols.appLarkCol)
	)

	hrMatched, hrAssigned := assignRecruitHR(baseRows, ownerMap, apiCols.recruitHR, resolveHR)
	logRecruitHRStatus(ctx, apiCols.recruitHR, len(ownerMap), resolveHR != nil, hrMatched, hrAssigned)

	appIDs := make([]int64, 0, len(apps))
	for _, app := range apps {
		appIDs = append(appIDs, app.BasicInfo.ApplicationID)
	}
	stageIDs := []int64{cfg.DeptScreeningStageID, cfg.InterviewStageID}
	records, err := collectAcceptRecords(ctx, mokaClient, appIDs, stageIDs)
	if err != nil {
		return planResult{}, reportSyncStats{}, err
	}
	rows, noAccept := expandAcceptRows(baseRows, records, reportCols.recLarkCol)
	if len(noAccept) > 0 {
		logger.Warningf(ctx, "report-sync: 名单内 %d 个申请没有任何 accept 处理结果, 本轮不写入; 样例(最多 %d 个)=%v",
			len(noAccept), reportOnlySampleSize, head(noAccept, reportOnlySampleSize))
	}

	// listed 取合并前的通过记录行（合并会把报表独有行追加进来）。
	listed := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		listed[row.key] = struct{}{}
	}
	// 报表组合键是否可采纳为「仅更新评分」：表内已有该组合键，或该申请在表内有组合键缺分量、且已知分量与之一致的行。
	partials := indexPartialExistingRows(existingRows)
	known := func(key string) bool {
		if _, ok := existingRows[key]; ok {
			return true
		}
		appID, rec, pass, ok := splitRecommendKey(key)
		if !ok {
			return false
		}
		for _, p := range partials[appID] {
			if p.match(rec, pass) {
				return true
			}
		}
		return false
	}

	scores, scoreStats := collectReportScores(ctx, cfg, mokaClient, reportCols, listed, known)
	rows = mergeReportScores(rows, scores)

	matched, claimed := claimLegacyRows(rows, existingRows, reportCols.recLarkCol, apiCols.passDate)
	if claimed > 0 {
		logger.Infof(ctx, "report-sync: %d 个组合键缺分量的表内行由本轮最早一条通过记录认领, 随更新补写缺失分量", claimed)
	}
	rows, unclaimed := dropUnmatchedScoreOnly(rows, listed, matched)
	applyPassDates(rows, records, matched, apiCols.passDate)

	stats := reportSyncStats{
		applications: len(apps),
		listed:       len(listed),
		noAccept:     len(noAccept),
		reportHit:    scoreStats.listHit + scoreStats.tableHit - unclaimed,
		scoreOnly:    scoreStats.tableHit - unclaimed,
		reportOnly:   scoreStats.dropped + unclaimed,
	}
	return planDiff(rows, matched, []string{reportCols.appLarkCol}, fieldTypes), stats, nil
}

// fetchReportApplications 按 design D2 发起两次 EhrApplications 调用并按 applicationId 归并去重：
// 面试阶段未归档全量拉取（不传申请时间）；面试阶段已归档回溯 cfg.ReportArchivedLookback（可经 sys_config 按天调整）。
// 未归档不设窗口：按申请时间过滤会漏掉在用人部门筛选阶段停留超过窗口才进入面试的候选人。
// 已归档只传 applicationAppliedAtStartTime（Unix 毫秒字符串），不传结束时间；翻页由共享库按 next 游标完成。
// 名单只覆盖面试阶段：尚在用人部门筛选的申请不进本表。applicationId 为 0 的条目记 warning 并跳过。
// 任一次调用失败即返回 error，避免以不完整名单回写。
func fetchReportApplications(ctx context.Context, cfg *config.Config, mokaClient *mokabackend.Client, now time.Time) ([]mokabackend.EhrApplication, error) {
	queries := []reportApplicationQuery{
		{stageID: cfg.InterviewStageID, archived: false},
		{stageID: cfg.InterviewStageID, archived: true, lookback: cfg.ReportArchivedLookback},
	}

	var (
		seen = make(map[int64]struct{})
		out  []mokabackend.EhrApplication
	)
	for _, q := range queries {
		var (
			startTime  string
			startLabel = "不限"
		)
		if q.lookback > 0 {
			startTime, _ = formatMokaTimestampRange(now.Add(-q.lookback), now)
			startLabel = startTime
		}
		archived := q.archived
		apps, err := mokaClient.EhrApplications(ctx, mokabackend.EhrApplicationsQuery{
			StageIDs:                      []int64{q.stageID},
			Archived:                      &archived,
			ApplicationAppliedAtStartTime: startTime,
		})
		if err != nil {
			return nil, gerror.Wrapf(err, "report-sync: 调用 EhrApplications 失败(stageId=%d, archived=%t)", q.stageID, q.archived)
		}
		logger.Infof(ctx, "report-sync: EhrApplications stageId=%d archived=%t 起始=%s 拉取 %d 条", q.stageID, q.archived, startLabel, len(apps))

		for _, app := range apps {
			id := app.BasicInfo.ApplicationID
			if id <= 0 {
				logger.Warningf(ctx, "report-sync: EhrApplications 返回缺少 applicationId 的申请(stageId=%d, 姓名=%q), 跳过", q.stageID, app.BasicInfo.Name)
				continue
			}
			// 同一申请不会同时处于未归档与已归档，去重只为防御。
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, app)
		}
	}
	return out, nil
}

// reportSourceName 返回「简历来源」列写入值。Moka 用 basicInfo.sourceName 表达渠道、
// 用 basicInfo.sourceType 表达来源方式（1 主动搜索、2 主动投递、3 人才推荐）：仅当
// sourceName 精确等于「Boss直聘」且 sourceType 为 1、2 时追加「-搜」「-投」后缀；
// sourceType 为 3、缺失或为其它值时原样返回。sourceName 按精确匹配，不做前缀或模糊
// 匹配，避免改坏运营自定义或已带后缀的渠道取值。
func reportSourceName(info mokabackend.ApplicationBasicInfo) string {
	if info.SourceName != sourceNameBoss {
		return info.SourceName
	}
	switch info.SourceType.String() {
	case mokabackend.SourceTypeSearch:
		return sourceNameBoss + sourceNameBossSearchSuffix
	case mokabackend.SourceTypeApply:
		return sourceNameBoss + sourceNameBossApplySuffix
	default:
		return info.SourceName
	}
}

// buildReportBasicRows 把 EhrApplications 申请装配为按申请的基础字段行（键为 applicationId，值均为字符串，
// typeFields 尚未执行），随后由 expandAcceptRows 按通过记录展开为最终期望行。
// 学历直接用 academicDegree 中文原值；联系方式只写手机号、邮箱单独写个人邮箱列；从业年限为 0 时仍写 0。
// 岗位级别按业务要求不同步。文本值为空的列不写入（不清空表中已有值，也避免向
// 选项类列写入空串被飞书拒绝）。applicationId 列恒定写入，更新时被 planDiff 的 keyCols 跳过。
func buildReportBasicRows(apps []mokabackend.EhrApplication, cols reportAPIColumns, appCol string) []desiredRow {
	rows := make([]desiredRow, 0, len(apps))
	for _, app := range apps {
		info := app.BasicInfo
		key := strconv.FormatInt(info.ApplicationID, 10)
		row := lark.WriteRow{appCol: key}
		setNonEmptyCol(row, cols.name, info.Name)
		setNonEmptyCol(row, cols.jobTitle, app.JobInfo.Title)
		setNonEmptyCol(row, cols.academicDegree, info.AcademicDegree)
		setNonEmptyCol(row, cols.contact, info.Phone)
		setNonEmptyCol(row, cols.email, info.Email)
		setNonEmptyCol(row, cols.source, reportSourceName(info))
		// 从业年限 0 是有效值（应届/无经验），与候选人决策表口径一致照写。
		setCol(row, cols.experience, strconv.Itoa(info.Experience))
		rows = append(rows, desiredRow{key: key, fields: row})
	}
	return rows
}

// setNonEmptyCol 仅在列名与值（TrimSpace 后）都非空时写入。
func setNonEmptyCol(row lark.WriteRow, col, val string) {
	if strings.TrimSpace(val) == "" {
		return
	}
	setCol(row, col, val)
}

// assignRecruitHR 为按申请的基础字段行填充「招聘HR」人员列旁路。先收集本轮名单涉及的唯一工号，每个工号只解析一次
// （resolveHR 由 loadOwnerResolver 一次批量加载、后续为内存查找），再按 applicationId 分发，
// 解析次数随 HR 人数而非行数增长。列未配置、ownerMap 为空、解析器为 nil、未命中工号或解析不到
// open_id 时该行不写人员列，不影响其余列。
// 返回本轮在名单中命中归属人工号的行数（matched）与实际解析到 open_id 并写入的行数（assigned），
// 供调用方记录降级原因。
func assignRecruitHR(rows []desiredRow, ownerMap map[string]string, hrCol string, resolveHR func(employeeNos []string) []string) (matched, assigned int) {
	if hrCol == "" || len(ownerMap) == 0 || resolveHR == nil {
		return 0, 0
	}
	idsByEmpNo := make(map[string][]string)
	for _, row := range rows {
		empNo := ownerMap[row.key]
		if empNo == "" {
			continue
		}
		matched++
		if _, resolved := idsByEmpNo[empNo]; resolved {
			continue
		}
		idsByEmpNo[empNo] = resolveHR([]string{empNo})
	}
	for i := range rows {
		ids := idsByEmpNo[ownerMap[rows[i].key]]
		if len(ids) == 0 {
			continue
		}
		rows[i].persons = map[string][]string{hrCol: ids}
		assigned++
	}
	return matched, assigned
}

// logRecruitHRStatus 记录「招聘HR」人员列的取值结果。该列的多条降级路径都静默跳过，
// 排障时只能靠这条汇总判断卡在哪一步（列未配置 / 名单无归属人工号 / 解析器不可用 /
// 命中但解析不到 open_id）。
func logRecruitHRStatus(ctx context.Context, hrCol string, ownerRows int, resolverOK bool, matched, assigned int) {
	switch {
	case hrCol == "":
		logger.Warningf(ctx, "report-sync: 招聘HR 列未配置(report_api_field_mapping 缺 %q), 该列本轮不写入", config.ReportFieldKeyRecruitHR)
	case ownerRows == 0:
		logger.Warningf(ctx, "report-sync: 本轮名单没有任何 basicInfo.owner 工号, 招聘HR 列本轮不写入")
	case !resolverOK:
		logger.Warningf(ctx, "report-sync: 工号→open_id 解析器不可用(employee-core 未绑定或查询失败), 招聘HR 列本轮不写入")
	case matched == 0:
		logger.Warningf(ctx, "report-sync: 本轮名单未命中任何归属人工号(owner 映射 %d 条), 招聘HR 列本轮不写入", ownerRows)
	case assigned < matched:
		logger.Warningf(ctx, "report-sync: 招聘HR 列 owner 命中 %d 行, 仅 %d 行解析到 open_id(检查员工是否已在写表格的飞书应用下建立身份)", matched, assigned)
	default:
		logger.Infof(ctx, "report-sync: 招聘HR 列 owner 命中 %d 行, 已解析并写入 %d 行", matched, assigned)
	}
}

// collectAcceptRecords 把 applicationId 每 handleResultBatchSize 个一批调用 get_handle_Result
// （stageIdList 传 stageIDs），把 handleResult==accept 的结果按「applicationId + 推荐时间 + 通过时间（均为秒级）」
// 归并为通过记录：recommendedTime 为 0 或负数时该段归为 0；handleTime 为空或无法解析时该段归为 0 并记 warning；
// 同一推荐时间下不同 handleTime 的多次回复各成一条记录。推荐时间保留同秒内最小毫秒原值，
// 通过时间即该条记录的 handleTime 毫秒（按北京时间解析），同时作为该行的通过日期。
// 任一批次失败即返回 error：通过记录决定行键，不完整时本轮不写入。
func collectAcceptRecords(ctx context.Context, mokaClient *mokabackend.Client, appIDs, stageIDs []int64) (map[string]acceptRecord, error) {
	records := make(map[string]acceptRecord)
	for start := 0; start < len(appIDs); start += handleResultBatchSize {
		end := min(start+handleResultBatchSize, len(appIDs))
		results, err := mokaClient.GetHandleResult(ctx, appIDs[start:end], stageIDs)
		if err != nil {
			return nil, gerror.Wrapf(err, "report-sync: 调用 GetHandleResult 失败(第 %d~%d 个申请), 本轮不写入", start+1, end)
		}
		for _, r := range results {
			if r.HandleResult != mokabackend.HandleResultAccept {
				continue
			}
			passMs, ok := parseHandleTimeMillis(r.HandleTime.String())
			if !ok {
				passMs = 0
				logger.Warningf(ctx, "report-sync: applicationId=%d 的 handleTime=%q 无法解析, 该记录通过时间按 0 拼键且不写通过日期",
					r.ApplicationID, r.HandleTime.String())
			}
			recMs := max(r.RecommendedTime, 0)
			key := recommendKey(strconv.FormatInt(r.ApplicationID, 10), recMs/1000, passMs/1000)
			if key == "" {
				continue
			}
			rec, seen := records[key]
			if !seen || recMs < rec.recommendedMs {
				rec.appID = r.ApplicationID
				rec.recommendedMs = recMs
			}
			rec.passMs = passMs
			records[key] = rec
		}
	}
	return records, nil
}

// parseHandleTimeMillis 把 handleTime（yyyy-MM-dd HH:mm:ss，无时区）按北京时间解析为毫秒。
// 空串或格式不符时返回 false。
func parseHandleTimeMillis(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	t, err := time.ParseInLocation(handleTimeLayout, s, beijingLocation)
	if err != nil {
		return 0, false
	}
	return t.UnixMilli(), true
}

// expandAcceptRows 把按申请装配的基础字段行展开为按通过记录的期望行：同一申请的每条通过记录各占一行，
// 键为组合键；推荐时间非零时 recommendedTime 列写入接口毫秒原值（由 typeFields 按列类型转换），为 0 时不写该列，
// 表内该列保持为空。其余基础字段与招聘HR 人员旁路在各行重复。同一申请的多行按推荐时间升序排列，保证输出稳定。
// 没有任何 accept 的申请不产出行，其 applicationId 按名单顺序返回，供调用方汇总记 warning。
func expandAcceptRows(baseRows []desiredRow, records map[string]acceptRecord, recCol string) (rows []desiredRow, noAccept []string) {
	keysByApp := make(map[string][]string, len(records))
	for key, rec := range records {
		appID := strconv.FormatInt(rec.appID, 10)
		keysByApp[appID] = append(keysByApp[appID], key)
	}
	rows = make([]desiredRow, 0, len(records))
	for _, base := range baseRows {
		keys := keysByApp[base.key]
		if len(keys) == 0 {
			noAccept = append(noAccept, base.key)
			continue
		}
		sort.Slice(keys, func(i, j int) bool {
			a, b := records[keys[i]], records[keys[j]]
			if a.recommendedMs != b.recommendedMs {
				return a.recommendedMs < b.recommendedMs
			}
			return a.passMs < b.passMs
		})
		for _, key := range keys {
			fields := maps.Clone(base.fields)
			if ms := records[key].recommendedMs; ms > 0 {
				fields[recCol] = strconv.FormatInt(ms, 10)
			}
			rows = append(rows, desiredRow{key: key, fields: fields, persons: base.persons})
		}
	}
	return rows, noAccept
}

// partialExistingRow 是组合键缺分量的现有行在认领判定中用到的最小投影：已知分量必须与期望行一致，
// 缺失分量（0）不约束。创建时间在 existingRows 的 recordID 顺序中体现，这里只保留分量。
type partialExistingRow struct {
	recommendedSec int64 // 表内推荐时间（秒级）；0 表示缺失
	passSec        int64 // 表内通过日期（秒级）；0 表示缺失
}

// match 判断现有行的已知分量是否与期望行的分量相容：现有行已知的分量必须与期望行相等。
func (p partialExistingRow) match(recommendedSec, passSec int64) bool {
	return (p.recommendedSec <= 0 || p.recommendedSec == recommendedSec) &&
		(p.passSec <= 0 || p.passSec == passSec)
}

// indexPartialExistingRows 按 applicationId 汇总组合键缺分量的现有行（推荐时间或通过时间为 0）。
// 三分量都已知的行只能精确匹配，不参与认领。返回的切片顺序不影响判定结果，供 known 判定报表键能否采纳。
func indexPartialExistingRows(existingRows map[string]existingRow) map[string][]partialExistingRow {
	out := make(map[string][]partialExistingRow, len(existingRows))
	for key := range existingRows {
		appID, rec, pass, ok := splitRecommendKey(key)
		if !ok || (rec > 0 && pass > 0) {
			continue
		}
		out[appID] = append(out[appID], partialExistingRow{recommendedSec: rec, passSec: pass})
	}
	return out
}

// claimLegacyRows 返回本轮比差用的现有行索引与认领条数。组合键缺分量的表内行（推荐时间为空、通过时间为空或都空）
// 在本申请内按已存在的分量匹配本轮期望行（名单行与报表评分行合并后）：
//   - 期望行的对应分量必须与现有行的全部非空分量相等（推荐时间/通过时间都已知的现有行不认领，只能精确匹配）；
//   - 该期望行在表内不能已有精确匹配，也不能被其它现有行认领；
//   - 满足条件时由推荐时间、通过时间最早的一条认领该行，按差异更新；期望行未带缺失分量时补入秒级值对应的毫秒，
//     随更新一并补写。
//
// 两段都为 0 的存量行视为无已知分量，由该申请最早的期望行认领（等价于 FB-8 的「最早一条」）。
// 不修改入参 existingRows。
func claimLegacyRows(rows []desiredRow, existingRows map[string]existingRow, recCol, passCol string) (map[string]existingRow, int) {
	matched := make(map[string]existingRow, len(existingRows))
	maps.Copy(matched, existingRows)

	var (
		index        = make(map[string]int, len(rows))
		desiredByApp = make(map[string][]string, len(rows))
	)
	for i, row := range rows {
		index[row.key] = i
		appID, _, _, ok := splitRecommendKey(row.key)
		if !ok {
			continue
		}
		desiredByApp[appID] = append(desiredByApp[appID], row.key)
	}
	// 组内按推荐时间、通过时间升序，认领时取最早一条，保证同一轮次结果稳定。
	for _, keys := range desiredByApp {
		sort.Slice(keys, func(i, j int) bool {
			_, recI, passI, _ := splitRecommendKey(keys[i])
			_, recJ, passJ, _ := splitRecommendKey(keys[j])
			if recI != recJ {
				return recI < recJ
			}
			return passI < passJ
		})
	}

	// 现有行按组合键字典序遍历，认领顺序与 map 迭代顺序无关。
	existingKeys := make([]string, 0, len(existingRows))
	for key := range existingRows {
		existingKeys = append(existingKeys, key)
	}
	sort.Strings(existingKeys)

	var (
		claimedSet = make(map[string]struct{}, len(rows))
		claimed    int
	)
	for _, eKey := range existingKeys {
		if _, exact := index[eKey]; exact {
			continue // 本轮有精确匹配的期望行，无需认领。
		}
		eApp, eRec, ePass, ok := splitRecommendKey(eKey)
		if !ok || (eRec > 0 && ePass > 0) {
			continue // 组合键三段齐全的行只能精确匹配。
		}
		for _, dKey := range desiredByApp[eApp] {
			if _, used := claimedSet[dKey]; used {
				continue
			}
			if _, hit := existingRows[dKey]; hit {
				continue // 该期望行在表内已有精确匹配，不能被认领。
			}
			_, dRec, dPass, _ := splitRecommendKey(dKey)
			if (eRec > 0 && eRec != dRec) || (ePass > 0 && ePass != dPass) {
				continue
			}
			matched[dKey] = existingRows[eKey]
			claimedSet[dKey] = struct{}{}
			row := rows[index[dKey]]
			if dRec > 0 {
				if _, has := row.fields[recCol]; !has {
					row.fields[recCol] = strconv.FormatInt(dRec*1000, 10)
				}
			}
			if dPass > 0 && passCol != "" {
				if _, has := row.fields[passCol]; !has {
					row.fields[passCol] = strconv.FormatInt(dPass*1000, 10)
				}
			}
			claimed++
			break
		}
	}
	return matched, claimed
}

// dropUnmatchedScoreOnly 丢弃不在名单、认领后仍无现有行可匹配的仅评分期望行：这类行来自「该申请表内只有缺分量的旧行、
// 但本条记录不是最早匹配」的报表评分，若交给 planDiff 会被误建成只有评分列的新行。
// 返回保留的行与丢弃条数（计入报表独有）。
func dropUnmatchedScoreOnly(rows []desiredRow, listed map[string]struct{}, matched map[string]existingRow) ([]desiredRow, int) {
	var (
		kept    = make([]desiredRow, 0, len(rows))
		dropped int
	)
	for _, row := range rows {
		_, inList := listed[row.key]
		_, hit := matched[row.key]
		if inList || hit {
			kept = append(kept, row)
			continue
		}
		dropped++
	}
	return kept, dropped
}

// applyPassDates 把每条通过记录的通过日期（该条 handleTime）毫秒写入对应期望行，语义为只补空、不覆盖：
// 命中现有行（含认领的行）且该列已有值时不写入该列（等价于从期望值中移除，不参与比对）；现有行为空或新建行时
// 写入毫秒字符串，由 typeFields 按列类型转 int64。列未配置、无通过记录或该条 handleTime 缺失时跳过。
func applyPassDates(rows []desiredRow, records map[string]acceptRecord, existingRows map[string]existingRow, passCol string) {
	if passCol == "" || len(records) == 0 {
		return
	}
	for _, row := range rows {
		rec, ok := records[row.key]
		if !ok || rec.passMs <= 0 {
			continue
		}
		if ex, hit := existingRows[row.key]; hit && strings.TrimSpace(ex.fields[passCol]) != "" {
			continue
		}
		row.fields[passCol] = strconv.FormatInt(rec.passMs, 10)
	}
}

// mergeReportScores 把评分列并入同一组合键的通过记录期望行。同名列以基础字段为准
// （评分列正常不会与基础列重名；applicationId 列两侧同值）。
// 报表命中、但本轮不在名单里的组合键（scores 中未出现在 rows 的键）追加为「仅评分列」的期望行：
// 它们只可能命中人才台账报表已有或可认领的记录，因此只会产生更新，不会新建，也不会刷新基础字段
// （认领后仍无匹配的由 dropUnmatchedScoreOnly 丢弃）。追加顺序按键排序，保证输出稳定。
func mergeReportScores(rows []desiredRow, scores map[string]lark.WriteRow) []desiredRow {
	index := make(map[string]int, len(rows))
	for i := range rows {
		index[rows[i].key] = i
		for col, v := range scores[rows[i].key] {
			if _, exists := rows[i].fields[col]; exists {
				continue
			}
			rows[i].fields[col] = v
		}
	}

	scoreOnly := make([]desiredRow, 0, len(scores))
	for key, scoreRow := range scores {
		if _, ok := index[key]; ok {
			continue
		}
		fields := make(lark.WriteRow, len(scoreRow))
		maps.Copy(fields, scoreRow)
		scoreOnly = append(scoreOnly, desiredRow{key: key, fields: fields})
	}
	sort.Slice(scoreOnly, func(i, j int) bool { return scoreOnly[i].key < scoreOnly[j].key })
	return append(rows, scoreOnly...)
}

// reportKeyIndexes 是报表组合键三列在报表 rows 中的 dataIndex。
type reportKeyIndexes struct {
	app   string // 「申请」列 dataIndex
	rec   string // 「推荐时间」列 dataIndex
	reply string // 「用人部门回复时间」列 dataIndex
}

// mapReportColumns 按 report_field_mapping 将报表 headers 映射为回写用的列索引。
// 组合键列按固定 Moka 标题「申请」「推荐时间」「用人部门回复时间」匹配取得各自的 dataIndex；值列按各自的 Moka
// 报表列标题（源）匹配报表 headers 的 title 取得 dataIndex，映射到飞书目标列名（value）。返回值：
//   - keys：组合键三列在报表 rows 中的 dataIndex
//   - colIndex：飞书目标列名 → 报表 dataIndex（回写值列用）
//
// 任一组合键列缺失时返回 error。值列按**飞书目标列分组**判断缺失：同一飞书目标列可由多个 Moka
// 源列供给（如匹配度等级-初/中/高 → 匹配度等级），任一源列在报表中命中即视为该目标列成功；
// 只有当该目标列的**全部**候选源列都缺失时，才记录一条 warn 并跳过该列，不阻断整轮同步。
func mapReportColumns(ctx context.Context, headers []mokabackend.ReportHeader, cols reportColumns) (reportKeyIndexes, map[string]string, error) {
	byTitle := make(map[string]string, len(headers))
	for _, h := range headers {
		byTitle[h.Title] = h.DataIndex
	}

	var keys reportKeyIndexes
	for _, k := range []struct {
		title string
		dst   *string
	}{
		{config.ReportSourceApplicationTitle, &keys.app},
		{config.ReportSourceRecommendedTimeTitle, &keys.rec},
		{config.ReportSourceReplyTimeTitle, &keys.reply},
	} {
		di, ok := byTitle[k.title]
		if !ok {
			return reportKeyIndexes{}, nil, gerror.Newf("report-sync: 报表 headers 中缺少组合键列 %q", k.title)
		}
		*k.dst = di
	}

	// candidates 把 cols.values（Moka 源列标题 → 飞书目标列名）按飞书目标列（value）反向聚合为
	// 「飞书目标列 → 候选 Moka 源列列表」。分组信息完全来自配置（value 相同的 key 归为一组），
	// 不写死任何列名；运营在 report_field_mapping 里让多个源列填同一个飞书列名，即构成一组多源候选。
	// 以此实现「同一目标列的全部候选源列都缺失才告警一条」，避免多源列缺失时逐条刷屏。
	candidates := make(map[string][]string, len(cols.values))
	for mokaTitle, larkCol := range cols.values {
		candidates[larkCol] = append(candidates[larkCol], mokaTitle)
	}

	colIndex := make(map[string]string, len(candidates))
	for larkCol, sources := range candidates {
		matched := false
		for _, mokaTitle := range sources {
			if di, ok := byTitle[mokaTitle]; ok {
				colIndex[larkCol] = di
				matched = true
				break // 任一候选源列命中即可；多源同目标时取首个命中的源列。
			}
		}
		if !matched {
			logger.Warningf(ctx, "report-sync: 目标列 %q 在报表 headers 中无匹配源列（候选源列: %v）", larkCol, sources)
		}
	}
	return keys, colIndex, nil
}

// reportCellText 取报表行某 dataIndex 的文本值；缺失或为 nil 时返回空串。
func reportCellText(rowData map[string]any, dataIndex string) string {
	v, ok := rowData[dataIndex]
	if !ok || v == nil {
		return ""
	}
	return fmt.Sprintf("%v", v)
}

// buildReportDesired 将报表行转换为评分期望行：键为「申请 + 推荐时间 + 用人部门回复时间」三段组合键
// （时间列为空或「-」时该段为 0），字段含 applicationId 列与命中的评分列（值均为字符串，typeFields 尚未执行）。
// 不写 recommendedTime 与通过日期列：名单行已带接口毫秒原值，仅评分行只在认领表内缺分量行时补写，
// 避免报表秒级值与表内毫秒值来回翻写。
// 「申请」为空或任一时间列格式无法解析的行跳过，返回其「申请@推荐时间@回复时间」样例供调用方汇总记 warning。
// 报表无人员列，故期望行不含 persons 旁路。
func buildReportDesired(rows []map[string]any, colIndex map[string]string, keys reportKeyIndexes, appCol string) ([]desiredRow, []string) {
	var (
		desired []desiredRow
		skipped []string
	)
	for _, rowData := range rows {
		var (
			appVal   = normalizeID(reportCellText(rowData, keys.app))
			recVal   = reportCellText(rowData, keys.rec)
			replyVal = reportCellText(rowData, keys.reply)
			key      string
		)
		recSec, recOK := parseReportTimeSec(recVal)
		replySec, replyOK := parseReportTimeSec(replyVal)
		if recOK && replyOK {
			key = recommendKey(appVal, recSec, replySec)
		}
		if key == "" {
			skipped = append(skipped, appVal+keyLabelSep+recVal+keyLabelSep+replyVal)
			continue
		}

		row := make(lark.WriteRow, len(colIndex)+1)
		for larkCol, dataIndex := range colIndex {
			if v, ok := rowData[dataIndex]; ok {
				row[larkCol] = fmt.Sprintf("%v", v)
			}
		}
		row[appCol] = appVal
		desired = append(desired, desiredRow{key: key, fields: row})
	}
	return desired, skipped
}

// collectReportScores 遍历 cfg.RecruitReportIDs 逐表拉取报表评分，按「申请 + 推荐时间」组合键归并为评分列：
// 同一组合键在多个报表命中时，同列后出现的报表覆盖先出现的值（按配置顺序）。
// 采纳范围是「名单通过记录 listed」∪「known 判定为表内已有或可认领的组合键」：前者用于新建与更新，后者只更新评分列。
// 两者都没有的组合键按报表聚合记一条 warning（含报表 ID 与最多 reportOnlySampleSize 个样例），不新建。
// recruit_report_ids 为空、单个报表拉取失败、无行数据、缺少组合键列或无待同步评分列时记录日志并跳过该部分，
// 不阻断基础字段回写；「申请」为空或推荐时间格式无法解析的报表行按报表汇总记 warning（空与「-」视为无推荐时间，不告警）。
func collectReportScores(ctx context.Context, cfg *config.Config, mokaClient *mokabackend.Client, cols reportColumns, listed map[string]struct{}, known func(key string) bool) (map[string]lark.WriteRow, reportScoreStats) {
	if len(cfg.RecruitReportIDs) == 0 {
		logger.Warningf(ctx, "report-sync: recruit_report_ids 未配置, 跳过评分列, 基础字段照常回写")
		return nil, reportScoreStats{}
	}

	var (
		scores    = make(map[string]lark.WriteRow)
		dropped   = make(map[string]struct{})
		droppedID []string
	)
	// 名单样例按字典序固定，便于跨轮次比对同一批组合键。
	listedSample := make([]string, 0, len(listed))
	for key := range listed {
		listedSample = append(listedSample, key)
	}
	sort.Strings(listedSample)
	for _, reportID := range cfg.RecruitReportIDs {
		report, err := mokaClient.GetReportData(ctx, reportID)
		if err != nil {
			logger.Warningf(ctx, "report-sync: GetReportData reportId=%d 失败, 跳过该表: %v", reportID, err)
			continue
		}
		if report == nil || len(report.Rows) == 0 {
			logger.Infof(ctx, "report-sync: reportId=%d 无报表行数据", reportID)
			continue
		}

		keys, colIndex, err := mapReportColumns(ctx, report.Headers, cols)
		if err != nil {
			logger.Warningf(ctx, "report-sync: reportId=%d 列解析失败, 跳过该表: %v", reportID, err)
			continue
		}
		if len(colIndex) == 0 {
			logger.Warningf(ctx, "report-sync: reportId=%d 无待同步的评分列", reportID)
			continue
		}

		desired, skipped := buildReportDesired(report.Rows, colIndex, keys, cols.appLarkCol)
		if len(skipped) > 0 {
			logger.Warningf(ctx, "report-sync: reportId=%d 有 %d 行「申请」为空或「推荐时间」「用人部门回复时间」格式无法解析(期望 %s, 空或 %q 视为该分量缺失), 跳过; 「申请@推荐时间@回复时间」样例(最多 %d 个)=%v",
				reportID, len(skipped), handleTimeLayout, noRecommendedTimeMark, reportOnlySampleSize, head(skipped, reportOnlySampleSize))
		}
		var (
			reportDropped []string
			matchedRows   int
			reportSample  []string
		)
		for _, d := range desired {
			if len(reportSample) < reportSampleSize {
				reportSample = append(reportSample, d.key)
			}
			if _, ok := listed[d.key]; !ok && !known(d.key) {
				reportDropped = append(reportDropped, d.key)
				if _, dup := dropped[d.key]; !dup {
					dropped[d.key] = struct{}{}
					droppedID = append(droppedID, d.key)
				}
				continue
			}
			matchedRows++
			if scores[d.key] == nil {
				scores[d.key] = make(lark.WriteRow, len(d.fields))
			}
			maps.Copy(scores[d.key], d.fields)
		}
		if len(reportDropped) > 0 {
			logger.Warningf(ctx, "report-sync: reportId=%d 有 %d 个「申请@推荐时间」既不在名单通过记录、也不在人才台账报表中, 不新建; 样例(最多 %d 个)=%v",
				reportID, len(reportDropped), reportOnlySampleSize, keyLabels(head(reportDropped, reportOnlySampleSize)))
		}
		// 整张报表都与名单和表内记录无交集时，单看一侧的样例无法判断是「取值不同」还是「ID/时间形态不同」，
		// 故把报表样例与名单样例并排打出来，供人工直接比对。
		if matchedRows == 0 && len(reportSample) > 0 {
			logger.Warningf(ctx, "report-sync: reportId=%d 与本轮名单及表内记录均无交集; 报表「申请@推荐时间」样例=%v, 名单样例=%v",
				reportID, keyLabels(reportSample), keyLabels(head(listedSample, reportSampleSize)))
		}
	}

	var stats reportScoreStats
	for key := range scores {
		if _, ok := listed[key]; ok {
			stats.listHit++
			continue
		}
		stats.tableHit++
	}
	stats.dropped = len(droppedID)
	return scores, stats
}

// head 返回切片前 n 个元素；不足 n 个时原样返回。用于日志样例，避免整行过长。
func head(items []string, n int) []string {
	if len(items) <= n {
		return items
	}
	return items[:n]
}
