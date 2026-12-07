// Package backend 把 linapro-attend 源码插件装配进宿主插件注册表。
//
// 已完成的任务组：
//   - 任务组 3：飞书考勤组与班次镜像同步——POST /shift-syncs 手动触发、插件启用后一次；
//     每日同步由预建任务的第一步承担，不单独注册定时任务（design D16）；
//   - 任务组 4：打卡事件接入——/open/v1/event 接收 attendance.user_flow.created_v1，
//     验签后幂等落库并投出 Redis 待归属标记；
//   - 任务组 5 第一、二段：归属 worker（每分钟）、每日记录装配与本地判定、外勤卡识别、
//     请假与弹性调休覆盖、重算整行覆盖、缺卡结算（每 30 分钟）、考勤日预建（每天 00:05）、
//     排班刷新（每小时 :15 / :45）与每日对账（每天 04:10）。归属 worker 依赖的 DailyWriter 由 service/daily 实现，
//     预建、排班刷新与每日对账的编排在 service/daytask，三者都在下方 pluginServices 里装配后交给 service/cron；
//   - 任务组 6（部分）：单据员工锁、本地写入与查询、假期余额台账、审批结果入账与重算。员工端「我的单据」与
//     管理端单据查询已开放；提交与飞书审批实例创建、审批事件分发等 linapro-lark-sdk-approval 批准后接入；
//   - 任务 8.4e：/open/v1/event 按 event_type 分发，contact.user.created_v3（员工入职）交给 service/onboard
//     在后台请 employee-core 同步该员工（1、5、15 分钟重试，失败告警），成功后预建他当天的记录；
//   - 任务 8.4d / 9.5：管理端打卡流水列表、按日期区间重拉（GET /flows、POST /flows/repulls）与当前考勤周期
//     （GET /periods/current），页面在 frontend/pages/flow-management.vue；
//   - 任务组 7：节假日日历——周期列表、周期编辑页明细、整周期覆盖保存与日历/排班一致性校验
//     （/holidays/periods...），页面在 frontend/pages/holiday-management.vue。
//
// 其余页面（9.x）在后续任务组接入。
//
// DI 来源：hostConfig、cache 由宿主提供并经 registrar.Services() 传入；Redis 连接池（redisconn）、larksvc、
// pendingq、doclock、opsalert、flowingest、flowquery、period、holiday、shiftsync、daily、ledger、document、approvalsync、attribution、
// onboard、cron 在本包注册期各构造一次（飞书客户端与 Redis 连接池都是长生命周期实例；Redis 连接池只建一个，同时注入待归属队列
// 与单据锁），路由、任务与生命周期回调共用 serviceSet，禁止在请求路径或任务处理函数里重新 New。
package backend

import (
	"context"
	"sync"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/bizerr"
	"lina-core/pkg/logger"
	"lina-core/pkg/plugin/capability"
	"lina-core/pkg/plugin/pluginhost"
	"linapro-lark-sdk/larkalert"
	"linapro-lark-sdk/larkim"

	pluginattend "lina-plugin-linapro-attend"
	documentcontroller "lina-plugin-linapro-attend/backend/internal/controller/document"
	empdocumentcontroller "lina-plugin-linapro-attend/backend/internal/controller/empdocument"
	flowcontroller "lina-plugin-linapro-attend/backend/internal/controller/flow"
	flowingestcontroller "lina-plugin-linapro-attend/backend/internal/controller/flowingest"
	holidaycontroller "lina-plugin-linapro-attend/backend/internal/controller/holiday"
	periodcontroller "lina-plugin-linapro-attend/backend/internal/controller/period"
	shiftsynccontroller "lina-plugin-linapro-attend/backend/internal/controller/shiftsync"
	"lina-plugin-linapro-attend/backend/internal/doclock"
	"lina-plugin-linapro-attend/backend/internal/opsalert"
	"lina-plugin-linapro-attend/backend/internal/pendingq"
	"lina-plugin-linapro-attend/backend/internal/redisconn"
	"lina-plugin-linapro-attend/backend/internal/service/approvalsync"
	"lina-plugin-linapro-attend/backend/internal/service/attribution"
	"lina-plugin-linapro-attend/backend/internal/service/cron"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
	"lina-plugin-linapro-attend/backend/internal/service/daytask"
	"lina-plugin-linapro-attend/backend/internal/service/document"
	"lina-plugin-linapro-attend/backend/internal/service/flowingest"
	"lina-plugin-linapro-attend/backend/internal/service/flowquery"
	"lina-plugin-linapro-attend/backend/internal/service/holiday"
	larksvc "lina-plugin-linapro-attend/backend/internal/service/larksvc"
	"lina-plugin-linapro-attend/backend/internal/service/ledger"
	"lina-plugin-linapro-attend/backend/internal/service/onboard"
	"lina-plugin-linapro-attend/backend/internal/service/period"
	"lina-plugin-linapro-attend/backend/internal/service/shiftsync"

	"lina-plugin-linapro-employee-core/backend/cap/empcap"
)

