// Package job 实现 linapro-recruit-pipeline 插件的面试状态同步定时任务。
// 需求2 从「面试」阶段分两条路径拉取候选人，权威数据源为 EhrApplications 返回体内的
// interviewInfo（逐面试轮次）：
//   - 路径一（未归档 archived=false）：逐条面试提取面试轮次/方式/时间/视频链接/是否应约，
//     并按 basicInfo.owner 写招聘HR；已应约且视频面试时调 GetInterviewInformation 补视频链接；
//     按 applicationId+groupInterviewId upsert；工作室/项目组/具体部门取自人才台账报表中面试前最近一次推荐
//     （见 interview_org.go，FB-9）。
//   - 路径二（已归档 archived=true + 昨日0点至今）：仅更新是否应约一列，不新建行。
//
// 是否应约按面试 status 判定：「已取消」同时涵盖未应约与应约后未到场，均写未应约。
// 「未应约原因」列不再写入（表内存量值保持原样），归档原因分列方案见
// docs/design/linapro-recruit-interview-archive-reasons.md（已搁置）。
//
// 飞书行以 applicationId 字段 + groupInterviewId 字段组合作为唯一标识。groupInterviewId 在
// Moka 内全局唯一；同一申请同一轮次可能有多条面试（多名面试官各面一场），轮次名不能作键。
package job

import (
	"context"
	"lina-core/pkg/logger"
	"strconv"
	"strings"
	"time"

	"lina-plugin-linapro-recruit-pipeline/backend/config"
	lark "linapro-lark-sdk/larkbitable"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-plugin-linapro-employee-core/backend/cap/empcap"
	mokabackend "linapro-moka-recruit/moka"
)

// interviewInfoBatchSize 是 interview-information 接口每批查询的 applicationId 上限。
const interviewInfoBatchSize = 50

const (
	// attendResultYes / attendResultNo 是写入「是否应约」列的可读标签。
	attendResultYes = "已应约"
	attendResultNo  = "未应约"
	// compositeKeySep 用于拼接 applicationId+groupInterviewId 组合键，取不可见字符避免与业务值冲突。
	compositeKeySep = "\x00"
)

// interviewColumns 保存从 field_mapping 解析出的面试状态表列名。
type interviewColumns struct {
	applicationID    string // applicationId 字段列，组合键成分之一
	groupInterviewID string // groupInterviewId 字段列，组合键成分之一
	interviewRound   string // 面试轮次列（roundName），普通业务列
	candidateName    string // 候选人姓名列（basicInfo.name）
	interviewType    string // 面试方式列
	interviewTime    string // 面试时间列
	interviewer      string // 面试官人员列（interviewInfo[].interviewerFeedbacks[].interviewer.employeeId 工号→open_id）
	recruitHR        string // 招聘HR 人员列（basicInfo.owner.employeeId 工号→open_id）
	videoURL         string // 视频面试链接列
	attendResult     string // 是否应约列
	studio           string // 工作室列（取自人才台账报表同名列，FB-9）
	projectGroup     string // 项目组列（取自人才台账报表同名列，FB-9）
	department       string // 具体部门列（取自人才台账报表同名列，FB-9）
}

