// 本文件实现「刷新归属」（design D22 四个共用函数 ③，任务 8.4f）：把飞书 user_tasks 给出的
// 上下班卡写进**已有**的每日记录，并重算判定。
//
// 它与预建的分工是这次拆分的核心：
//   - 只写归属列（上下班卡 id、打卡时间、外勤标记、备注、判定结果），班次快照、班次 id、
//     应上下班时间一律不写——写入层的列清单（dailyAttributionSet）保证这一点；
//   - 考勤日当天没有记录时不自己建，改为调用「按人预建」补建，再让标记推迟到下一轮；
//     预建判定这个人当天不应建记录（不在考勤组、排到默认班次 "9"、班次补不到）时，
//     返回 attribution.ErrSubjectDropped，由 worker 把标记移出队列。
//
// 补流水（2026-11-26 用户批准）：user_tasks 随打卡结果一起给出 check_in_record / check_out_record
// 的完整流水对象。本地流水表缺这个 record_id 时按它补一条（ON CONFLICT DO NOTHING），登记的
// employee_no / risk_result / event_id 留空——卡早就打过了，补一条只为让归属与判定有依据，
// 因此不走接入服务、不发打卡提醒。
//
// 固定开销：已有每日记录 1 次、流水 1 次、单据 1 次查询，缺流水时 1 次补写；事务内 1 次加锁读取 +
// 1 次批量写入。次数与批内人数无关，缺行的考勤日另走一次预建。判定一律基于加锁后读到的最新行重算
// （design D22「行锁」）。
package daily

import (
	"context"
	"strconv"
	"strings"
	"time"

	"lina-core/pkg/logger"
	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/pendingq"
	"lina-plugin-linapro-attend/backend/internal/service/attribution"
)

// taskDayLayout 是 user_tasks 里 day 字段的整数格式 yyyyMMdd。
const taskDayLayout = "20060102"

// dayInput 是一名员工某个考勤日的归属输入。
type dayInput struct {
	// tenantID 是员工所属租户，取自标记（落库时流水行上的值）。
	tenantID int
	// appID 是推送流水的飞书应用 app_id。
	appID string
	// empID 是员工内部 EmpID。
	empID int64
	// larkUserID 是飞书 user_id，补写流水时登记。
	larkUserID string
	// workDate 是考勤日（本地时区当天 0 点）。
	workDate time.Time
	// task 是飞书 user_tasks 返回的该考勤日结果；nil 表示飞书没有返回这一天。
	task *larkattend.UserTask
}

// subjectPlan 是一个待归属标记要处理的考勤日集合。
type subjectPlan struct {
	// days 是要处理的考勤日：第一个元素固定是标记的考勤日当天，第二个（可选）是飞书返回的前一天
	// （跨天班的下班卡可能落在前一天）。前一天缺记录时不建，只更新已有记录（任务 5.2）。
	days []dayInput
}

// RefreshAttribution 把一批员工在 user_tasks 里的归属写进已有每日记录，是归属 worker 的写入契约实现。
//
// 飞书调用（user_tasks 已由 worker 在调用前完成）与按 record_id 幂等的流水补写都在事务外先做完；
// 事务内按 id 升序锁住本批的考勤日、读回最新行，判定一律基于加锁后的最新行重算（design D22「行锁」）。
func (s *serviceImpl) RefreshAttribution(ctx context.Context, subjects []attribution.Subject) []error {
	if len(subjects) == 0 {
		return []error{}
	}
	var (
		now   = s.now()
		plans = planSubjects(subjects)
		errs  = make([]error, len(subjects))
	)
	data, err := s.loadAttributionData(ctx, plans)
	if err != nil {
		return failAll(errs, err)
	}
	if err = s.backfillFlows(ctx, plans, data.flows); err != nil {
		return failAll(errs, err)
	}

	var (
		rows    []*do.Daily
		missing []missingPrebuild
	)
	// 锁内把加锁读到的最新行并进预读结果：预读之后、加锁之前对方刚提交的快照与判定，
	// 必须参与本次判定，否则会写出「快照是新的、判定是按旧班次算的」的行。
	if err = s.mutateDailyRows(ctx, attributionKeys(plans), func(txCtx context.Context, latest map[dailyKey]*entity.Daily) error {
		for key, row := range latest {
			data.dailies[key] = row
		}
		rows, missing = s.buildAttributionRows(txCtx, plans, data, now)
		if len(rows) == 0 {
			return nil
		}
		return s.store.UpsertAttribution(txCtx, rows)
	}); err != nil {
		return failAll(errs, err)
	}

	// 考勤日当天缺行：补建后把标记推迟到下一轮，或按预建的结论丢掉标记。
	if len(missing) > 0 {
		var (
			inputs   = make([]PrebuildInput, 0, len(missing))
			outcomes []PrebuildOutcome
		)
		for _, one := range missing {
			inputs = append(inputs, one.input)
		}
		if outcomes, err = s.Prebuild(ctx, inputs); err != nil {
			return failAll(errs, err)
		}
		for i, one := range missing {
			if outcomes[i] == PrebuildSkipped {
				errs[one.subject] = attribution.ErrSubjectDropped
				continue
			}
			errs[one.subject] = attribution.ErrSubjectPostponed
		}
	}
	logger.Debugf(ctx, "linapro-attend：刷新归属完成 标记数=%d 写入=%d 缺行=%d",
		len(subjects), len(rows), len(missing))
	return errs
}

