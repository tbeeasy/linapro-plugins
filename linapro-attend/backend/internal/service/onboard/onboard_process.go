// 本文件实现入职事件的后台处理：同步员工（按固定节奏重试）→ 失败告警 → 成功后预建当天记录。
//
// 失败分类只认 empcap 的错误码（bizerr.Is 按码匹配，不依赖 errors.Is 匹配包装后的错误）：
//   - CodeEmployeeSyncUnavailable（同步开关关闭、不是身份应用、缺 user_id / open_id、公司未映射租户）、
//     CodeLarkUserNotFound、CodeServiceUnbound（employee-core 未绑定）重试无意义，直接告警；
//   - CodeEmployeeSyncNotReady（Moka 未就绪、外部数据源暂时不可用、缺工号）与其他错误（含 1 分钟超时）
//     按 1、5、15 分钟重试，用尽告警。
package onboard

import (
	"context"
	"fmt"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/bizerr"
	"lina-core/pkg/logger"

	"lina-plugin-linapro-attend/backend/internal/opsalert"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
	"lina-plugin-linapro-attend/backend/internal/service/daytask"
	"lina-plugin-linapro-employee-core/backend/cap/empcap"
)

// Submit 受理一次入职事件，后台协程完成同步与预建。
func (s *serviceImpl) Submit(ctx context.Context, ev Event) {
	base := context.WithoutCancel(ctx)
	logger.Infof(ctx, "linapro-attend：收到员工入职事件，转后台同步（event_id=%s app_id=%s 工号=%s 姓名=%s）",
		ev.EventID, ev.AppID, ev.EmployeeNo, ev.Name)
	s.spawn(func() { s.process(base, ev) })
}

// process 是后台协程的主体：同步成功则预建，失败按分类告警。base 不会被取消。
func (s *serviceImpl) process(base context.Context, ev Event) {
	synced, err := s.syncWithRetry(base, ev)
	if err != nil {
		s.notify(base, ev, err)
		return
	}
	s.prebuildMember(base, ev, synced)
}

// syncWithRetry 同步一次员工，可重试失败按 retryDelays 等待后重试，返回最后一次的结果。
func (s *serviceImpl) syncWithRetry(base context.Context, ev Event) (*empcap.SyncedEmployee, error) {
	synced, err := s.syncOnce(base, ev)
	for attempt := 0; err != nil && retryable(err) && attempt < len(s.retryDelays); attempt++ {
		delay := s.retryDelays[attempt]
		logger.Warningf(base, "linapro-attend：入职员工同步失败，%s 后第 %d 次重试（app_id=%s 工号=%s 姓名=%s）：%v",
			delay, attempt+1, ev.AppID, ev.EmployeeNo, ev.Name, err)
		if waitErr := s.sleep(base, delay); waitErr != nil {
			return nil, gerror.Wrapf(err, "等待重试时已取消（%v）", waitErr)
		}
		synced, err = s.syncOnce(base, ev)
	}
	return synced, err
}

// syncOnce 带 1 分钟超时调一次员工同步；结果缺员工行时按可重试失败处理。
func (s *serviceImpl) syncOnce(base context.Context, ev Event) (*empcap.SyncedEmployee, error) {
	ctx, cancel := context.WithTimeout(base, attemptTimeout)
	defer cancel()
	synced, err := s.sync(ctx, empcap.SyncEmployeeInput{
		LarkAppID:  ev.AppID,
		OpenID:     ev.OpenID,
		UserID:     ev.UserID,
		EmployeeNo: ev.EmployeeNo,
	})
	if err != nil {
		return nil, err
	}
	if synced == nil || synced.Employee == nil || synced.Employee.EmpID <= 0 || synced.LarkUserID == "" {
		return nil, gerror.New("员工同步返回了空结果")
	}
	return synced, nil
}

// retryable 报告同步错误是否值得重试：只有三类明确不可重试的错误码返回 false。
func retryable(err error) bool {
	switch {
	case bizerr.Is(err, empcap.CodeEmployeeSyncUnavailable),
		bizerr.Is(err, empcap.CodeLarkUserNotFound),
		bizerr.Is(err, empcap.CodeServiceUnbound):
		return false
	default:
		return true
	}
}

// notify 发一条入职同步失败告警，正文写清应用、姓名、工号与原因。
func (s *serviceImpl) notify(ctx context.Context, ev Event, err error) {
	reason := "重试用尽"
	if !retryable(err) {
		reason = "不可重试"
	}
	detail := fmt.Sprintf("应用=%s 姓名=%s 工号=%s 入职员工同步失败（%s），当天记录未预建：%v",
		ev.AppID, ev.Name, ev.EmployeeNo, reason, err)
	if s.alert == nil {
		logger.Warningf(ctx, "linapro-attend：%s", detail)
		return
	}
	s.alert.Notify(ctx, opsalert.KindOnboardSyncFailed, detail)
}

// prebuildMember 带 1 分钟超时预建这个人当天的记录；失败只记日志并告警，不再重试同步。
//
// 预建内部的飞书接口失败已由 daytask 告警（KindPrebuildSkipped）；这里只处理读镜像或写库失败，
// 同样发 KindPrebuildSkipped，由 00:05 预建或打卡时的缺行兜底补上。
func (s *serviceImpl) prebuildMember(base context.Context, ev Event, synced *empcap.SyncedEmployee) {
	ctx, cancel := context.WithTimeout(base, attemptTimeout)
	defer cancel()
	emp := synced.Employee
	result, err := s.prebuild.PrebuildMember(ctx, daytask.MemberInput{
		AppID:      ev.AppID,
		LarkUserID: synced.LarkUserID,
		Employee:   daytask.Employee{EmpID: emp.EmpID, TenantID: emp.TenantID, EmployeeNo: emp.EmployeeNo},
	})
	if err != nil {
		logger.Errorf(base, "linapro-attend：入职员工已同步，但预建当天记录失败（app_id=%s emp_id=%d 工号=%s）：%v",
			ev.AppID, emp.EmpID, emp.EmployeeNo, err)
		if s.alert != nil {
			s.alert.Notify(base, opsalert.KindPrebuildSkipped, fmt.Sprintf(
				"应用=%s 姓名=%s 工号=%s 入职员工已同步，但预建当天记录失败：%v", ev.AppID, emp.Name, emp.EmployeeNo, err))
		}
		return
	}
	logger.Infof(base, "linapro-attend：入职员工处理完成（app_id=%s emp_id=%d tenant_id=%d 工号=%s 需打卡成员=%t 预建结果=%s）",
		ev.AppID, emp.EmpID, emp.TenantID, emp.EmployeeNo, result.Member, outcomeText(result))
}

// outcomeText 把预建结果翻成日志里的中文。
func outcomeText(result daytask.MemberResult) string {
	if !result.Member {
		return "不是需打卡成员或无法确认，未建"
	}
	switch result.Outcome {
	case daily.PrebuildCreated:
		return "已新建"
	case daily.PrebuildExists:
		return "已有记录，未改动"
	default:
		return "跳过"
	}
}

// sleepContext 等待 delay；ctx 先结束时返回 ctx 的错误。
func sleepContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
