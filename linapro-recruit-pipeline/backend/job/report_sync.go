// Package job 实现 linapro-recruit-pipeline 插件的人才台账报表回写定时任务（需求3）。
// 人才台账报表的一行由两路数据按 applicationId 合并而成：
//   - 基础字段与名单：EhrApplications 按「面试阶段 × 归档状态」两次拉取（未归档 7 天、已归档 2 天），
//     列映射来自 config.ReportAPIFieldMapping；
//     招聘HR 走 basicInfo.owner.employeeId → empcap 解析 open_id 的人员列旁路；
//     通过日期取 get_handle_Result 最早一条 accept 的 handleTime，只补空不覆盖。
//   - 评分字段：Moka 招聘报表（GetReportData），列映射来自 config.ReportFieldMapping，
//     key 为 Moka 报表列标题（源）、value 为飞书目标列名，只负责评分列。
//
// 名单以 EhrApplications 为准：报表独有的 applicationId 若在人才台账报表中已存在，只更新其评分列
// （基础字段不刷新）；既不在名单、表中也没有的只记 warning，不新建。已写入后被归档或移出阶段的
// 行基础字段保持不动；评分列只要报表仍提供就继续更新。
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
	// handleTimeLayout 是 get_handle_Result 返回的 handleTime 格式（无时区，按北京时间解释）。
	handleTimeLayout = "2006-01-02 15:04:05"
	// defaultReportAppColumn 是 report_field_mapping 未配置「申请」目标列时的唯一键飞书列名。
	defaultReportAppColumn = "applicationId"
	// reportOnlySampleSize 是「报表独有 applicationId」warning 中最多列出的样例个数：
	// 报表独有数量可能上百，全量打印会让单行日志过长，只留样例供比对 ID 口径。
	reportOnlySampleSize = 10
	// reportSampleSize 是「报表与名单零交集」warning 中两侧各自最多列出的样例个数。
	reportSampleSize = 5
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
	// appLarkCol 是 applicationId 唯一键对应的飞书目标列名（report_field_mapping 中「申请」的 value），
	// 基础字段与评分字段两路共用该唯一键列。
	appLarkCol string
	// values 是评分列映射：Moka 报表列标题（源）→ 飞书目标列名，不含「申请」唯一键列。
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
	contact        string // 联系方式
	source         string // 简历来源
	recruitHR      string // 招聘HR（人员列）
	passDate       string // 通过日期（日期列）
}

// reportApplicationQuery 描述一次 EhrApplications 拉取的阶段、归档状态与申请时间回溯窗口。
type reportApplicationQuery struct {
	stageID  int64
	archived bool
	lookback time.Duration
}

// reportSyncStats 是一轮规划的名单统计，用于排障日志。
type reportSyncStats struct {
	listed     int // 接口名单数（EhrApplications 去重后的 applicationId 数）
	reportHit  int // 报表命中数（成功取到评分的 applicationId 数，含名单内与表内已有）
	scoreOnly  int // 其中仅因「表内已存在」而只更新评分列的条数
	reportOnly int // 报表独有数（报表有、且名单与表内都没有的 applicationId 数，不新建）
}

// reportScoreStats 是报表评分归并的细分统计，供调用方汇总进 reportSyncStats。
type reportScoreStats struct {
	listHit  int // 名单内命中
	tableHit int // 名单外但表内已有：仅更新评分列
	dropped  int // 名单与表内都没有：丢弃，不新建
}

