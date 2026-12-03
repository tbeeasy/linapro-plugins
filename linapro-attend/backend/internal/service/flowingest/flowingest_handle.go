// 本文件实现回调处理的编排：验签 → 按事件类型分发；打卡流水走身份解析 → 幂等落库 → 投出待归属标记，
// 员工入职事件交给后台入职处理后立即返回。
//
// 时限（design D3）：整段处理压在 callbackTimeout 内，超时返回失败让飞书重推。
// 超时时已经写入的流水保留，重推会被 record_id 幂等键挡掉，不会产生重复行。
//
// 身份解析分三种结果（design D3「emp_id=0 的补救」）：
//   - 解析到员工：正常落库、入队；
//   - 员工目录可用但查不到此人（新人尚未同步）：仍落库（emp_id=0），再返回失败让飞书重推，
//     员工同步（每小时）后的重推会回填员工并入队；
//   - 员工目录不可用或查询报错：落库（emp_id=0）并返回成功——重推也解析不到，只会白白重推，
//     这类流水由每日对账前的回填补上。
package flowingest

import (
	"context"

	"lina-core/pkg/bizerr"
	"lina-core/pkg/logger"

	"lina-plugin-linapro-attend/backend/internal/larkcfg"
	"lina-plugin-linapro-attend/backend/internal/pendingq"
	"lina-plugin-linapro-attend/backend/internal/service/onboard"
	"lina-plugin-linapro-employee-core/backend/cap/empcap"
)

// resolveState 是一次身份解析的结果分类。
type resolveState int

const (
	// resolveStateResolved 表示解析到员工。
	resolveStateResolved resolveState = iota
	// resolveStateNotFound 表示员工目录可用但查不到此人，重推后可能解析到。
	resolveStateNotFound
	// resolveStateUnavailable 表示无法解析且重推也无济于事（缺 user_id、目录不可用、查询报错）。
	resolveStateUnavailable
)

// Handle 解析并处理一次回调请求体。
func (s *serviceImpl) Handle(ctx context.Context, body []byte) (*Outcome, error) {
	timeoutCtx, cancel := context.WithTimeout(ctx, callbackTimeout)
	defer cancel()

	callback, err := parseCallback(body)
	if err != nil {
		logger.Warningf(ctx, "linapro-attend：飞书事件回调解析失败：%v", err)
		return nil, err
	}
	// URL 校验不写任何数据：飞书控制台保存回调地址时会反复发这种请求。
	if callback.urlVerification {
		logger.Debugf(ctx, "linapro-attend：收到飞书 URL 校验请求，原样回写 challenge")
		return &Outcome{URLVerification: true, Challenge: callback.challenge}, nil
	}

	app, err := callback.verify(s.apps)
	if err != nil {
		logger.Warningf(ctx, "linapro-attend：飞书事件来源校验失败，app_id=%s event_id=%s：%v",
			callback.header.AppID, callback.header.EventID, err)
		return nil, err
	}
	switch callback.header.EventType {
	case eventTypeFlowCreated:
		return s.handleFlow(ctx, timeoutCtx, callback, app)
	case eventTypeUserCreated:
		return s.handleUserCreated(ctx, callback, app)
	default:
		// 未订阅的事件正常忽略并返回成功，避免飞书对无意义的重试计费。
		logger.Infof(ctx, "linapro-attend：忽略未处理的飞书事件，event_type=%s event_id=%s",
			callback.header.EventType, callback.header.EventID)
		return &Outcome{Ignored: true}, nil
	}
}

// handleUserCreated 把员工入职事件交给后台入职处理，立即返回成功。
//
// 只做解析，不调 employee-core、不碰数据库：同步与预建远超回调时限，由入职处理在后台协程完成并自己重试。
func (s *serviceImpl) handleUserCreated(ctx context.Context, callback *parsedCallback, app larkcfg.App) (*Outcome, error) {
	user, err := callback.userCreated()
	if err != nil {
		logger.Warningf(ctx, "linapro-attend：员工入职事件解析失败，event_id=%s：%v", callback.header.EventID, err)
		return nil, err
	}
	if s.onboard == nil {
		logger.Warningf(ctx, "linapro-attend：入职处理未装配，忽略员工入职事件，event_id=%s 工号=%s",
			callback.header.EventID, user.EmployeeNo)
		return &Outcome{Ignored: true}, nil
	}
	s.onboard.Submit(ctx, onboard.Event{
		EventID:    callback.header.EventID,
		AppID:      app.AppID,
		OpenID:     user.OpenID,
		UserID:     user.UserID,
		EmployeeNo: user.EmployeeNo,
		Name:       user.Name,
	})
	return &Outcome{Onboarding: true}, nil
}