// planSubjects 把一批标记规划成要处理的考勤日集合。
//
// 标记里的考勤日由接入层按打卡时间算好并写进 member，这里只解析；格式非法在 ParseMarker 阶段
// 已经被挡掉，因此不做二次校验。
func planSubjects(subjects []attribution.Subject) []subjectPlan {
	plans := make([]subjectPlan, 0, len(subjects))
	for _, subject := range subjects {
		workDate, err := time.ParseInLocation(pendingq.WorkDateLayout, subject.Marker.WorkDate, time.Local)
		if err != nil {
			// 理论上不可达：ParseMarker 已校验格式。真出现时按「没有可处理的考勤日」跳过，
			// 返回成功让标记移出，避免无限重试一条无法处理的标记。
			plans = append(plans, subjectPlan{})
			continue
		}
		var (
			tenantID   = subject.Marker.TenantID
			empID      = subject.Marker.EmpID
			appID      = subject.Marker.AppID
			larkUserID = subject.Marker.LarkUserID
			tasks      = tasksByDate(subject.Tasks)
		)
		days := make([]dayInput, 0, 2)
		days = append(days, dayInput{
			tenantID: tenantID, appID: appID, empID: empID, larkUserID: larkUserID,
			workDate: workDate, task: tasks[workDate],
		})
		if previous := workDate.AddDate(0, 0, -1); tasks[previous] != nil {
			days = append(days, dayInput{
				tenantID: tenantID, appID: appID, empID: empID, larkUserID: larkUserID,
				workDate: previous, task: tasks[previous],
			})
		}
		plans = append(plans, subjectPlan{days: days})
	}
	return plans
}

// attributionKeys 收集本批要加锁的每日记录唯一键（考勤日当天与跨天班带来的前一天）。
func attributionKeys(plans []subjectPlan) []dailyKey {
	keys := make([]dailyKey, 0, len(plans)*2)
	for _, plan := range plans {
		for _, day := range plan.days {
			keys = append(keys, dailyKey{
				tenantID: day.tenantID,
				empID:    day.empID,
				workDate: day.workDate.Format(dateLayout),
			})
		}
	}
	return keys
}

// tasksByDate 把 user_tasks 结果按考勤日归组，键是本地时区当天 0 点。
//
// day 是飞书给出的归属日，本地一律按它定位每日记录，不按打卡时间自行切分（design D4）。
// 无法解析的 day 直接忽略：查询区间只覆盖两天，出现其他值说明飞书返回异常。
func tasksByDate(tasks []larkattend.UserTask) map[time.Time]*larkattend.UserTask {
	grouped := make(map[time.Time]*larkattend.UserTask, len(tasks))
	for i := range tasks {
		task := &tasks[i]
		day, err := time.ParseInLocation(taskDayLayout, strconv.Itoa(task.Day), time.Local)
		if err != nil {
			continue
		}
		if _, exists := grouped[day]; exists {
			continue
		}
		grouped[day] = task
	}
	return grouped
}