// RunInterviewSync 执行需求2 面试状态同步：从面试阶段分未归档/已归档两条路径拉取候选人，
// 按 applicationId+groupInterviewId 匹配面试状态表现有行，未归档路径 upsert 面试轮次/方式/时间/
// 视频链接/是否应约/面试官/招聘HR/工作室/项目组/具体部门（后三列每轮只读一次人才台账报表，读取失败时本轮跳过），
// 已归档路径仅更新是否应约。回写目标为面试状态表（未配置时回退候选人决策表）。
func RunInterviewSync(ctx context.Context, cfg *config.Config, mokaClient *mokabackend.Client) error {
	cols := resolveInterviewColumns(cfg.FieldMapping)
	if cols.applicationID == "" || cols.groupInterviewID == "" {
		return gerror.New("interview-sync: field_mapping 缺少 applicationId 或 group_interview_id 列，无法按组合键匹配")
	}

	logger.Infof(ctx, "interview-sync: 开始同步, 面试阶段 stageId=%d", cfg.InterviewStageID)

	// 面试官、招聘HR 两个人员列的 open_id 在插件边界解析，经 CreateOp/UpdateOp.Persons 旁路交给共享库
	// 序列化（共享库不做身份解析）。解析器在周期开始时向 employee-core 按写表格的 lark_app_id
	// 作用域批量拉取一次「工号 → 全部 open_id」映射（后续按行走内存查找，避免逐人查库 N+1）。
	// 面试官工号取自 interviewInfo 条目 interviewerFeedbacks[].interviewer.employeeId，一轮可能
	// 多名面试官，故先按逗号拼接（纯输入格式归一），交 empcap 复数版合并去重为 open_id 集合。
	// open_id 按应用作用域签发，故必须传入 cfg.LarkAppID 过滤；own+assoc、双租户同人多个 open_id
	// 全返回全写入；Bitable 请求随之以 user_id_type=open_id 识别人员字段。招聘HR 工号取
	// basicInfo.owner，与面试官共用同一解析器。employee-core 未绑定或查询失败时 resolver 为 nil
	// —— 两个人员列都会被跳过，不阻断本轮同步。
	var resolveOpenIDs func(employeeNos []string) []string
	resolver, err := empcap.LarkOpenIDResolverByEmployeeNos(ctx, cfg.LarkAppID)
	if err != nil {
		logger.Warningf(ctx, "interview-sync: 加载工号→open_id 映射失败，面试官/招聘HR 列本轮跳过: %v", err)
	} else if resolver != nil {
		resolveOpenIDs = resolver
	} else {
		logger.Debugf(ctx, "interview-sync: employee-core 服务未绑定，面试官/招聘HR 列本轮跳过")
	}

	// 客户端只负责序列化：人员列的 user_id_type 声明为 open_id（与旁路传入的 id 语义一致）。
	lc := lark.NewClient(cfg.LarkAppID, cfg.LarkAppSecret).
		WithEncoder(lark.Encoder{UserIDType: lark.UserIDTypeOpenID})
	table := lark.Table{AppToken: cfg.BitableAppToken, TableID: cfg.InterviewBitableTableID}

	// 先取字段类型再读记录：cellToString 按列类型解码（人员列回读姓名、富文本列拼接），
	// 必须把 ListFields 的结果传给读取函数，否则人员单元格会被按键名嗅探误判。
	fieldTypes, err := lc.ListFields(ctx, table)
	if err != nil {
		return gerror.Wrap(err, "interview-sync: 读取字段类型失败")
	}
	existing, err := lc.ListRecordsByID(ctx, table, fieldTypes)
	if err != nil {
		return gerror.Wrap(err, "interview-sync: 读取 Bitable 记录失败")
	}
	// 按 applicationId+groupInterviewId 组合键投影为规划器输入；人员列（面试官/招聘HR）open_id
	// 集合旁路随之携带。任一键列为空的行（如手工录入行）不进索引。
	existingRows := buildExistingRows(existing, func(f lark.Row) string {
		return compositeKey(f[cols.applicationID], f[cols.groupInterviewID])
	})
	logger.Infof(ctx, "interview-sync: 面试状态表已有 %d 条记录, 组合键索引 %d 项", len(existing), len(existingRows))

	keyCols := []string{cols.applicationID, cols.groupInterviewID}

	// 组织归属（工作室/项目组/具体部门）取自人才台账报表：每轮只读一次、建内存索引，逐条面试只查内存。
	// 报表未配置或读取失败时索引为 nil，三列本轮跳过，不阻断面试同步（见 design D12）。
	orgIdx := loadOrgIndex(ctx, cfg, lc, cols.orgColumns())

	// 路径一：未归档候选人，全量 upsert（经规划器做字段级差异比对）。
	creates, updates, frozenUnarchived, err := syncUnarchived(ctx, cfg, mokaClient, existingRows, cols, keyCols, fieldTypes, resolveOpenIDs, orgIdx)
	if err != nil {
		return err
	}

	// 路径二：已归档（昨日0点至今）候选人，仅更新是否应约（经规划器做差异比对，不新建）。
	archivedUpdates, frozenArchived, err := syncArchived(ctx, cfg, mokaClient, existingRows, cols, keyCols, fieldTypes)
	if err != nil {
		return err
	}
	updates = append(updates, archivedUpdates...)
	frozen := frozenUnarchived + frozenArchived

	// 统一落库：先建后更。写入前把各行 Fields 按飞书列类型转成强类型（面试时间日期列 →
	// int64 毫秒，其余保持文本），共享库只序列化、不再解析。
	typeCreateFields(creates, fieldTypes)
	typeUpdateFields(updates, fieldTypes)
	if len(creates) > 0 {
		if _, err := lc.BatchCreate(ctx, table, creates, fieldTypes); err != nil {
			return gerror.Wrap(err, "interview-sync: 批量新建失败")
		}
	}
	if len(updates) > 0 {
		if err := lc.BatchUpdate(ctx, table, updates, fieldTypes); err != nil {
			return gerror.Wrap(err, "interview-sync: 批量更新失败")
		}
	}
	logger.Infof(ctx, "interview-sync: 完成, 新建 %d 行, 更新 %d 行, 冻结 %d 行", len(creates), len(updates), frozen)
	return nil
}

