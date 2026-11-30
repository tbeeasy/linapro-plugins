// 本文件封装 Moka 应聘记录相关接口：ehrApplications 拉取（含 basicInfo、jobInfo、
// interviewInfo 投影）、推进阶段、面试信息与处理结果查询。共享库只做请求组装与
// 反序列化投影，不做业务拼接或裁剪；Moka 字段类型与文档不一致时用本文件内的容错
// 类型解析，避免单个字段形态变化导致整页解析失败。

package moka

import (
	"context"
	"encoding/json"
	"fmt"
	"lina-core/pkg/logger"
	"net/url"
	"strings"

	"github.com/gogf/gf/v2/errors/gerror"
)

const (
	ehrApplicationsPath      = "/api-platform/v2/data/ehrApplications"
	interviewInformationPath = "/api-platform/v1/interview/interview-information"
	moveApplicationStagePath = "/api-platform/v1/applications/move_application_stage"
	getHandleResultPath      = "/api-platform/candidate/v1/get_handle_Result"
)

// HandleResultAccept 是 get_handle_Result 中「通过」的处理结果枚举值。
const HandleResultAccept = "accept"

// basicInfo.sourceType 的取值（Moka 整数枚举，以字符串承载）。
// 与 HandleResultAccept 同口径：共享库只声明枚举取值，语义到展示文案的映射由调用方负责。
const (
	// SourceTypeSearch 主动搜索。
	SourceTypeSearch = "1"
	// SourceTypeApply 主动投递。
	SourceTypeApply = "2"
	// SourceTypeReferral 人才推荐。
	SourceTypeReferral = "3"
)

// InterviewType 是面试方式的命名类型，取自 Moka `interviewInfo.interviewType`
// 字符串枚举。用于集中管理判定「是否视频面试」的枚举语义，避免硬编码字符串。
type InterviewType string

const (
	// InterviewTypeVideo 视频面试，是否应约后需调用 interview-information 补视频链接的唯一类型。
	InterviewTypeVideo InterviewType = "视频面试"
	// InterviewTypeOnsite 现场面试。
	InterviewTypeOnsite InterviewType = "现场面试"
	// InterviewTypePhone 电话面试。
	InterviewTypePhone InterviewType = "电话面试"
)

// InterviewStatus 是面试状态的命名类型，取自 Moka `interviewInfo.status` 字符串枚举。
type InterviewStatus string

const (
	// InterviewStatusCancelled 已取消，语义等价「未应约」。
	InterviewStatusCancelled InterviewStatus = "已取消"
	// InterviewStatusOngoing 未结束。
	InterviewStatusOngoing InterviewStatus = "未结束"
	// InterviewStatusFinished 已结束。
	InterviewStatusFinished InterviewStatus = "已结束"
)

// ApplicationStage 是嵌在候选人 basicInfo 中的招聘阶段引用。
type ApplicationStage struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Type int    `json:"type"`
}

// ApplicationBasicInfo 是 ehrApplications 返回的候选人身份与归档字段。
// ArchiveReasons 归档原因来源不稳定（Moka 文档标注为 string，实际可能是含
// name 字段的对象），故用 archiveName 容错解析，调用方通过 ArchiveReasonName 读取。
type ApplicationBasicInfo struct {
	ApplicationID  int64             `json:"applicationId"`
	CandidateID    int64             `json:"candidateId"`
	Name           string            `json:"name"`
	Phone          string            `json:"phone"`          // 候选人电话
	Email          string            `json:"email"`          // 候选人邮箱
	Experience     int               `json:"experience"`     // 工作年限
	AcademicDegree string            `json:"academicDegree"` // 学历
	LastSchool     string            `json:"lastSchool"`     // 毕业院校
	SourceName     string            `json:"sourceName"`     // 简历来源
	SourceType     flexNumberString  `json:"sourceType"`     // 简历来源类型（1 主动搜索、2 主动投递、3 人才推荐；缺失时为空串）
	ResumeURL      string            `json:"resumeUrl"`      // 简历文件下载链接（48h 有效）
	ResumeKey      string            `json:"resumeKey"`      // 简历文件 key
	AppliedAt      string            `json:"appliedAt"`      // 申请时间（ISO 8601）
	Stage          ApplicationStage  `json:"stage"`
	Archived       bool              `json:"archived"`
	ArchiveReasons archiveName       `json:"archiveReasons"`
	Owner          *ApplicationOwner `json:"owner"` // 候选人归属人（简历 owner）
}