// attributionData 是一次归属写入读取到的依据。
type attributionData struct {
	// flows 是打卡流水，键为 record_id；本轮从 user_tasks 补写的流水也会并入这里。
	flows map[string]*entity.Flow
	// dailies 是已有每日记录，键为 (tenant_id, emp_id, work_date)，用于定位要写的行与晚走晚到。
	dailies map[dailyKey]*entity.Daily
	// docs 是已通过的请假与弹性调休单据，按 emp_id 归组，按开始时间升序。
	docs map[int64][]*entity.Document
}

// loadAttributionData 一次读完本批判定所需的数据，共 3 次查询。
//
// 不读班次镜像：归属不写快照，判定用记录里已有的快照列（design D22「谁可以改哪些列」）。
func (s *serviceImpl) loadAttributionData(ctx context.Context, plans []subjectPlan) (*attributionData, error) {
	var (
		recordIDs []string
		dailyKeys []dailyKey
		query     documentQuery
		from, to  time.Time
	)
	for _, plan := range plans {
		for _, day := range plan.days {
			query.tenantIDs = append(query.tenantIDs, day.tenantID)
			query.empIDs = append(query.empIDs, day.empID)
			// 前一天记录：既是可能的归属对象，也是晚走晚到要读的输入。
			for offset := 0; offset >= -1; offset-- {
				dailyKeys = append(dailyKeys, dailyKey{
					tenantID: day.tenantID,
					empID:    day.empID,
					workDate: day.workDate.AddDate(0, 0, offset).Format(dateLayout),
				})
			}
			from, to = widenSpan(from, to, day.workDate)
			inID, outID := cardsOf(day.task)
			recordIDs = appendNonEmpty(recordIDs, inID, outID)
		}
	}
	// 单据窗口按本批考勤日铺开：最早考勤日前一天 0 点到最晚考勤日后两天，覆盖跨天班。
	query.from = from.AddDate(0, 0, -1)
	query.to = to.AddDate(0, 0, 2)

	data := &attributionData{}
	var err error
	if data.flows, err = s.store.LoadFlows(ctx, recordIDs); err != nil {
		return nil, err
	}
	if data.dailies, err = s.store.LoadDailies(ctx, dailyKeys); err != nil {
		return nil, err
	}
	docs, err := s.store.LoadDocuments(ctx, query)
	if err != nil {
		return nil, err
	}
	data.docs = groupDocumentsByEmp(docs)
	return data, nil
}

// backfillFlows 用 user_tasks 带出的完整流水对象补本地缺失的流水，并把它们并入本次可用的流水集合。
//
// 只补引用了的卡：user_tasks 没返回详细对象的卡仍算「流水缺失」，由每日对账与手动重拉补。
func (s *serviceImpl) backfillFlows(
	ctx context.Context, plans []subjectPlan, flows map[string]*entity.Flow,
) error {
	var (
		rows []*do.Flow
		seen = make(map[string]struct{})
	)
	for _, plan := range plans {
		for _, day := range plan.days {
			inID, outID := cardsOf(day.task)
			inRecord, outRecord := cardRecordsOf(day.task)
			for _, card := range []struct {
				recordID string
				record   *larkattend.UserFlow
			}{
				{recordID: inID, record: inRecord},
				{recordID: outID, record: outRecord},
			} {
				if card.recordID == "" || card.record == nil {
					continue
				}
				if _, found := flows[card.recordID]; found {
					continue
				}
				if _, dup := seen[card.recordID]; dup {
					continue
				}
				flow, ok := flowFromLarkUserFlow(day, card.record)
				if !ok {
					continue
				}
				seen[card.recordID] = struct{}{}
				flows[card.recordID] = flow
				rows = append(rows, FlowRow(day.appID, day.tenantID, day.empID, day.larkUserID, card.record))
			}
		}
	}
	if len(rows) == 0 {
		return nil
	}
	if err := s.store.InsertFlowsIgnore(ctx, rows); err != nil {
		return err
	}
	logger.Infof(ctx, "linapro-attend：归属发现本地缺 %d 条打卡流水，已按 user_tasks 带出的对象补齐", len(rows))
	return nil
}