// pluginID 是本插件在宿主插件注册表中的唯一标识，必须与 plugin.yaml 的 id 保持一致。
const pluginID = "linapro-attend"

// afterEnableTimeout 是「启用后同步一次」的超时。同步在后台协程执行，
// 超时只影响本次同步，不阻塞启用流程。
const afterEnableTimeout = 10 * time.Minute

// serviceSet 是插件内共享的服务实例集合。
type serviceSet struct {
	// lark 是飞书考勤接口的按应用路由层，持有各应用的共享客户端。
	lark larksvc.Service
	// shiftSync 是考勤组与班次同步服务。
	shiftSync shiftsync.Service
	// period 是考勤周期计算服务。
	period period.Service
	// holiday 是节假日日历服务，复用同一个 period 实例读取租户的周期起始日。
	holiday holiday.Service
	// pending 是打卡流水的待归属队列，使用插件唯一的 Redis 连接池。
	pending *pendingq.Queue
	// flowIngest 是飞书事件接入服务（打卡流水与员工入职），回调路由与后续归属 worker 共用。
	flowIngest flowingest.Service
	// onboard 是员工入职事件的后台处理：同步员工后预建当天记录，由 flowIngest 在回调里调用。
	onboard onboard.Service
	// flowQuery 是管理端打卡流水查询。
	flowQuery flowquery.Service
	// daily 是每日记录服务：装配、判定、写回，并实现归属 worker 的每日记录写入契约。
	daily daily.Service
	// dayTask 编排预建、排班刷新与每日对账三个定时任务，写库仍走 daily 的共用函数。
	dayTask daytask.Service
	// attribution 是打卡归属 worker，由 cron 每分钟触发一轮。
	attribution attribution.Service
	// document 是单据的本地写入与查询，持有单据员工锁与台账。
	document document.Service
	// approvalSync 是审批结果入账；审批事件分发在 linapro-lark-sdk-approval 批准后接入回调路由（任务 6.3c）。
	approvalSync approvalsync.Service
	// cron 统一注册本插件的定时任务。
	cron cron.Service
}

var (
	// servicesMu 保护 sharedServices 的初始化。
	servicesMu sync.Mutex
	// sharedServices 是注册期构造的服务实例，路由、任务与生命周期回调共用。
	sharedServices *serviceSet
)

// init 注册源码插件、考勤数据同步路由、定时任务与启用后回调。
func init() {
	plugin := pluginhost.NewDeclarations(pluginID)
	plugin.Assets().UseEmbeddedFiles(pluginattend.EmbeddedFiles)

	if err := plugin.HTTP().RegisterRoutes(
		pluginhost.ExtensionPointHTTPRouteRegister,
		pluginhost.CallbackExecutionModeBlocking,
		registerRoutes,
	); err != nil {
		panic(err)
	}
	if err := plugin.Jobs().RegisterJobs(
		pluginhost.ExtensionPointJobsRegister,
		pluginhost.CallbackExecutionModeBlocking,
		registerJobs,
	); err != nil {
		panic(err)
	}
	if err := plugin.Lifecycle().RegisterAfterEnableHandler(afterEnable); err != nil {
		panic(err)
	}
	if err := pluginhost.RegisterSourcePlugin(plugin); err != nil {
		panic(err)
	}
}