// ApplicationOwner 是候选人归属人（简历 owner）信息。
type ApplicationOwner struct {
	Name       string `json:"name"`       // 归属人姓名
	Phone      string `json:"phone"`      // 归属人电话
	Email      string `json:"email"`      // 归属人邮箱
	Number     string `json:"number"`     // 归属人工号（moka_employee_no 外键）
	EmployeeID string `json:"employeeId"` // 归属人工号（同 Number，Moka 返回两个字段）
}

// ArchiveReasonName 返回归档原因文本，无归档原因时返回空串。
func (b ApplicationBasicInfo) ArchiveReasonName() string {
	return string(b.ArchiveReasons)
}

// InterviewerRef 是面试官反馈条目内的面试官人员引用。EmployeeID 取 employeeId 字段，
// 即该面试官的 Moka 员工工号（与 pushCandidate 事件 owners.employee_id 同工号语义），
// 供人员字段按工号解析为 open_id。Name 仅作排障可读，不用于人员字段编码。
type InterviewerRef struct {
	Name       string `json:"name"`
	EmployeeID string `json:"employeeId"`
}

// InterviewerFeedback 是 interviewInfo 条目 interviewerFeedbacks 数组的单个元素，
// 承载一名面试官及其反馈；本同步仅取其中的面试官人员引用（Interviewer）。
type InterviewerFeedback struct {
	Interviewer InterviewerRef `json:"interviewer"`
}

// InterviewRound 是 ehrApplications 返回体内 interviewInfo 的单个面试轮次条目。
// StartTime 用 flexNumberString 容错解析（Moka 可能返回毫秒时间戳数字或 ISO 字符串）。
// IntervieweeVideoURL 在 interviewInfo 中可能为空，需求2 视频面试场景会用
// interview-information 接口的返回值覆盖。
// InterviewerFeedbacks 承载该轮次全部面试官（一轮可能多名），面试官工号由
// InterviewerEmployeeNos 汇总提取，用于人员字段按工号解析。
// GroupInterviewID 是 Moka 内全局唯一的面试标识；同一申请同一轮次可能有多条面试
// （如两名面试官各面一场「一面」），轮次名不足以区分，调用方应以它定位单条面试。
// 缺失或为 null 时为零值 0。
type InterviewRound struct {
	GroupInterviewID     int64                 `json:"groupInterviewId"`
	Round                int                   `json:"round"`
	RoundName            string                `json:"roundName"`
	InterviewType        InterviewType         `json:"interviewType"`
	Status               InterviewStatus       `json:"status"`
	StartTime            flexNumberString      `json:"startTime"`
	IntervieweeVideoURL  string                `json:"intervieweeVideoUrl"`
	InterviewerFeedbacks []InterviewerFeedback `json:"interviewerFeedbacks"`
}

// InterviewerEmployeeNos 返回该轮次全部面试官的工号
// （interviewerFeedbacks[].interviewer.employeeId），按出现顺序去重、跳过空工号；
// 无面试官时返回 nil。供「面试官」人员列按工号批量解析为 open_id。
func (r InterviewRound) InterviewerEmployeeNos() []string {
	seen := make(map[string]struct{}, len(r.InterviewerFeedbacks))
	nos := make([]string, 0, len(r.InterviewerFeedbacks))
	for _, fb := range r.InterviewerFeedbacks {
		no := strings.TrimSpace(fb.Interviewer.EmployeeID)
		if no == "" {
			continue
		}
		if _, dup := seen[no]; dup {
			continue
		}
		seen[no] = struct{}{}
		nos = append(nos, no)
	}
	return nos
}

// JobRank 是 jobInfo.jobRanksInfo 的单个岗位级别条目。
// Level 文档标注为 string、生产实测为数字，故用 flexNumberString 容错解析，
// 调用方通过 Level.String() 以字符串读取。
type JobRank struct {
	Name  string           `json:"name"`  // 级别名称
	Type  string           `json:"type"`  // 级别类型
	Level flexNumberString `json:"level"` // 级别等级
}

// JobInfo 是 ehrApplications 返回体内 jobInfo 的岗位信息投影，只保留岗位名称与岗位级别。
// jobInfo 缺失或为 null、jobRanksInfo 为 null 或空数组时保持零值，不视为错误。
type JobInfo struct {
	Title        string    `json:"title"`        // 岗位名称
	JobRanksInfo []JobRank `json:"jobRanksInfo"` // 岗位级别列表
}