// FlowRow 把飞书返回的流水对象（user_tasks 带出的上下班卡、或 user_flows 补拉结果）转成待插入的流水行。
//
// 归属 worker 补流水与管理端手动重拉补拉流水（daytask.Repull）共用这一份字段映射，保证两处写出的行一致。
// employee_no / risk_result / event_id 留空：它们只存在于事件里，补写的流水没有这些信息。
// 打卡时间解析不出来时不写 check_time（保持 NULL），由调用方决定是否跳过。
func FlowRow(appID string, tenantID int, empID int64, larkUserID string, record *larkattend.UserFlow) *do.Flow {
	row := &do.Flow{
		TenantId:   tenantID,
		AppId:      appID,
		RecordId:   record.RecordID,
		EmpId:      empID,
		LarkUserId: larkUserID,
		FlowType:   record.Type,
		IsField:    boolToInt(record.IsField),
		IsWifi:     boolToInt(record.IsWifi),
		Ssid:       record.Ssid,
		Bssid:      record.Bssid,
		PhotoUrls:  joinPhotoUrls(record.PhotoUrls),
	}
	row.LocationName = record.LocationName
	row.Latitude = record.Latitude
	row.Longitude = record.Longitude
	row.Comment = record.Comment
	if checkTime, ok := parseLarkTime(record.CheckTime); ok {
		row.CheckTime = checkTime
	}
	return row
}

// flowFromLarkUserFlow 把补写的流水对象转成本次可直接使用的流水实体。
//
// 只带归属用得到的字段（打卡时间、外勤标记），与从库里读回的实体在归属与判定里表现一致。
// 打卡时间解析不出来时返回 false：宁可继续算「流水缺失」，也不写一条没有时间的流水。
func flowFromLarkUserFlow(day dayInput, record *larkattend.UserFlow) (*entity.Flow, bool) {
	checkTime, ok := parseLarkTime(record.CheckTime)
	if !ok {
		return nil, false
	}
	return &entity.Flow{
		TenantId:   day.tenantID,
		AppId:      day.appID,
		RecordId:   record.RecordID,
		EmpId:      day.empID,
		LarkUserId: day.larkUserID,
		CheckTime:  checkTime,
		FlowType:   record.Type,
		IsField:    boolToInt(record.IsField),
	}, true
}

// parseLarkTime 把飞书给出的秒级时间戳字符串解析为本地时间；空串或格式非法时返回 false。
func parseLarkTime(value string) (*time.Time, bool) {
	if value == "" {
		return nil, false
	}
	seconds, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return nil, false
	}
	parsed := time.Unix(seconds, 0).In(time.Local)
	return &parsed, true
}

// boolToInt 把布尔标记转成表里的 0/1。
func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

// joinPhotoUrls 把打卡照片地址按流水表约定拼成一个字符串（与接入服务一致：逗号分隔）。
func joinPhotoUrls(urls []string) string {
	return strings.Join(urls, ",")
}

// missingPrebuild 是一条「考勤日当天缺记录」的补建请求。
type missingPrebuild struct {
	// subject 是该考勤日在 subjects 里的下标。
	subject int
	// input 是交给「按人预建」的输入。
	input PrebuildInput
}

// buildAttributionRows 生成「只含归属列」的待写行，并返回需要补建记录的考勤日。
//
// 返回的 missing 标明考勤日当天缺行的 subject：补建后这些标记推迟到下一轮；前一天缺行时只跳过
// （查不到历史成员身份，不新建，见 spec「预建与排班刷新」）。
func (s *serviceImpl) buildAttributionRows(
	ctx context.Context, plans []subjectPlan, data *attributionData, now time.Time,
) (rows []*do.Daily, missing []missingPrebuild) {
	seen := make(map[dailyKey]struct{}, len(plans)*2)
	for subjectAt, plan := range plans {
		for dayAt, day := range plan.days {
			key := dailyKey{
				tenantID: day.tenantID,
				empID:    day.empID,
				workDate: day.workDate.Format(dateLayout),
			}
			existing, found := data.dailies[key]
			if !found {
				if dayAt == 0 {
					missing = append(missing, missingPrebuild{subject: subjectAt, input: prebuildInputOf(day)})
				}
				continue
			}
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			// 休息日 / 未排班：创建时已定论，归属不再改动。
			if existing.ScheduleStatus != int(docenum.ScheduleShifted) {
				continue
			}
			// 排到默认班次 "9"：不建、不改，告警请 HR 修改排班（design D22）。
			if status, shiftID := scheduleOfTask(day.task); status == docenum.ScheduleShifted && shiftID == defaultShiftID {
				logger.Warningf(ctx, "linapro-attend：员工 %d 考勤日 %s 的排班是飞书默认班次 %s，归属不写这一行，请 HR 修改排班",
					day.empID, day.workDate.Format(dateLayout), defaultShiftID)
				continue
			}
			rows = append(rows, s.attributionRow(ctx, existing, day, data, now))
		}
	}
	return rows, missing
}