// registerRoutes 绑定管理端路由组（考勤组与班次、考勤单据、打卡流水与手动重拉、考勤周期、节假日日历）、员工端路由组（我的单据）与飞书事件回调路由组。
//
// 管理端路由挂宿主会话鉴权与权限点（权限码声明在接口的 g.Meta 上）；员工端路由挂 empcap.EmpAuth()
// （员工 JWT，design D10），刻意不挂宿主 Auth / Permission；回调路由走对外路由组，只挂上下文、统一响应与
// 请求体上限，来源校验在接入服务内完成（design D2）。
func registerRoutes(_ context.Context, registrar pluginhost.HTTPRegistrar) error {
	caps := registrar.Services()
	services, err := pluginServices(caps)
	if err != nil {
		return err
	}
	if caps.BizCtx() == nil {
		return gerror.New("linapro-attend：管理端路由需要宿主 bizctx 能力（读取租户与数据范围）")
	}
	var (
		routes      = registrar.Routes()
		middlewares = routes.Middlewares()
	)
	routes.Group(routes.APIPrefix(), func(group pluginhost.RouteGroup) {
		group.Group("/api/v1", func(group pluginhost.RouteGroup) {
			group.Middleware(
				middlewares.NeverDoneCtx(),
				middlewares.HandlerResponse(),
				middlewares.CORS(),
				middlewares.RequestBodyLimit(),
				middlewares.Ctx(),
			)
			group.Group("/", func(group pluginhost.RouteGroup) {
				group.Middleware(
					middlewares.Auth(),
					middlewares.Tenancy(),
					middlewares.Permission(),
				)
				group.Bind(
					shiftsynccontroller.NewV1(services.shiftSync),
					documentcontroller.NewV1(services.document, caps.BizCtx()),
					flowcontroller.NewV1(services.flowQuery, services.dayTask, caps.BizCtx()),
					periodcontroller.NewV1(services.period, caps.BizCtx()),
					holidaycontroller.NewV1(services.holiday, caps.BizCtx()),
				)
			})
		})
		// 员工端：身份经 empcap.EmpAuth() 注入员工上下文，数据范围固定为本人（empscope.ForEmployee）。
		group.Group("/api/v1/emp", func(group pluginhost.RouteGroup) {
			group.Middleware(
				middlewares.NeverDoneCtx(),
				middlewares.HandlerResponse(),
				middlewares.CORS(),
				middlewares.RequestBodyLimit(),
				empcap.EmpAuth(),
			)
			group.Bind(empdocumentcontroller.NewV1(services.document))
		})
		// 飞书事件回调：调用方是飞书开放平台，没有宿主会话，刻意不挂 Auth / Tenancy / Permission。
		// 响应体由控制器自己写（challenge 必须原样返回），宿主的统一响应中间件在检测到已写入字节后
		// 不再包装，因此挂 HandlerResponse 也不会改写回调响应。
		group.Group("/open/v1", func(group pluginhost.RouteGroup) {
			group.Middleware(
				middlewares.NeverDoneCtx(),
				middlewares.HandlerResponse(),
				middlewares.RequestBodyLimit(),
			)
			group.POST("/event", flowingestcontroller.New(services.flowIngest).Handle)
		})
	})
	return routes.Err()
}

// registerJobs 把本插件的定时任务交给 service/cron 统一注册（backend-go.md「定时任务要求」）。
func registerJobs(ctx context.Context, registrar pluginhost.JobsRegistrar) error {
	services, err := pluginServices(registrar.Services())
	if err != nil {
		return err
	}
	return services.cron.Register(ctx, registrar)
}

// afterEnable 在插件启用成功后后台同步一次考勤组与班次，让镜像表在首次使用前就有数据。
//
// 生命周期入参不携带宿主服务，因此复用注册期构造的共享实例。同步在后台协程执行并带超时：
// 失败只记日志，不阻塞、不回滚启用（design D16）。
func afterEnable(ctx context.Context, input pluginhost.SourcePluginLifecycleInput) error {
	services := currentServices()
	if services == nil {
		logger.Warningf(ctx, "linapro-attend：插件 %s 启用后同步跳过，服务实例尚未构造", input.PluginID())
		return nil
	}
	// 摆脱宿主回调的超时预算，同时保证协程不会无限期挂着。
	syncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), afterEnableTimeout)
	go func() {
		defer cancel()
		result, err := services.shiftSync.Run(syncCtx)
		if err != nil {
			logger.Warningf(syncCtx, "linapro-attend：启用后考勤组与班次同步失败（不影响启用）：%v", err)
			return
		}
		logger.Infof(syncCtx, "linapro-attend：启用后考勤组与班次同步完成，应用数=%d", len(result.Apps))
	}()
	return nil
}