// RankNames 返回岗位级别名称（jobRanksInfo[].name），按出现顺序去重、跳过空名称；
// 无级别时返回 nil。名称拼接等展示规则由调用方决定，共享库不做拼接。
func (j JobInfo) RankNames() []string {
	var (
		seen  = make(map[string]struct{}, len(j.JobRanksInfo))
		names []string
	)
	for _, rank := range j.JobRanksInfo {
		name := strings.TrimSpace(rank.Name)
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	return names
}

// EhrApplication 是 ehrApplications 响应列表的单个候选人条目。
// InterviewInfo 用 interviewRounds 容错解析（可能是 null、单对象或数组）。
type EhrApplication struct {
	BasicInfo     ApplicationBasicInfo `json:"basicInfo"`
	JobInfo       JobInfo              `json:"jobInfo"`
	InterviewInfo interviewRounds      `json:"interviewInfo"`
}

// Rounds 返回该候选人的全部面试轮次条目，无面试时返回 nil。
func (a EhrApplication) Rounds() []InterviewRound {
	return a.InterviewInfo
}

type ehrApplicationsEnvelope struct {
	Code int              `json:"code"`
	Msg  string           `json:"msg"`
	Data []EhrApplication `json:"data"`
	// Next 是 Moka 的分页游标：非空表示还有下一页，下次请求仅需带上该值即可续拉。
	Next string `json:"next"`
}

// EhrApplicationsQuery 是 ehrApplications 的查询过滤条件。Archived 为 nil 时
// 不传 archived 参数；时间范围为空时不传，传入时须为北京时间
// `YYYY-MM-DDTHH:mm:ss.sssZ` 格式，由 Moka 服务端按时间过滤。
type EhrApplicationsQuery struct {
	StageIDs          []int64 // 招聘阶段 ID 列表，必填
	Archived          *bool   // 归档过滤：nil=不传，true=仅已归档，false=仅未归档
	UpdateAtStartTime string  // 更新时间起（北京时间 YYYY-MM-DDTHH:mm:ss.sssZ），空=不传
	UpdateAtEndTime   string  // 更新时间止（北京时间 YYYY-MM-DDTHH:mm:ss.sssZ），空=不传
	// 申请时间过滤（候选人投递简历的时间）
	ApplicationAppliedAtStartTime string // 申请时间起（北京时间 YYYY-MM-DDTHH:mm:ss.sssZ），空=不传
	ApplicationAppliedAtEndTime   string // 申请时间止（北京时间 YYYY-MM-DDTHH:mm:ss.sssZ），空=不传
}

// EhrApplications 按 query 拉取候选人。支持按阶段 ID、归档状态和更新时间/申请时间范围过滤，
// 过滤均由 Moka 服务端完成。阶段无候选人时返回空切片（非 error）。
// Moka 该接口通过与 data 平级的 next 游标分页：返回非空 next 表示还有下一页，
// 续拉时只需带上 next 参数（其余过滤条件无需再传），直至 next 为空聚合全部结果。
func (c *Client) EhrApplications(ctx context.Context, query EhrApplicationsQuery) ([]EhrApplication, error) {
	payload := map[string]any{"stageIds": query.StageIDs}
	if query.Archived != nil {
		payload["archived"] = *query.Archived
	}
	if query.UpdateAtStartTime != "" {
		payload["updateAtStartTime"] = query.UpdateAtStartTime
	}
	if query.UpdateAtEndTime != "" {
		payload["updateAtEndTime"] = query.UpdateAtEndTime
	}
	if query.ApplicationAppliedAtStartTime != "" {
		payload["applicationAppliedAtStartTime"] = query.ApplicationAppliedAtStartTime
	}
	if query.ApplicationAppliedAtEndTime != "" {
		payload["applicationAppliedAtEndTime"] = query.ApplicationAppliedAtEndTime
	}

	var all []EhrApplication
	for page := 1; ; page++ {
		body, err := json.Marshal(payload)
		if err != nil {
			return nil, gerror.Wrap(err, "moka-recruit: 序列化 ehrApplications 请求体失败")
		}

		// 打印请求参数，便于排查日期格式等服务端解析问题。
		logger.Debugf(ctx, "moka-recruit: ehrApplications 第 %d 页请求参数 %s", page, string(body))

		raw, err := c.PostJSON(ctx, ehrApplicationsPath, body)
		if err != nil {
			return nil, err
		}

		// 打印原始返回值
		logger.Debugf(ctx, "moka-recruit: ehrApplications 原始请求返回值 %s", string(raw))

		var env ehrApplicationsEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return nil, gerror.Wrapf(err, "moka-recruit: 解析 ehrApplications 响应失败: %s", truncate(string(raw), 512))
		}
		if env.Code != 200 {
			return nil, gerror.Newf("moka-recruit: ehrApplications 接口返回 code=%d msg=%q", env.Code, env.Msg)
		}

		all = append(all, env.Data...)
		logger.Debugf(ctx, "moka-recruit: ehrApplications 第 %d 页返回 %d 条, next=%q", page, len(env.Data), env.Next)

		// next 为空表示无更多分页，结束聚合。
		if strings.TrimSpace(env.Next) == "" {
			break
		}
		// 续拉时仅需带上 next 游标，其余过滤条件不再传递。
		payload = map[string]any{"next": env.Next}
	}

	return all, nil
}

