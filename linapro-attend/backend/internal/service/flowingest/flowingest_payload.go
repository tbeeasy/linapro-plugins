// 本文件解析飞书事件回调请求体并校验事件来源。
//
// 全部是纯函数：不读库、不调飞书接口、不依赖时钟，便于按真实 payload 打桩测试。
// 字段名与飞书 schema 2.0 一致（见 docs/design/linapro-attend-verification-plan.md S4.5）：
// header 携带 event_id / token / event_type / app_id；event 按事件类型不同而不同，先保留原始 JSON，
// 验签通过后再按 header.event_type 解析：打卡流水事件的 event 是一条流水，员工入职事件
// （contact.user.created_v3）的 event.object 是通讯录 v3 的用户对象（open_id / user_id / employee_no / name）。
package flowingest

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"lina-plugin-linapro-attend/backend/internal/larkcfg"
)

// callbackTypeURLVerification 是飞书控制台验证回调地址时携带的请求类型。
const callbackTypeURLVerification = "url_verification"

// workDateLayout 是考勤日与入队标记使用的日期格式。
const workDateLayout = "2006-01-02"

// callbackPayload 是飞书事件回调的请求体。
//
// 同一结构承载两代格式：1.0 的 URL 校验请求只有 type / token / challenge，
// 2.0 的事件推送把 token 与 app_id 放在 header 里。
type callbackPayload struct {
	// Schema 是事件结构版本，事件推送为 2.0。
	Schema string `json:"schema"`
	// Type 为 url_verification 时表示这是 URL 校验请求。
	Type string `json:"type"`
	// Challenge 是 URL 校验要求原样回显的随机串。
	Challenge string `json:"challenge"`
	// Token 是 1.0 请求体里携带的 Verification Token。
	Token string `json:"token"`
	// Header 是 2.0 事件头部。
	Header eventHeader `json:"header"`
	// Event 是事件体原文，按 header.event_type 再解析。
	Event json.RawMessage `json:"event"`
}

// eventHeader 是事件头部（schema 2.0）：来源校验只读这里。
type eventHeader struct {
	// EventID 是事件 ID，仅用于排障，不参与去重（重推时不变）。
	EventID string `json:"event_id"`
	// Token 是该应用配置的 Verification Token，回调按它比对来源。
	Token string `json:"token"`
	// EventType 是事件类型，按它分发：打卡流水与员工入职两类，其余忽略。
	EventType string `json:"event_type"`
	// AppID 是推送该事件的飞书应用，用来定位应用配置。
	AppID string `json:"app_id"`
	// TenantKey 是飞书企业标识，仅用于排障。
	TenantKey string `json:"tenant_key"`
	// CreateTime 是事件生成时间，仅用于排障。
	CreateTime string `json:"create_time"`
}

// flowEvent 是打卡事件体，字段与飞书流水一一对应，只做搬运不做业务判断。
type flowEvent struct {
	// RecordID 是飞书流水唯一 ID，落库幂等键；补卡流水也是一条独立 record_id。
	RecordID string `json:"record_id"`
	// EmployeeID 是飞书 user_id，用于经 lark_identity 反查员工。
	EmployeeID string `json:"employee_id"`
	// EmployeeNo 是员工工号（Moka 口径）。
	EmployeeNo string `json:"employee_no"`
	// CheckTime 是打卡时间（秒级时间戳字符串）；补卡流水是被补的时间。
	CheckTime string `json:"check_time"`
	// Type 是流水类型：0=本人打卡，2=补卡。
	Type int `json:"type"`
	// IsField 表示是否外勤卡。
	IsField bool `json:"is_field"`
	// IsWifi 表示是否 Wi-Fi 打卡。
	IsWifi bool `json:"is_wifi"`
	// Ssid 是 Wi-Fi 名称。
	Ssid string `json:"ssid"`
	// Bssid 是 Wi-Fi 热点 MAC。
	Bssid string `json:"bssid"`
	// LocationName 是打卡地址文字，外勤卡唯一的定位依据。
	LocationName string `json:"location_name"`
	// Latitude 是纬度；外勤卡实测为 0。
	Latitude float64 `json:"latitude"`
	// Longitude 是经度；外勤卡实测为 0。
	Longitude float64 `json:"longitude"`
	// PhotoUrls 是打卡照片地址列表。
	PhotoUrls []string `json:"photo_urls"`
	// Comment 是打卡备注。
	Comment string `json:"comment"`
	// RiskResult 是飞书风险识别结果，空表示未识别。
	RiskResult string `json:"risk_result"`
}

// userCreatedEvent 是员工入职事件（contact.user.created_v3）的事件体。
type userCreatedEvent struct {
	// Object 是新建的通讯录用户，字段与 contact/v3/users 接口返回的用户对象一致。
	Object larkUser `json:"object"`
}

// larkUser 是入职事件里用到的用户字段。
type larkUser struct {
	// OpenID 是用户在推送应用下的 open_id，员工同步的必填入参。
	OpenID string `json:"open_id"`
	// UserID 是企业级 user_id；应用缺「获取用户 user ID」权限时为空。
	UserID string `json:"user_id"`
	// EmployeeNo 是工号；应用缺「获取用户雇佣信息」权限时为空。
	EmployeeNo string `json:"employee_no"`
	// Name 是姓名，只用于日志与告警。
	Name string `json:"name"`
}