// pluginServices 返回注册期构造的共享服务实例，首次调用时按宿主能力构造。
//
// 构造失败必须向上返回错误，由注册入口决定是否中止；这里不 panic、也不返回半成品。
// Redis 是硬依赖（design D15，2026-11-24 决策 8）：redis.address 为空时直接返回错误，插件注册失败。
func pluginServices(caps capability.Services) (*serviceSet, error) {
	servicesMu.Lock()
	defer servicesMu.Unlock()
	if sharedServices != nil {
		return sharedServices, nil
	}
	if caps == nil || caps.HostConfig() == nil {
		return nil, gerror.New("linapro-attend：注册需要宿主 hostconfig 能力")
	}
	var (
		hostConfig = caps.HostConfig()
		ctx        = context.Background()
	)
	lark, err := larksvc.New(ctx, hostConfig)
	if err != nil {
		return nil, gerror.Wrap(err, "linapro-attend：构造飞书考勤客户端失败")
	}
	redisConfig, err := redisconn.LoadConfig(ctx, hostConfig)
	if err != nil {
		return nil, err
	}
	// 插件唯一的 Redis 连接池：待归属队列与单据锁共用，不各建一个（design D17）。
	redisClient, err := redisconn.New(redisConfig)
	if err != nil {
		return nil, err
	}
	pending, err := pendingq.New(redisClient, pendingq.LoadConfig(ctx, hostConfig))
	if err != nil {
		return nil, gerror.Wrap(err, "linapro-attend：构造打卡待归属队列失败")
	}
	docLock, err := doclock.New(redisClient)
	if err != nil {
		return nil, gerror.Wrap(err, "linapro-attend：构造单据员工锁失败")
	}
	// 运维告警：照 linapro-monitor-apilog 的 alertEnv 写法，配置键 plugin.linapro-attend.alert。
	alert := opsalert.New(larkalert.Env{
		Config: hostConfig,
		Cache:  caps.Cache(),
		NewClient: func(appID, appSecret string) larkalert.TextSender {
			return larkim.NewClient(appID, appSecret)
		},
	})
	var (
		shiftSync = shiftsync.New(lark, alert)
		// daily.New 需要三份额外能力：班次镜像缺行时按 id 补拉（由同步服务提供）、窗口关闭结算重拉用的
		// 飞书查询（larksvc）、员工到飞书 user_id 的解析（empcap，见 resolveLarkUserIDsByEmpIDs）。
		dailySvc  = daily.New(shiftSync, lark, resolveLarkUserIDsByEmpIDs, alert)
		ledgerSvc = ledger.New()
		periodSvc = period.New(hostConfig)
	)
	attributionSvc, err := attribution.New(lark, pending, dailySvc, attribution.Config{})
	if err != nil {
		return nil, gerror.Wrap(err, "linapro-attend：构造打卡归属 worker 失败")
	}
	// dayTask 复用注册期的四个共享实例：飞书路由层、镜像同步、每日记录服务、考勤周期（手动重拉校验强制刷新）；
	// 员工解析走 empcap 的批量只读接口（resolveEmployeesByLarkUserIDs），不在方法内 New。
	dayTaskSvc, err := daytask.New(lark, shiftSync, dailySvc, resolveEmployeesByLarkUserIDs, periodSvc, alert)
	if err != nil {
		return nil, gerror.Wrap(err, "linapro-attend：构造每日记录任务失败")
	}
	// 入职处理复用 dayTask 的单人预建入口与同一个告警出口；员工同步走 empcap 的单员工同步门面
	// （调用时现取 employee-core 的绑定，未绑定返回 CodeServiceUnbound），不在方法内 New。
	onboardSvc := onboard.New(empcap.SyncEmployeeByLarkOpenID, dayTaskSvc, alert)
	sharedServices = &serviceSet{
		lark:         lark,
		shiftSync:    shiftSync,
		period:       periodSvc,
		holiday:      holiday.New(periodSvc),
		pending:      pending,
		flowIngest:   flowingest.New(lark.Apps(), pending, resolveEmpFromLarkIdentity, onboardSvc),
		onboard:      onboardSvc,
		flowQuery:    flowquery.New(resolveEmpIDByEmployeeNo, loadFlowEmployees),
		daily:        dailySvc,
		dayTask:      dayTaskSvc,
		attribution:  attributionSvc,
		document:     document.New(docLock, ledgerSvc),
		approvalSync: approvalsync.New(ledgerSvc, dailySvc, alert),
		cron:         cron.New(dayTaskSvc, attributionSvc, dailySvc),
	}
	return sharedServices, nil
}