// resolveInterviewColumns 从 field_mapping 解析面试状态表各列名。
// 逻辑字段键复用 config 包的常量，避免与 defaultFieldMapping 各处硬编码同一字符串。
func resolveInterviewColumns(m map[string]string) interviewColumns {
	return interviewColumns{
		applicationID:    m[config.FieldKeyApplicationID],
		groupInterviewID: m[config.FieldKeyGroupInterviewID],
		interviewRound:   m[config.FieldKeyInterviewRound],
		candidateName:    m[config.FieldKeyCandidateName],
		interviewType:    m[config.FieldKeyInterviewType],
		interviewTime:    m[config.FieldKeyInterviewTime],
		interviewer:      m[config.FieldKeyInterviewer],
		recruitHR:        m[config.FieldKeyRecruitHR],
		videoURL:         m[config.FieldKeyVideoURL],
		attendResult:     m[config.FieldKeyAttendResult],
		studio:           m[config.FieldKeyStudio],
		projectGroup:     m[config.FieldKeyProjectGroup],
		department:       m[config.FieldKeyDepartment],
	}
}

// compositeKey 生成 applicationId+groupInterviewId 组合键。两段都做数值归一化（兼容飞书数字列
// 回读的科学计数法）；任一段为空时返回空串，表示该行无法定位。
func compositeKey(appVal, groupInterviewVal string) string {
	appID, groupID := normalizeID(appVal), normalizeID(groupInterviewVal)
	if appID == "" || groupID == "" {
		return ""
	}
	return appID + compositeKeySep + groupID
}

// roundKey 生成某条面试的组合键；groupInterviewId 缺失（非正）时返回空串，调用方应跳过该条。
func roundKey(appID int64, round mokabackend.InterviewRound) string {
	if round.GroupInterviewID <= 0 {
		return ""
	}
	return compositeKey(strconv.FormatInt(appID, 10), strconv.FormatInt(round.GroupInterviewID, 10))
}