// parsedCallback 是解析后的回调分类结果。
type parsedCallback struct {
	// urlVerification 表示这是 URL 校验请求，只回写 challenge。
	urlVerification bool
	// challenge 是 URL 校验要求原样回显的值。
	challenge string
	// header 是事件头部，来源校验与事件分发读它。
	header eventHeader
	// event 是事件体原文，验签通过后按事件类型解析。
	event json.RawMessage
}

// parseCallback 解析请求体并区分 URL 校验请求与事件推送。
//
// 这里只解析两类事件共用的外层结构，不检查事件体字段：事件体的必填项按类型在验签之后检查
// （打卡流水见 flowEvent，员工入职见 userCreated），避免对不处理的事件类型提要求。
func parseCallback(body []byte) (*parsedCallback, error) {
	if len(body) == 0 {
		return nil, bizerrNew("回调请求体为空", CodeInvalidCallback)
	}
	var payload callbackPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, bizerrWrap(err, CodeInvalidCallback)
	}
	if payload.Type == callbackTypeURLVerification {
		return &parsedCallback{urlVerification: true, challenge: payload.Challenge}, nil
	}
	return &parsedCallback{header: payload.Header, event: payload.Event}, nil
}

// flowEvent 把事件体解析为打卡流水。
//
// 打卡流水必须有 record_id：没有幂等键就无从去重，宁可返回失败让飞书重推，也不写半条数据。
func (p *parsedCallback) flowEvent() (*flowEvent, error) {
	var event flowEvent
	if err := unmarshalEvent(p.event, &event); err != nil {
		return nil, err
	}
	if event.RecordID == "" {
		return nil, bizerrNew("事件缺少 record_id", CodeInvalidCallback)
	}
	return &event, nil
}

// userCreated 把事件体解析为员工入职事件中的用户。
//
// 不在这里检查 open_id / user_id / 工号：缺失时由员工同步按「可重试 / 不可重试」分类并告警，
// 回调照常返回成功——飞书重推同一事件，字段也不会变。
func (p *parsedCallback) userCreated() (*larkUser, error) {
	var event userCreatedEvent
	if err := unmarshalEvent(p.event, &event); err != nil {
		return nil, err
	}
	return &event.Object, nil
}

// unmarshalEvent 解析事件体；事件体缺失或不是 JSON 对象时返回 CodeInvalidCallback。
func unmarshalEvent(raw json.RawMessage, target any) error {
	if len(raw) == 0 {
		return bizerrNew("事件缺少 event", CodeInvalidCallback)
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return bizerrWrap(err, CodeInvalidCallback)
	}
	return nil
}

// verify 校验事件来源，返回推送该事件的应用配置。
//
// 两道校验都必须通过：app_id 必须已配置（据此定位租户与 Token），
// header.token 必须等于该应用的 Verification Token。未配置 Verification Token 的应用按失败关闭处理，
// 不允许「没配 Token 就放行」。
func (p *parsedCallback) verify(apps map[string]larkcfg.App) (larkcfg.App, error) {
	app, ok := apps[p.header.AppID]
	if !ok {
		return larkcfg.App{}, bizerrNew("事件来源应用未配置："+p.header.AppID, CodeUnknownApp)
	}
	if app.VerificationToken == "" {
		return larkcfg.App{}, bizerrNew("应用未配置 Verification Token："+app.AppID, CodeTokenMismatch)
	}
	if p.header.Token != app.VerificationToken {
		return larkcfg.App{}, bizerrNew("事件 token 与该应用的 Verification Token 不一致："+app.AppID, CodeTokenMismatch)
	}
	return app, nil
}

// toRecord 把事件体转换为流水行，字段原样落列。
//
// check_time 直接取事件的 check_time：补卡流水（type=2）的 check_time 是被补的时间，
// 不得替换为事件到达时间，否则补卡会被记成补卡当天。
func (e *flowEvent) toRecord(appID string) (*flowRecord, error) {
	checkTime, err := parseCheckTime(e.CheckTime)
	if err != nil {
		return nil, err
	}
	return &flowRecord{
		AppID:        appID,
		RecordID:     e.RecordID,
		EmployeeNo:   e.EmployeeNo,
		LarkUserID:   e.EmployeeID,
		CheckTime:    checkTime,
		FlowType:     e.Type,
		IsField:      e.IsField,
		IsWifi:       e.IsWifi,
		Ssid:         e.Ssid,
		Bssid:        e.Bssid,
		LocationName: e.LocationName,
		Latitude:     e.Latitude,
		Longitude:    e.Longitude,
		PhotoUrls:    e.PhotoUrls,
		Comment:      e.Comment,
		RiskResult:   e.RiskResult,
	}, nil
}

// parseCheckTime 把飞书的秒级时间戳字符串解析为时间点。
func parseCheckTime(raw string) (time.Time, error) {
	seconds, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return time.Time{}, bizerrWrap(err, CodeInvalidCallback)
	}
	return time.Unix(seconds, 0), nil
}