// handleFlow 处理一条打卡流水事件：身份解析 → 幂等落库 → 投出待归属标记。
//
// ctx 用于日志，timeoutCtx 是带回调时限的上下文，落库与入队都在它之内。
func (s *serviceImpl) handleFlow(
	ctx, timeoutCtx context.Context, callback *parsedCallback, app larkcfg.App,
) (*Outcome, error) {
	event, err := callback.flowEvent()
	if err != nil {
		logger.Warningf(ctx, "linapro-attend：打卡事件解析失败，event_id=%s：%v", callback.header.EventID, err)
		return nil, err
	}
	record, err := event.toRecord(app.AppID)
	if err != nil {
		logger.Warningf(ctx, "linapro-attend：打卡事件字段非法，event_id=%s record_id=%s：%v",
			callback.header.EventID, event.RecordID, err)
		return nil, err
	}
	record.EventID = callback.header.EventID
	var state resolveState
	record.EmpID, record.TenantID, state = s.resolveEmployee(ctx, record.AppID, record.LarkUserID)

	saved, err := s.store.Save(timeoutCtx, record)
	if err != nil {
		logger.Errorf(ctx, "linapro-attend：打卡流水落库失败，record_id=%s event_id=%s：%v",
			record.RecordID, record.EventID, err)
		// 超时与写入失败都要返回失败让飞书重推；超时单独给码，便于运维区分慢库与坏库。
		if timeoutCtx.Err() != nil {
			return nil, bizerrWrap(err, CodeCallbackTimeout)
		}
		return nil, bizerrWrap(err, CodeStoreFailed)
	}
	logger.Infof(ctx, "linapro-attend：打卡流水落库完成，record_id=%s app_id=%s emp_id=%d 新增=%t 回填员工=%t",
		record.RecordID, record.AppID, record.EmpID, saved.Inserted, saved.Backfilled)

	// 重复推送也重新入队：首次入队可能因 Redis 故障丢失，重推是一次免费的重试机会，
	// 而 ZSET 的 member 天然去重，不会放大 worker 的工作量。回填员工后的重推同样走这里入队。
	s.enqueue(timeoutCtx, record)

	// 流水已落库，这里返回失败只为让飞书重推：等员工同步后的那次重推回填员工。
	if state == resolveStateNotFound {
		return nil, bizerrNew("飞书身份尚未同步到员工目录，等待飞书重推", CodeEmployeeUnresolved)
	}
	return &Outcome{
		RecordID:   record.RecordID,
		EmpID:      record.EmpID,
		Duplicated: !saved.Inserted,
		Backfilled: saved.Backfilled,
	}, nil
}

// resolveEmployee 用 empcap 的公开契约把 (app_id, user_id) 解析为 EmpID 与租户。
//
// 解析不到时 EmpID 与租户都返回 0 并记告警，不阻断落库（不丢数据）；state 区分
// 「查不到此人、值得让飞书重推」与「重推也无济于事」两种情况，见文件头说明。
// 「员工目录不可用」只看 empcap 服务是否绑定，不判断 employee-core 的启停状态（design D15）。
func (s *serviceImpl) resolveEmployee(
	ctx context.Context, appID, larkUserID string,
) (empID int64, tenantID int, state resolveState) {
	if larkUserID == "" {
		logger.Warningf(ctx, "linapro-attend：打卡事件缺少 employee_id（app_id=%s），emp_id 落 0", appID)
		return 0, 0, resolveStateUnavailable
	}
	if s.resolveEmp == nil {
		logger.Warningf(ctx, "linapro-attend：员工目录不可用，emp_id 落 0（app_id=%s user_id=%s）",
			appID, larkUserID)
		return 0, 0, resolveStateUnavailable
	}
	emp, err := s.resolveEmp(ctx, appID, larkUserID)
	if err != nil {
		if bizerr.Is(err, empcap.CodeEmployeeNotFound) {
			logger.Warningf(ctx, "linapro-attend：飞书身份未注册，emp_id 落 0 并等待飞书重推（app_id=%s user_id=%s）",
				appID, larkUserID)
			return 0, 0, resolveStateNotFound
		}
		logger.Warningf(ctx, "linapro-attend：飞书身份解析失败，emp_id 落 0（app_id=%s user_id=%s）：%v",
			appID, larkUserID, err)
		return 0, 0, resolveStateUnavailable
	}
	if emp == nil || emp.EmpID <= 0 {
		logger.Warningf(ctx, "linapro-attend：飞书身份解析结果为空，emp_id 落 0 并等待飞书重推（app_id=%s user_id=%s）",
			appID, larkUserID)
		return 0, 0, resolveStateNotFound
	}
	return emp.EmpID, emp.TenantID, resolveStateResolved
}

// enqueue 投出待归属标记；失败只记日志，不影响回调成功（design D15）。
//
// 身份未解析（emp_id=0）的流水不入队：每日记录要按 emp_id 定员工与租户，这类流水等重推回填
// 或每日对账前的回填补上员工后再入队。
func (s *serviceImpl) enqueue(ctx context.Context, record *flowRecord) {
	if s.queue == nil {
		return
	}
	if record.EmpID <= 0 {
		logger.Debugf(ctx, "linapro-attend：流水身份未解析，跳过待归属入队（record_id=%s）", record.RecordID)
		return
	}
	marker := pendingq.Marker{
		AppID:      record.AppID,
		TenantID:   record.TenantID,
		EmpID:      record.EmpID,
		LarkUserID: record.LarkUserID,
		WorkDate:   record.CheckTime.Format(workDateLayout),
	}
	if err := s.queue.Enqueue(ctx, marker); err != nil {
		logger.Warningf(ctx, "linapro-attend：待归属标记入队失败，降级为每日对账补算（record_id=%s）：%v",
			record.RecordID, err)
	}
}