// resolveEmpFromLarkIdentity 把 (飞书应用 app_id, 飞书 user_id) 解析为员工。
//
// empcap 的服务由 linapro-employee-core 在其注册期绑定，绑定时机与插件 init 顺序无关，
// 因此每次调用现取绑定服务（facade 查找，不是 New()）。employee-core 在 init 中无条件绑定，
// 只有它未编译进宿主时才是未绑定：此时返回 CodeServiceUnbound，接入服务按「目录不可用」落 emp_id=0、
// 返回成功并告警；在插件管理里禁用 employee-core 不会解绑，解析照常进行（design D15，不判断启停）。
// 查不到此人时返回 CodeEmployeeNotFound，接入服务据此让飞书重推以回填员工（design D3）。
func resolveEmpFromLarkIdentity(ctx context.Context, larkAppID, larkUserID string) (*empcap.Employee, error) {
	empSvc := empcap.BoundEmployeeService()
	if empSvc == nil {
		return nil, bizerr.NewCode(empcap.CodeServiceUnbound)
	}
	empID, err := empSvc.ResolveEmpIDByLarkUserID(ctx, larkAppID, larkUserID)
	if err != nil {
		return nil, err
	}
	emp, err := empSvc.GetByID(ctx, empID)
	if err != nil {
		return nil, err
	}
	if emp == nil {
		return nil, bizerr.NewCode(empcap.CodeEmployeeNotFound)
	}
	return emp, nil
}

// resolveLarkUserIDsByEmpIDs 把一批员工解析为某个飞书应用下的 user_id（窗口关闭结算重拉用）。
//
// 方向与 resolveEmpFromLarkIdentity 相反：每日记录只带内部 EmpID，重拉却要飞书 user_id 才能查
// user_tasks 与排班。两步都走 empcap 的批量只读接口，一次查询覆盖整批，不在循环里逐个查：
//   - MapByEmpIDs 取工号（EmpID 全局唯一，不按租户过滤）；
//   - MapOwnLarkUserIDsByEmployeeNo 取该应用的 own 身份索引（考勤用本人身份，assoc 是他企业视角，
//     不属于本企业考勤）。
//
// 解析不出来的人（目录里没有、缺「获取用户 user_id」权限、同一工号撞多个 user_id）不出现在返回的
// 映射里：调用方跳过这人的重拉、直接结算。员工服务未绑定或查询失败时返回错误，由调用方告警。
func resolveLarkUserIDsByEmpIDs(ctx context.Context, appID string, empIDs []int64) (map[int64]string, error) {
	empSvc := empcap.BoundEmployeeService()
	if empSvc == nil {
		return nil, gerror.New("linapro-attend：员工服务未绑定，无法把员工解析为飞书 user_id")
	}
	emps, err := empSvc.MapByEmpIDs(ctx, empIDs)
	if err != nil {
		return nil, gerror.Wrap(err, "linapro-attend：批量读取员工失败")
	}
	index, err := empSvc.MapOwnLarkUserIDsByEmployeeNo(ctx, appID)
	if err != nil {
		return nil, gerror.Wrapf(err, "linapro-attend：读取飞书应用 %s 的 user_id 索引失败", appID)
	}
	users := make(map[int64]string, len(emps))
	for empID, emp := range emps {
		if emp == nil || emp.EmployeeNo == "" {
			continue
		}
		if userID, found := index.ByEmployeeNo[emp.EmployeeNo]; found && userID != "" {
			users[empID] = userID
		}
	}
	return users, nil
}