// attributionRow 用已有记录与本次归属结果拼出一条只含归属列的待写行。
//
// 班次快照来自记录本身（rejudgeSnapshot），不从 user_tasks 或镜像重取：排班变了由「刷新排班快照」
// 负责，归属只负责把卡挂对并按现有快照重算。
func (s *serviceImpl) attributionRow(
	ctx context.Context, existing *entity.Daily, day dayInput, data *attributionData, now time.Time,
) *do.Daily {
	row := &do.Daily{
		TenantId:          existing.TenantId,
		EmpId:             existing.EmpId,
		WorkDate:          existing.WorkDate,
		Status:            int(processDone),
		CheckInStatus:     int(statusUndecided),
		CheckOutStatus:    int(statusUndecided),
		LateMinutes:       0,
		EarlyMinutes:      0,
		CheckInLeaveType:  int(coverNone),
		CheckOutLeaveType: int(coverNone),
		RecalculatedAt:    &now,
	}
	if applyAttribution(row, day.task, data.flows) {
		// 流水缺失：不判定，等每日对账或手动重拉补完流水再算（2026-11-23 确认）。
		row.Status = int(processPending)
		return row
	}
	snapshot, ok := rejudgeSnapshot(existing)
	if !ok {
		// 快照不完整的历史行（旧版本写下的「有班次 id、没有快照」）：只写归属，不判定，
		// 保持待处理，等排班刷新或手动重拉强制刷新把快照补上。
		logger.Warningf(ctx, "linapro-attend：员工 %d 考勤日 %s 的记录缺少班次快照，本次只写归属不判定",
			existing.EmpId, existing.WorkDate.Format(dateLayout))
		row.Status = int(processPending)
		return row
	}
	previous := data.dailies[dailyKey{
		tenantID: existing.TenantId,
		empID:    existing.EmpId,
		workDate: existing.WorkDate.AddDate(0, 0, -1).Format(dateLayout),
	}]
	judgeRow(row, snapshot, previous, data.docs[existing.EmpId], existing.EmpId, now)
	return row
}

// prebuildInputOf 把归属输入转成预建输入。
func prebuildInputOf(day dayInput) PrebuildInput {
	input := PrebuildInput{
		AppID:    day.appID,
		TenantID: day.tenantID,
		EmpID:    day.empID,
		WorkDate: day.workDate,
	}
	if day.task != nil {
		input.GroupID = day.task.GroupID
		input.ShiftID = day.task.ShiftID
	}
	return input
}

// widenSpan 把 from / to 扩到覆盖给定考勤日；from 为零值时一并初始化。
func widenSpan(from, to, workDate time.Time) (time.Time, time.Time) {
	day := dayStart(workDate)
	if from.IsZero() || day.Before(from) {
		from = day
	}
	if to.IsZero() || day.After(to) {
		to = day
	}
	return from, to
}

// failAll 把同一个错误填给批内每个 subject，由归属 worker 决定推迟重试。
func failAll(errs []error, err error) []error {
	for i := range errs {
		errs[i] = err
	}
	return errs
}

// appendNonEmpty 只追加非空字符串，避免把空 record_id 带进 IN 条件。
func appendNonEmpty(values []string, items ...string) []string {
	for _, item := range items {
		if item != "" {
			values = append(values, item)
		}
	}
	return values
}

// groupDocumentsByEmp 把单据按员工归组，保持查询给出的开始时间升序。
func groupDocumentsByEmp(docs []*entity.Document) map[int64][]*entity.Document {
	grouped := make(map[int64][]*entity.Document, len(docs))
	for _, doc := range docs {
		grouped[doc.EmpId] = append(grouped[doc.EmpId], doc)
	}
	return grouped
}