// MoveApplicationStage 将候选人申请推进到指定阶段。
// 使用 PutQuery，因为 Moka 期望无请求体的 PUT，参数放在查询串中。
// 该 Moka 端点以 code=0 表示成功。
func (c *Client) MoveApplicationStage(ctx context.Context, applicationID int64, stageID int64) error {
	params := url.Values{}
	params.Set("applicationId", fmt.Sprintf("%d", applicationID))
	params.Set("stageId", fmt.Sprintf("%d", stageID))

	if err := c.PutQuery(ctx, moveApplicationStagePath, params); err != nil {
		return err
	}
	return nil
}

// InterviewInformationEntity 是 interview-information 接口返回的单条面试实体，
// 需求2 视频面试场景从中取 IntervieweeVideoURL 作为面试链接。
type InterviewInformationEntity struct {
	ID                  int64  `json:"id"`
	Round               int    `json:"round"`
	RoundName           string `json:"roundName"`
	StartTime           int64  `json:"startTime"`
	IntervieweeVideoURL string `json:"intervieweeVideoUrl"`
}

// InterviewInformation 是 interview-information 接口返回的单个 application 的面试信息。
type InterviewInformation struct {
	ApplicationID int64                        `json:"applicationId"`
	Entities      []InterviewInformationEntity `json:"entities"`
}

type interviewInformationEnvelope struct {
	Code    int                    `json:"code"`
	Msg     string                 `json:"msg"`
	Success bool                   `json:"success"`
	Data    []InterviewInformation `json:"data"`
}

// GetInterviewInformation 查询给定 application 的面试详情，用于需求2 视频面试场景
// 补齐 intervieweeVideoUrl。email 为组织管理员邮箱（Moka 接口必填）。
// 该接口 code=0 为成功（与 v3 端点一致）。applicationIDs 为空时直接返回空切片，不发请求。
func (c *Client) GetInterviewInformation(ctx context.Context, applicationIDs []int64, email string) ([]InterviewInformation, error) {
	if len(applicationIDs) == 0 {
		return nil, nil
	}
	body, err := json.Marshal(map[string]any{
		"applicationIds": applicationIDs,
		"email":          email,
	})
	if err != nil {
		return nil, gerror.Wrap(err, "moka-recruit: 序列化 interview-information 请求体失败")
	}

	logger.Debugf(ctx, "moka-recruit: GetInterviewInformation 请求参数 %s", string(body))

	raw, err := c.PostJSON(ctx, interviewInformationPath, body)
	if err != nil {
		return nil, err
	}

	// 打印原始返回值
	logger.Debugf(ctx, "moka-recruit: GetInterviewInformation 原始请求返回值 %s", string(raw))

	var env interviewInformationEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, gerror.Wrapf(err, "moka-recruit: 解析 interview-information 响应失败: %s", truncate(string(raw), 512))
	}
	if env.Code != 0 {
		return nil, gerror.Newf("moka-recruit: interview-information 接口返回 code=%d msg=%q", env.Code, env.Msg)
	}

	// 打印返回值
	logger.Debugf(ctx, "moka-recruit: GetInterviewInformation 格式化之后请求返回值 %+v", env.Data)

	return env.Data, nil
}

// HandleResult 是 get_handle_Result 接口返回的单条处理结果。
// 同一 applicationId 可能有多条（多个处理人分别 accept/reject）。
// RecommendedTime 为推荐时间（Unix 毫秒时间戳），accept 场景回填飞书「通过日期」列。
type HandleResult struct {
	Name          string `json:"name"`          // 候选人姓名
	ApplicationID int64  `json:"applicationId"` // 申请 ID
	CandidateID   int64  `json:"candidateId"`   // 候选人 ID
	Email         string `json:"email"`         // 处理人邮箱
	HandleResult  string `json:"handleResult"`  // 处理结果（accept/reject）
	// HandleTime 生产实测为 "2026-09-20 21:51:43" 形式的无时区日期字符串（文档标注为时间戳），
	// 故用 flexNumberString 容错解析，避免整体 Unmarshal 失败；时区解释由调用方负责。
	HandleTime      flexNumberString `json:"handleTime"`      // 处理时间（字符串日期，如 "2026-09-20 21:51:43"）
	StageID         int64            `json:"stageId"`         // 处理所在阶段 ID
	StageType       int              `json:"stageType"`       // 处理所在阶段类型
	RecommendedTime int64            `json:"recommendedTime"` // 推荐时间（Unix 毫秒时间戳）
}