// syncUnarchived 处理路径一：拉取未归档面试阶段候选人，逐条面试构建 desired 行，经差异
// 规划器与现有行做字段级比对：命中仅更新变更列、无变更冻结、未命中新建。
// groupInterviewId 缺失的面试条目无法定位，记 warning 后跳过。
// 已应约的视频面试轮次若 interviewInfo 内视频链接为空，批量调 GetInterviewInformation 补齐。
// resolveOpenIDs 把工号解析为 open_id 集合：面试官按每条面试解析，招聘HR 按申请解析一次后
// 复用到该申请的全部面试行；两者经 desiredRow.persons 旁路交规划器按集合比差、经 op.Persons 写入。
// orgIdx 为人才台账报表组织归属索引：每条面试取面试前最近一次推荐的工作室/项目组/具体部门，
// 匹配不到、面试时间无法解析或 orgIdx 为 nil 时三列不写（不清空表内已有值）。
func syncUnarchived(ctx context.Context, cfg *config.Config, mokaClient *mokabackend.Client, existingRows map[string]existingRow, cols interviewColumns, keyCols []string, fieldTypes map[string]int, resolveOpenIDs func(employeeNos []string) []string, orgIdx orgIndex) (creates []lark.CreateOp, updates []lark.UpdateOp, frozen int, err error) {
	archived := false
	apps, err := mokaClient.EhrApplications(ctx, mokabackend.EhrApplicationsQuery{
		StageIDs: []int64{cfg.InterviewStageID},
		Archived: &archived,
	})
	if err != nil {
		return nil, nil, 0, gerror.Wrap(err, "interview-sync: 调用未归档 EhrApplications 失败")
	}
	logger.Infof(ctx, "interview-sync: 路径一(未归档) 拉取 %d 名候选人", len(apps))
	if len(apps) == 0 {
		return nil, nil, 0, nil
	}

	// 批量解析视频面试链接，避免逐轮调用产生 N+1。
	videoLookup, err := resolveVideoURLs(ctx, cfg, mokaClient, apps)
	if err != nil {
		return nil, nil, 0, err
	}

	var (
		desired          []desiredRow
		hrOwners, hrHits int // 有归属人工号的申请数 / 解析到 open_id 的申请数，供招聘HR 降级排障
		orgHits          int // 匹配到人才台账报表通过记录的面试数，供组织归属排障
	)
	for _, app := range apps {
		appID := app.BasicInfo.ApplicationID
		candidateName := app.BasicInfo.Name
		// 招聘HR 按申请解析一次，复用到该申请的全部面试行。
		var hrIDs []string
		if hrNo := applicationOwnerEmployeeNo(app); hrNo != "" && cols.recruitHR != "" {
			hrOwners++
			if hrIDs = resolveEmployeeNos([]string{hrNo}, resolveOpenIDs); len(hrIDs) > 0 {
				hrHits++
			}
		}
		for _, round := range app.Rounds() {
			key := roundKey(appID, round)
			if key == "" {
				logger.Warningf(ctx, "interview-sync: applicationId=%d 轮次=%q 缺少 groupInterviewId, 跳过", appID, round.RoundName)
				continue
			}
			attended := round.Status != mokabackend.InterviewStatusCancelled

			// 组装该面试轮次的完整业务列。
			row := lark.WriteRow{
				cols.interviewType: string(round.InterviewType),
				cols.interviewTime: round.StartTime.String(),
				cols.attendResult:  attendLabel(attended),
			}
			// 候选人姓名、面试轮次：列未配置时由 setCol 跳过。面试官与招聘HR 是人员列，不进 Row
			// —— 解析为去重 open_id 集合后经 persons 旁路交规划器（按集合比差、写入多人字段）。
			setCol(row, cols.candidateName, candidateName)
			setCol(row, cols.interviewRound, strings.TrimSpace(round.RoundName))
			interviewerIDs := resolveEmployeeNos(round.InterviewerEmployeeNos(), resolveOpenIDs)
			persons := buildRowPersons(cols, interviewerIDs, hrIDs)
			// 视频链接：优先 interviewInfo 原值，为空且已应约视频面试时取批量查询结果
			// （先按面试ID 对应 groupInterviewId，对应不上再按 applicationId+轮次名）。
			videoURL := round.IntervieweeVideoURL
			if videoURL == "" && attended && round.InterviewType == mokabackend.InterviewTypeVideo {
				videoURL = videoLookup.find(appID, round)
			}
			setCol(row, cols.videoURL, videoURL)
			// 组织归属：取推荐时间严格早于面试时间的最近一次推荐；匹配不到或面试时间无法解析时不写（不清空）。
			// 只补空：命中行该列已有值（含人工维护）时不覆盖（FB-10）。
			if interviewMs, ok := parseDateMillis(round.StartTime.String()); ok {
				if org := orgIdx.find(appID, interviewMs); org != nil {
					orgHits++
					fillOrgBlanks(row, org, existingRows[key])
				}
			}
			// 唯一键列恒定出现：更新时被 keyCols 跳过、新建时作为键列写入。
			row[cols.applicationID] = strconv.FormatInt(appID, 10)
			row[cols.groupInterviewID] = strconv.FormatInt(round.GroupInterviewID, 10)

			desired = append(desired, desiredRow{key: key, fields: row, persons: persons})
		}
	}
	if cols.recruitHR != "" {
		logger.Infof(ctx, "interview-sync: 招聘HR 列 有归属人工号的申请 %d 个, 解析到 open_id %d 个", hrOwners, hrHits)
	}
	if orgIdx != nil {
		logger.Infof(ctx, "interview-sync: 组织归属 面试 %d 场匹配到人才台账报表通过记录, 其余本轮不写", orgHits)
	}

	res := planDiff(desired, existingRows, keyCols, fieldTypes)
	return res.creates, res.updates, res.frozen, nil
}

