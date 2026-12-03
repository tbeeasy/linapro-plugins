// 本文件是打卡流水表的写入实现与测试替换点。
//
// 写入语义（design D3）：以飞书 record_id 为幂等键走 INSERT ... ON CONFLICT DO NOTHING，
// 重复推送不产生新行、也不改写已有流水内容——重推时 content 可能带更新的字段，但流水是既成事实，
// 归属与判定都按首次落库的内容算，后到的重推不能改动它。
//
// 唯一例外是员工回填（design D3「emp_id=0 的补救」）：首次落库时身份未解析（emp_id=0），
// 重推时已能解析，则只把 emp_id / tenant_id 补上；已有员工的行一律不动，重推多少次结果都一样。
//
// 落库必须用 DO 对象表达写入内容，禁止 g.Map（见 .agents/rules/backend-go.md）。
package flowingest

import (
	"context"
	"strings"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/model/do"
)

// flowRecord 是一条待落库的打卡流水。字段与流水表列一一对应，不携带原始 JSON。
type flowRecord struct {
	// TenantID 是由身份映射推出的租户；未解析时为 0。
	TenantID int
	// AppID 是推送该流水的飞书应用 app_id。
	AppID string
	// RecordID 是飞书流水唯一 ID，落库幂等键。
	RecordID string
	// EmpID 是员工内部 EmpID；未解析时为 0。
	EmpID int64
	// EmployeeNo 是员工工号（事件内携带）。
	EmployeeNo string
	// LarkUserID 是飞书 user_id 原值；EmpID 未解析时供重推回填与对账前回填重新解析，也随标记交给 worker 调 user_tasks。
	LarkUserID string
	// CheckTime 是实际打卡时间；补卡流水保留被补的时间。
	CheckTime time.Time
	// FlowType 是流水类型：0=本人打卡 2=补卡。
	FlowType int
	// IsField 表示是否外勤卡。
	IsField bool
	// IsWifi 表示是否 Wi-Fi 打卡。
	IsWifi bool
	// Ssid 是 Wi-Fi 名称。
	Ssid string
	// Bssid 是 Wi-Fi 热点 MAC。
	Bssid string
	// LocationName 是打卡地址文字。
	LocationName string
	// Latitude 是纬度。
	Latitude float64
	// Longitude 是经度。
	Longitude float64
	// PhotoUrls 是打卡照片地址列表，落库时以逗号拼接。
	PhotoUrls []string
	// Comment 是打卡备注。
	Comment string
	// RiskResult 是飞书风险识别结果。
	RiskResult string
	// EventID 是事件 ID，仅用于排障，不参与去重。
	EventID string
}

// saveResult 是一次幂等写入的结果。
type saveResult struct {
	// Inserted 为 true 表示写入了新行；false 表示该 record_id 已存在（重复推送）。
	Inserted bool
	// Backfilled 为 true 表示已存在的行原先 emp_id=0，本次补上了员工与租户。
	Backfilled bool
}

// flowStore 写入打卡流水，测试以替身注入。
type flowStore interface {
	// Save 按 record_id 幂等写入一条流水。
	//
	// record_id 已存在时不改写流水内容；仅当已有行 emp_id=0 且本次 flow.EmpID>0 时回填
	// emp_id / tenant_id（Backfilled=true）。返回错误表示写入失败，调用方必须让回调返回失败，
	// 由飞书重推补足。
	Save(ctx context.Context, flow *flowRecord) (saveResult, error)
}

// flowStoreDAO 是 flowStore 的数据库实现。
type flowStoreDAO struct{}

// Save 以 INSERT ... ON CONFLICT DO NOTHING 写入一条流水，必要时回填员工。
//
// 回填用一条带 `emp_id = 0` 条件的 UPDATE 完成，只在「重复推送且本次解析到员工」时执行，
// 正常路径仍只有一条 INSERT。不用 ON CONFLICT DO UPDATE ... WHERE：那是 PostgreSQL 方言，
// 规则要求通用语法（见 .agents/rules/backend-go.md）。
// created_at / updated_at 由 GoFrame 与库默认值维护，这里不显式赋值。
func (flowStoreDAO) Save(ctx context.Context, flow *flowRecord) (saveResult, error) {
	result, err := dao.Flow.Ctx(ctx).Data(flowToDO(flow)).InsertIgnore()
	if err != nil {
		return saveResult{}, gerror.Wrapf(err, "写入打卡流水失败（record_id=%s）", flow.RecordID)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return saveResult{}, gerror.Wrapf(err, "读取打卡流水写入结果失败（record_id=%s）", flow.RecordID)
	}
	if affected > 0 {
		return saveResult{Inserted: true}, nil
	}
	if flow.EmpID <= 0 {
		return saveResult{}, nil
	}
	backfilled, err := backfillEmployee(ctx, flow)
	if err != nil {
		return saveResult{}, err
	}
	return saveResult{Backfilled: backfilled}, nil
}

// backfillEmployee 把已存在且 emp_id=0 的流水补上员工与租户；已有员工的行不动。
func backfillEmployee(ctx context.Context, flow *flowRecord) (bool, error) {
	cols := dao.Flow.Columns()
	result, err := dao.Flow.Ctx(ctx).
		Data(&do.Flow{EmpId: flow.EmpID, TenantId: flow.TenantID}).
		Where(do.Flow{RecordId: flow.RecordID}).
		Where(cols.EmpId, 0).
		Update()
	if err != nil {
		return false, gerror.Wrapf(err, "回填打卡流水员工失败（record_id=%s）", flow.RecordID)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, gerror.Wrapf(err, "读取打卡流水回填结果失败（record_id=%s）", flow.RecordID)
	}
	return affected > 0, nil
}

// flowToDO 把流水行转换为 DO 对象。
func flowToDO(flow *flowRecord) *do.Flow {
	var (
		fieldFlag   = 0
		wifiFlag    = 0
		checkTime   = flow.CheckTime
		photoURLStr = strings.Join(flow.PhotoUrls, ",")
	)
	if flow.IsField {
		fieldFlag = 1
	}
	if flow.IsWifi {
		wifiFlag = 1
	}
	return &do.Flow{
		TenantId:     flow.TenantID,
		AppId:        flow.AppID,
		RecordId:     flow.RecordID,
		EmpId:        flow.EmpID,
		EmployeeNo:   flow.EmployeeNo,
		LarkUserId:   flow.LarkUserID,
		CheckTime:    &checkTime,
		FlowType:     flow.FlowType,
		IsField:      fieldFlag,
		IsWifi:       wifiFlag,
		Ssid:         flow.Ssid,
		Bssid:        flow.Bssid,
		LocationName: flow.LocationName,
		Latitude:     flow.Latitude,
		Longitude:    flow.Longitude,
		PhotoUrls:    photoURLStr,
		Comment:      flow.Comment,
		RiskResult:   flow.RiskResult,
		EventId:      flow.EventID,
	}
}