type getHandleResultEnvelope struct {
	Code int            `json:"code"`
	Msg  string         `json:"msg"`
	Data []HandleResult `json:"data"`
}

// GetHandleResult 查询给定 application 列表的处理结果，用于取回 accept/reject、处理时间与推荐时间。
// applicationIDs 对应请求体 applicationIdList，为必填；为空时直接返回空切片，不发请求。
// stageIDs 对应请求体 stageIdList，是可选的阶段过滤：非空时透传，为空时不携带该键；
// 阶段过滤语义完全由 Moka 服务端解释，本方法不在本地按阶段过滤或合并结果。
// 该接口 code=0 为成功（与 GetInterviewInformation 一致）。
func (c *Client) GetHandleResult(ctx context.Context, applicationIDs, stageIDs []int64) ([]HandleResult, error) {
	if len(applicationIDs) == 0 {
		return nil, nil
	}
	payload := map[string]any{"applicationIdList": applicationIDs}
	if len(stageIDs) > 0 {
		payload["stageIdList"] = stageIDs
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, gerror.Wrap(err, "moka-recruit: 序列化 get_handle_Result 请求体失败")
	}

	logger.Debugf(ctx, "moka-recruit: GetHandleResult 请求参数 %s", string(body))

	raw, err := c.PostJSON(ctx, getHandleResultPath, body)
	if err != nil {
		return nil, err
	}

	// 打印原始返回值
	logger.Debugf(ctx, "moka-recruit: GetHandleResult 原始请求返回值 %s", string(raw))

	var env getHandleResultEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, gerror.Wrapf(err, "moka-recruit: 解析 get_handle_Result 响应失败: %s", truncate(string(raw), 512))
	}
	if env.Code != 0 {
		return nil, gerror.Newf("moka-recruit: get_handle_Result 接口返回 code=%d msg=%q", env.Code, env.Msg)
	}

	return env.Data, nil
}

// archiveName 容错解析 Moka `basicInfo.archiveReasons`：可能是字符串（文档标注类型），
// 也可能是含 name 字段的对象。两种形态都归一化为归档原因文本。
type archiveName string

// UnmarshalJSON 兼容字符串与 {"name": "..."} 对象两种归档原因形态。
func (a *archiveName) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*a = ""
		return nil
	}
	// 形态一：纯字符串。
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*a = archiveName(s)
		return nil
	}
	// 形态二：含 name 字段的对象。
	if trimmed[0] == '{' {
		var obj struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(data, &obj); err != nil {
			return err
		}
		*a = archiveName(obj.Name)
		return nil
	}
	// 其它形态（如数字/数组）忽略，归一化为空串，避免整体解析失败。
	*a = ""
	return nil
}

// flexNumberString 容错解析可能是数字（毫秒时间戳）或字符串（ISO 时间）的字段，
// 统一保存为原始字符串，交由调用方按需解释。
type flexNumberString string

// UnmarshalJSON 兼容 JSON number 与 string 两种时间表达。
func (f *flexNumberString) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*f = ""
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*f = flexNumberString(s)
		return nil
	}
	// 数字原样保留（毫秒时间戳）。
	*f = flexNumberString(trimmed)
	return nil
}

// String 返回时间字段的原始字符串表达。
func (f flexNumberString) String() string { return string(f) }

// interviewRounds 容错解析 ehrApplications 的 `interviewInfo` 字段：可能是 null、
// 单个面试轮次对象或面试轮次数组。归一化为切片，供调用方逐轮处理。
type interviewRounds []InterviewRound

// UnmarshalJSON 兼容 null、单对象与数组三种 interviewInfo 形态。
func (r *interviewRounds) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*r = nil
		return nil
	}
	// 形态一：数组。
	if trimmed[0] == '[' {
		var list []InterviewRound
		if err := json.Unmarshal(data, &list); err != nil {
			return err
		}
		*r = list
		return nil
	}
	// 形态二：单个对象。
	if trimmed[0] == '{' {
		var one InterviewRound
		if err := json.Unmarshal(data, &one); err != nil {
			return err
		}
		*r = []InterviewRound{one}
		return nil
	}
	// 其它形态忽略，归一化为 nil。
	*r = nil
	return nil
}