// syncArchived 处理路径二：拉取已归档（昨日0点至今，北京时间）面试阶段候选人，
// 按 applicationId+groupInterviewId 匹配现有行，仅在是否应约列存在变更时更新，
// 不新建行。无匹配行或缺 groupInterviewId 的面试直接跳过（不进入规划器，故绝不产出新建）。
func syncArchived(ctx context.Context, cfg *config.Config, mokaClient *mokabackend.Client, existingRows map[string]existingRow, cols interviewColumns, keyCols []string, fieldTypes map[string]int) ([]lark.UpdateOp, int, error) {
	archived := true
	now := time.Now()
	startTime := yesterdayStartInBeijing(now)
	start, end := formatMokaTimeRange(startTime, now)
	apps, err := mokaClient.EhrApplications(ctx, mokabackend.EhrApplicationsQuery{
		StageIDs:          []int64{cfg.InterviewStageID},
		Archived:          &archived,
		UpdateAtStartTime: start,
		UpdateAtEndTime:   end,
	})
	if err != nil {
		return nil, 0, gerror.Wrap(err, "interview-sync: 调用已归档 EhrApplications 失败")
	}
	logger.Infof(ctx, "interview-sync: 路径二(已归档 %s~%s) 拉取 %d 名候选人", start, end, len(apps))

	var desired []desiredRow
	for _, app := range apps {
		appID := app.BasicInfo.ApplicationID
		for _, round := range app.Rounds() {
			key := roundKey(appID, round)
			// 路径二不新建：无匹配行的面试跳过，不进入规划器。
			if _, ok := existingRows[key]; key == "" || !ok {
				logger.Debugf(ctx, "interview-sync: 已归档 applicationId=%d groupInterviewId=%d 轮次=%q 无匹配行, 跳过", appID, round.GroupInterviewID, round.RoundName)
				continue
			}
			attended := round.Status != mokabackend.InterviewStatusCancelled
			// 仅是否应约一列参与差异比对；已取消（含应约后未到场）即未应约。
			row := lark.WriteRow{cols.attendResult: attendLabel(attended)}
			desired = append(desired, desiredRow{key: key, fields: row})
		}
	}

	res := planDiff(desired, existingRows, keyCols, fieldTypes)
	return res.updates, res.frozen, nil
}

// videoURLLookup 是 interview-information 视频链接查找表。byID 以 entities[].id（面试ID）为键，
// 优先与 interviewInfo 的 groupInterviewId 对应，可区分同轮次的多场面试；byRound 以
// applicationId+轮次名 为键，仅在面试ID 对应不上时兜底（同轮次多场面试会取到同一链接）。
type videoURLLookup struct {
	byID    map[int64]string
	byRound map[int64]map[string]string
}