// resolveEmployeesByLarkUserIDs 把一批飞书 user_id 解析为某个应用下的员工身份（预建、排班刷新与每日对账用，
// 每日对账前回填 emp_id=0 的流水也走它）。
//
// 方向与 resolveLarkUserIDsByEmpIDs 相反，仍是两步批量查询，不在循环里查目录：
//   - MapOwnLarkUserIDsByEmployeeNo 取该应用的「工号 → user_id」索引（只认 own 身份，考勤用本人身份），
//     反转成「user_id → 工号」；
//   - MapByEmployeeNosAnyTenant 一次取回这批工号的员工行（EmpID 与租户）。
//
// 解析不出来的人（该企业没有此人的 own 身份、身份应用缺「获取用户 user_id」权限、同一工号撞多个
// user_id）不出现在返回的映射里，调用方跳过这人不建记录。
func resolveEmployeesByLarkUserIDs(
	ctx context.Context, appID string, userIDs []string,
) (map[string]daytask.Employee, error) {
	out := make(map[string]daytask.Employee, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	empSvc := empcap.BoundEmployeeService()
	if empSvc == nil {
		return nil, gerror.New("linapro-attend：员工服务未绑定，无法把飞书 user_id 解析为员工")
	}
	index, err := empSvc.MapOwnLarkUserIDsByEmployeeNo(ctx, appID)
	if err != nil {
		return nil, gerror.Wrapf(err, "linapro-attend：读取飞书应用 %s 的 user_id 索引失败", appID)
	}
	var (
		noByUserID  = make(map[string]string, len(index.ByEmployeeNo))
		employeeNos = make([]string, 0, len(userIDs))
	)
	for employeeNo, userID := range index.ByEmployeeNo {
		if _, dup := noByUserID[userID]; dup {
			continue
		}
		noByUserID[userID] = employeeNo
	}
	for _, userID := range userIDs {
		if employeeNo, found := noByUserID[userID]; found {
			employeeNos = append(employeeNos, employeeNo)
		}
	}
	emps, err := empSvc.MapByEmployeeNosAnyTenant(ctx, employeeNos)
	if err != nil {
		return nil, gerror.Wrap(err, "linapro-attend：批量读取员工失败")
	}
	for _, userID := range userIDs {
		employeeNo, found := noByUserID[userID]
		if !found {
			continue
		}
		emp, ok := emps[employeeNo]
		if !ok || emp == nil {
			continue
		}
		out[userID] = daytask.Employee{EmpID: emp.EmpID, TenantID: emp.TenantID, EmployeeNo: emp.EmployeeNo}
	}
	return out, nil
}

// resolveEmpIDByEmployeeNo 在某个租户内按工号解析员工 EmpID（管理端流水列表按工号筛选用）。
//
// 走 empcap 的批量只读接口（一次查询，按租户过滤），查不到时 found 为 false；员工服务未绑定时返回错误。
func resolveEmpIDByEmployeeNo(ctx context.Context, tenantID int, employeeNo string) (int64, bool, error) {
	empSvc := empcap.BoundEmployeeService()
	if empSvc == nil {
		return 0, false, gerror.New("linapro-attend：员工服务未绑定，无法按工号解析员工")
	}
	emps, err := empSvc.MapByEmployeeNos(ctx, tenantID, []string{employeeNo})
	if err != nil {
		return 0, false, gerror.Wrap(err, "linapro-attend：按工号读取员工失败")
	}
	emp, found := emps[employeeNo]
	if !found || emp == nil {
		return 0, false, nil
	}
	return emp.EmpID, true, nil
}

// loadFlowEmployees 按一批 EmpID 一次读取员工的姓名与工号（管理端流水列表当页展示用）。
//
// 员工服务未绑定时返回错误，列表据此把姓名与工号留空、不让请求失败。
func loadFlowEmployees(ctx context.Context, empIDs []int64) (map[int64]flowquery.Employee, error) {
	empSvc := empcap.BoundEmployeeService()
	if empSvc == nil {
		return nil, gerror.New("linapro-attend：员工服务未绑定，无法读取员工姓名")
	}
	emps, err := empSvc.MapByEmpIDs(ctx, empIDs)
	if err != nil {
		return nil, gerror.Wrap(err, "linapro-attend：批量读取员工失败")
	}
	out := make(map[int64]flowquery.Employee, len(emps))
	for empID, emp := range emps {
		if emp == nil {
			continue
		}
		out[empID] = flowquery.Employee{EmployeeNo: emp.EmployeeNo, Name: emp.Name}
	}
	return out, nil
}

// currentServices 返回已构造的共享实例；尚未构造时返回 nil。
func currentServices() *serviceSet {
	servicesMu.Lock()
	defer servicesMu.Unlock()
	return sharedServices
}