// resolveReportColumns 从 report_field_mapping 解析人才台账报表列映射。
// 「申请」的 value 作为唯一键飞书列名（未配置回退默认「applicationId」），其余键作为评分列。
// value 为空的项跳过（未映射目标列）。
func resolveReportColumns(m map[string]string) reportColumns {
	cols := reportColumns{
		appLarkCol: m[config.ReportSourceApplicationTitle],
		values:     make(map[string]string, len(m)),
	}
	if cols.appLarkCol == "" {
		cols.appLarkCol = defaultReportAppColumn
	}
	for mokaTitle, larkCol := range m {
		if mokaTitle == config.ReportSourceApplicationTitle || larkCol == "" {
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
		source:         m[config.ReportFieldKeySource],
		recruitHR:      m[config.ReportFieldKeyRecruitHR],
		passDate:       m[config.ReportFieldKeyPassDate],
	}
}

// RunReportSync 执行需求3 人才台账报表回写：拉取 EhrApplications 名单与基础字段、合并报表评分，
// 与人才台账报表现有记录做字段级比对后统一批量写入。
//   - report_bitable_table_id 未配置 → 记录 warn 并跳过本轮，不发起任何网络调用、不回退候选人决策表；
//   - EhrApplications 任一次拉取失败 → 返回 error，本轮不写入（名单不完整时不做部分回写）；
//   - recruit_report_ids 为空、单个报表失败、通过日期或招聘HR 解析失败 → 记录 warn 后降级，
//     不阻断其余列写入。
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
	appCol := resolveReportColumns(cfg.ReportFieldMapping).appLarkCol
	// 按 applicationId 归一化为唯一键，兼容 Bitable 数字列回读的科学计数法；人员列 open_id 集合旁路随之携带。
	existingRows := buildExistingRows(existing, func(f lark.Row) string { return normalizeID(f[appCol]) })
	logger.Infof(ctx, "report-sync: Bitable 已有 %d 条记录, 唯一键索引 %d 项", len(existing), len(existingRows))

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

	res, stats := planReportSync(ctx, cfg, mokaClient, apps, existingRows, fieldTypes, ownerMap, resolveHR)
	logger.Infof(ctx, "report-sync: 接口名单 %d 条, 报表命中 %d 条, 报表独有 %d 条", stats.listed, stats.reportHit, stats.reportOnly)
	if len(res.creates) == 0 && len(res.updates) == 0 {
		logger.Infof(ctx, "report-sync: 全部冻结（frozen=%d）, 本轮无需回写", res.frozen)
		return nil
	}

	// 写入前把各行 Fields 按飞书列类型转成强类型（数字列 → float64、日期列如通过日期 → int64 毫秒，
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
//  1. 由 apps 装配基础字段期望行（每个 applicationId 一行）；
//  2. 招聘HR 按本轮唯一工号集合解析后分发到人员列旁路；
//  3. 通过日期分批查 get_handle_Result 后只补空写入；
//  4. 拉取报表评分并按 applicationId 合并进期望行，报表独有的 applicationId 只记 warning；
//  5. 统一经 planDiff 与现有行比差。
//
// ownerMap 为 applicationId → HR 工号，resolveHR 为工号 → open_id 解析闭包；任一为空时招聘HR 列跳过。
func planReportSync(
	ctx context.Context,
	cfg *config.Config,
	mokaClient *mokabackend.Client,
	apps []mokabackend.EhrApplication,
	existingRows map[string]existingRow,
	fieldTypes map[string]int,
	ownerMap map[string]string,
	resolveHR func(employeeNos []string) []string,
) (planResult, reportSyncStats) {
	var (
		reportCols = resolveReportColumns(cfg.ReportFieldMapping)
		appCol     = reportCols.appLarkCol
		apiCols    = resolveReportAPIColumns(cfg.ReportAPIFieldMapping)
		rows       = buildReportBasicRows(apps, apiCols, appCol)
	)

	hrMatched, hrAssigned := assignRecruitHR(rows, ownerMap, apiCols.recruitHR, resolveHR)
	logRecruitHRStatus(ctx, apiCols.recruitHR, len(ownerMap), resolveHR != nil, hrMatched, hrAssigned)

	if apiCols.passDate != "" {
		appIDs := make([]int64, 0, len(apps))
		for _, app := range apps {
			appIDs = append(appIDs, app.BasicInfo.ApplicationID)
		}
		stageIDs := []int64{cfg.DeptScreeningStageID, cfg.InterviewStageID}
		applyPassDates(rows, collectFirstAcceptTimes(ctx, mokaClient, appIDs, stageIDs), existingRows, apiCols.passDate)
	}

	// listed 取合并前的接口名单（合并会把报表独有行追加进来）。
	listed := make(map[string]struct{}, len(rows))
	existingKeys := make(map[string]struct{}, len(existingRows))
	for _, row := range rows {
		listed[row.key] = struct{}{}
	}
	for key := range existingRows {
		existingKeys[key] = struct{}{}
	}

	scores, scoreStats := collectReportScores(ctx, cfg, mokaClient, reportCols, listed, existingKeys)
	rows = mergeReportScores(rows, scores)

	stats := reportSyncStats{
		listed:     len(listed),
		reportHit:  scoreStats.listHit + scoreStats.tableHit,
		scoreOnly:  scoreStats.tableHit,
		reportOnly: scoreStats.dropped,
	}
	return planDiff(rows, existingRows, []string{appCol}, fieldTypes), stats
}

// fetchReportApplications 按 design D2 发起两次 EhrApplications 调用并按 applicationId 归并去重：
// 面试阶段未归档回溯 cfg.ReportUnarchivedLookback，面试阶段已归档回溯 cfg.ReportArchivedLookback（均可经 sys_config 按天调整）。
// 只传 applicationAppliedAtStartTime（Unix 毫秒字符串），不传结束时间；翻页由共享库按 next 游标完成。
// 名单只覆盖面试阶段：尚在用人部门筛选的申请不进本表。applicationId 为 0 的条目记 warning 并跳过。
// 任一次调用失败即返回 error，避免以不完整名单回写。
func fetchReportApplications(ctx context.Context, cfg *config.Config, mokaClient *mokabackend.Client, now time.Time) ([]mokabackend.EhrApplication, error) {
	queries := []reportApplicationQuery{
		{stageID: cfg.InterviewStageID, archived: false, lookback: cfg.ReportUnarchivedLookback},
		{stageID: cfg.InterviewStageID, archived: true, lookback: cfg.ReportArchivedLookback},
	}

	var (
		seen = make(map[int64]struct{})
		out  []mokabackend.EhrApplication
	)
	for _, q := range queries {
		startTime, _ := formatMokaTimestampRange(now.Add(-q.lookback), now)
		archived := q.archived
		apps, err := mokaClient.EhrApplications(ctx, mokabackend.EhrApplicationsQuery{
			StageIDs:                      []int64{q.stageID},
			Archived:                      &archived,
			ApplicationAppliedAtStartTime: startTime,
		})
		if err != nil {
			return nil, gerror.Wrapf(err, "report-sync: 调用 EhrApplications 失败(stageId=%d, archived=%t)", q.stageID, q.archived)
		}
		logger.Infof(ctx, "report-sync: EhrApplications stageId=%d archived=%t 起始=%s 拉取 %d 条", q.stageID, q.archived, startTime, len(apps))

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

// buildReportBasicRows 把 EhrApplications 申请装配为基础字段期望行（值均为字符串，typeFields 尚未执行）。
// 学历直接用 academicDegree 中文原值；联系方式按「电话 / 邮箱」拼接；从业年限为 0 时仍写 0。
// 岗位级别按业务要求不同步。文本值为空的列不写入（不清空表中已有值，也避免向
// 选项类列写入空串被飞书拒绝）。唯一键列恒定写入，更新时被 planDiff 的 keyCols 跳过。
func buildReportBasicRows(apps []mokabackend.EhrApplication, cols reportAPIColumns, appCol string) []desiredRow {
	rows := make([]desiredRow, 0, len(apps))
	for _, app := range apps {
		info := app.BasicInfo
		key := strconv.FormatInt(info.ApplicationID, 10)
		row := lark.WriteRow{appCol: key}
		setNonEmptyCol(row, cols.name, info.Name)
		setNonEmptyCol(row, cols.jobTitle, app.JobInfo.Title)
		setNonEmptyCol(row, cols.academicDegree, info.AcademicDegree)
		setNonEmptyCol(row, cols.contact, joinContact(info.Phone, info.Email))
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

// assignRecruitHR 为期望行填充「招聘HR」人员列旁路。先收集本轮名单涉及的唯一工号，每个工号只解析一次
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

// collectFirstAcceptTimes 把 applicationId 每 handleResultBatchSize 个一批调用 get_handle_Result
// （stageIdList 传 stageIDs），构建 applicationId → 最早 accept 的 handleTime 毫秒。
// 只取 handleResult==accept 的结果；handleTime 为空或无法解析时记 warning 并跳过该条。
// 任一批次失败即记 warning 并返回 nil，调用方本轮跳过通过日期列，不阻断其余列。
// recommendedTime 不用于本表。
func collectFirstAcceptTimes(ctx context.Context, mokaClient *mokabackend.Client, appIDs, stageIDs []int64) map[string]int64 {
	if len(appIDs) == 0 {
		return nil
	}
	firstAccept := make(map[string]int64)
	for start := 0; start < len(appIDs); start += handleResultBatchSize {
		end := min(start+handleResultBatchSize, len(appIDs))
		results, err := mokaClient.GetHandleResult(ctx, appIDs[start:end], stageIDs)
		if err != nil {
			logger.Warningf(ctx, "report-sync: GetHandleResult 失败, 本轮跳过通过日期: %v", err)
			return nil
		}
		for _, r := range results {
			if r.HandleResult != mokabackend.HandleResultAccept {
				continue
			}
			ms, ok := parseHandleTimeMillis(r.HandleTime.String())
			if !ok {
				logger.Warningf(ctx, "report-sync: applicationId=%d 的 handleTime=%q 无法解析, 跳过该条", r.ApplicationID, r.HandleTime.String())
				continue
			}
			key := strconv.FormatInt(r.ApplicationID, 10)
			if cur, ok := firstAccept[key]; !ok || ms < cur {
				firstAccept[key] = ms
			}
		}
	}
	return firstAccept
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

// applyPassDates 把通过日期毫秒写入期望行，语义为只补空、不覆盖：命中现有行且该列已有值时
// 不写入该列（等价于从期望值中移除，不参与比对）；现有行为空或新建行时写入毫秒字符串，
// 由 typeFields 按列类型转 int64。
func applyPassDates(rows []desiredRow, firstAccept map[string]int64, existingRows map[string]existingRow, passCol string) {
	if passCol == "" || len(firstAccept) == 0 {
		return
	}
	for _, row := range rows {
		ms, ok := firstAccept[row.key]
		if !ok {
			continue
		}
		if rec, hit := existingRows[row.key]; hit && strings.TrimSpace(rec.fields[passCol]) != "" {
			continue
		}
		row.fields[passCol] = strconv.FormatInt(ms, 10)
	}
}

// mergeReportScores 把评分列并入同一 applicationId 的基础字段期望行。同名列以基础字段为准
// （评分列正常不会与基础列重名；唯一键列两侧同值）。
// 报表命中、但本轮不在接口名单里的 applicationId（scores 中未出现在 rows 的键）追加为「仅评分列」
// 的期望行：它们只可能命中人才台账报表已有记录，因此只会产生更新，不会新建，也不会刷新基础字段。
// 追加顺序按键排序，保证输出稳定。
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

// mapReportColumns 按 report_field_mapping 将报表 headers 映射为回写用的列索引。
// 唯一键列按固定 Moka 标题「申请」匹配取得其 dataIndex；值列按各自的 Moka 报表列标题（源）
// 匹配报表 headers 的 title 取得 dataIndex，映射到飞书目标列名（value）。返回值：
//   - appDataIndex：「申请」列在报表 rows 中的 dataIndex（读 applicationId 值用）
//   - colIndex：飞书目标列名 → 报表 dataIndex（回写值列用）
//
// 「申请」列缺失时返回 error。值列按**飞书目标列分组**判断缺失：同一飞书目标列可由多个 Moka
// 源列供给（如匹配度等级-初/中/高 → 匹配度等级），任一源列在报表中命中即视为该目标列成功；
// 只有当该目标列的**全部**候选源列都缺失时，才记录一条 warn 并跳过该列，不阻断整轮同步。
// 这样每个报表只含三选一的匹配度源列时，不会因另两个源列缺失而重复告警。
func mapReportColumns(ctx context.Context, headers []mokabackend.ReportHeader, cols reportColumns) (string, map[string]string, error) {
	byTitle := make(map[string]string, len(headers))
	for _, h := range headers {
		byTitle[h.Title] = h.DataIndex
	}

	appDataIndex, ok := byTitle[config.ReportSourceApplicationTitle]
	if !ok {
		return "", nil, gerror.Newf("report-sync: 报表 headers 中缺少「申请」列 %q", config.ReportSourceApplicationTitle)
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
	return appDataIndex, colIndex, nil
}

// buildReportDesired 将报表行转换为评分期望行：每行含唯一键列 applicationId 与命中的评分列
// （值均为字符串，typeFields 尚未执行）。applicationId 为空的行跳过（debug 日志）。
// 报表无人员列，故期望行不含 persons 旁路。
func buildReportDesired(ctx context.Context, rows []map[string]any, colIndex map[string]string, appDataIndex, appCol string) []desiredRow {
	var desired []desiredRow
	for _, rowData := range rows {
		appVal := ""
		if v, ok := rowData[appDataIndex]; ok {
			appVal = normalizeID(fmt.Sprintf("%v", v))
		}
		if appVal == "" {
			logger.Debugf(ctx, "report-sync: 报表行缺少 applicationId, 跳过")
			continue
		}

		row := make(lark.WriteRow, len(colIndex)+1)
		for larkCol, dataIndex := range colIndex {
			if v, ok := rowData[dataIndex]; ok {
				row[larkCol] = fmt.Sprintf("%v", v)
			}
		}
		row[appCol] = appVal
		desired = append(desired, desiredRow{key: appVal, fields: row})
	}
	return desired
}

// collectReportScores 遍历 cfg.RecruitReportIDs 逐表拉取报表评分，按 applicationId 归并为评分列：
// 同一 applicationId 在多个报表命中时，同列后出现的报表覆盖先出现的值（按配置顺序）。
// 采纳范围是「接口名单 listed」∪「人才台账报表已有记录 existing」：前者用于新建与更新，后者只更新评分列。
// 两者都没有的 applicationId 按报表聚合记一条 warning（含报表 ID 与最多 reportOnlySampleSize 个样例），
// 不新建。recruit_report_ids 为空、单个报表拉取失败、无行数据、缺少「申请」列或无待同步评分列时
// 记录日志并跳过该部分，不阻断基础字段回写。
func collectReportScores(ctx context.Context, cfg *config.Config, mokaClient *mokabackend.Client, cols reportColumns, listed, existing map[string]struct{}) (map[string]lark.WriteRow, reportScoreStats) {
	if len(cfg.RecruitReportIDs) == 0 {
		logger.Warningf(ctx, "report-sync: recruit_report_ids 未配置, 跳过评分列, 基础字段照常回写")
		return nil, reportScoreStats{}
	}

	var (
		scores    = make(map[string]lark.WriteRow)
		dropped   = make(map[string]struct{})
		droppedID []string
	)
	// 名单样例按字典序固定，便于跨轮次比对同一批 applicationId。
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

		appDataIndex, colIndex, err := mapReportColumns(ctx, report.Headers, cols)
		if err != nil {
			logger.Warningf(ctx, "report-sync: reportId=%d 列解析失败, 跳过该表: %v", reportID, err)
			continue
		}
		if len(colIndex) == 0 {
			logger.Warningf(ctx, "report-sync: reportId=%d 无待同步的评分列", reportID)
			continue
		}

		var (
			reportDropped []string
			matchedRows   int
			reportSample  []string
		)
		for _, d := range buildReportDesired(ctx, report.Rows, colIndex, appDataIndex, cols.appLarkCol) {
			if len(reportSample) < reportSampleSize {
				reportSample = append(reportSample, d.key)
			}
			if _, ok := listed[d.key]; !ok {
				if _, ok := existing[d.key]; !ok {
					reportDropped = append(reportDropped, d.key)
					if _, dup := dropped[d.key]; !dup {
						dropped[d.key] = struct{}{}
						droppedID = append(droppedID, d.key)
					}
					continue
				}
			}
			matchedRows++
			if scores[d.key] == nil {
				scores[d.key] = make(lark.WriteRow, len(d.fields))
			}
			maps.Copy(scores[d.key], d.fields)
		}
		if len(reportDropped) > 0 {
			logger.Warningf(ctx, "report-sync: reportId=%d 有 %d 个 applicationId 既不在接口名单、也不在人才台账报表中, 不新建; 样例(最多 %d 个)=%v",
				reportID, len(reportDropped), reportOnlySampleSize, head(reportDropped, reportOnlySampleSize))
		}
		// 整张报表都与名单和表内记录无交集时，单看一侧的样例无法判断是「取值不同」还是「ID 形态不同」，
		// 故把报表样例与名单样例并排打出来，供人工直接比对。
		if matchedRows == 0 && len(reportSample) > 0 {
			logger.Warningf(ctx, "report-sync: reportId=%d 与本轮名单及表内记录均无交集; 报表 applicationId 样例=%v, 名单 applicationId 样例=%v",
				reportID, reportSample, head(listedSample, reportSampleSize))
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