// find 返回某条面试的视频链接：先按 groupInterviewId 匹配面试ID，未命中再按 applicationId+轮次名。
func (l videoURLLookup) find(appID int64, round mokabackend.InterviewRound) string {
	if u := l.byID[round.GroupInterviewID]; u != "" {
		return u
	}
	return l.byRound[appID][strings.TrimSpace(round.RoundName)]
}

// resolveVideoURLs 批量查询已应约视频面试轮次的视频链接。
// 收集所有「已应约 + 视频面试 + interviewInfo 内链接为空」的 applicationId，分批调
// GetInterviewInformation，按面试ID 与 applicationId+轮次名 两种口径建查找表。
func resolveVideoURLs(ctx context.Context, cfg *config.Config, mokaClient *mokabackend.Client, apps []mokabackend.EhrApplication) (videoURLLookup, error) {
	lookup := videoURLLookup{byID: map[int64]string{}, byRound: map[int64]map[string]string{}}
	// 收集待查询的 applicationId（去重）。
	needSet := make(map[int64]struct{})
	for _, app := range apps {
		for _, round := range app.Rounds() {
			attended := round.Status != mokabackend.InterviewStatusCancelled
			if attended && round.InterviewType == mokabackend.InterviewTypeVideo && round.IntervieweeVideoURL == "" {
				needSet[app.BasicInfo.ApplicationID] = struct{}{}
			}
		}
	}
	if len(needSet) == 0 {
		return lookup, nil
	}
	ids := make([]int64, 0, len(needSet))
	for id := range needSet {
		ids = append(ids, id)
	}

	for start := 0; start < len(ids); start += interviewInfoBatchSize {
		end := min(start+interviewInfoBatchSize, len(ids))
		batch := ids[start:end]
		infos, err := mokaClient.GetInterviewInformation(ctx, batch, cfg.MokaOperatorEmail)
		if err != nil {
			return videoURLLookup{}, gerror.Wrapf(err, "interview-sync: GetInterviewInformation 批次[%d:%d] 失败", start, end)
		}
		for _, info := range infos {
			for _, entity := range info.Entities {
				if entity.IntervieweeVideoURL == "" {
					continue
				}
				if entity.ID > 0 {
					lookup.byID[entity.ID] = entity.IntervieweeVideoURL
				}
				if lookup.byRound[info.ApplicationID] == nil {
					lookup.byRound[info.ApplicationID] = make(map[string]string)
				}
				lookup.byRound[info.ApplicationID][strings.TrimSpace(entity.RoundName)] = entity.IntervieweeVideoURL
			}
		}
	}
	return lookup, nil
}

// attendLabel 按是否应约返回可读标签。
func attendLabel(attended bool) string {
	if attended {
		return attendResultYes
	}
	return attendResultNo
}

// setCol 仅在列名非空时写入，跳过未配置的列，避免写入空列名。
func setCol(row lark.WriteRow, col, val string) {
	if col == "" {
		return
	}
	row[col] = val
}

// resolveEmployeeNos 经 empcap 复数版把工号解析为去重 open_id 集合 —— 合并与去重（同一人命中
// 多个 open_id、重复工号）由数据 owner 侧完成。无工号或解析器缺失时返回 nil。
func resolveEmployeeNos(employeeNos []string, resolveOpenIDs func(employeeNos []string) []string) []string {
	if len(employeeNos) == 0 || resolveOpenIDs == nil {
		return nil
	}
	return resolveOpenIDs(employeeNos)
}

// buildRowPersons 组装一行的人员列旁路：面试官、招聘HR 各写入已解析的 open_id 集合。
// 列未配置或 open_id 为空的列不写入（该列本轮跳过，不阻断其余列）；全部跳过时返回 nil。
func buildRowPersons(cols interviewColumns, interviewerIDs, hrIDs []string) map[string][]string {
	persons := make(map[string][]string, 2)
	if cols.interviewer != "" && len(interviewerIDs) > 0 {
		persons[cols.interviewer] = interviewerIDs
	}
	if cols.recruitHR != "" && len(hrIDs) > 0 {
		persons[cols.recruitHR] = hrIDs
	}
	if len(persons) == 0 {
		return nil
	}
	return persons
}
