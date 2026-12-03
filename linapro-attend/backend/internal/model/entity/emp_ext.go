// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package entity

import (
	"time"
)

// EmpExt is the golang structure for table emp_ext.
type EmpExt struct {
	Id               int64      `json:"id"               orm:"id"                 description:""`
	TenantId         int        `json:"tenantId"         orm:"tenant_id"          description:""`
	EmpId            int64      `json:"empId"            orm:"emp_id"             description:"员工内部 EmpID"`
	CompanyEntity    string     `json:"companyEntity"    orm:"company_entity"     description:"公司主体"`
	Studio           string     `json:"studio"           orm:"studio"             description:"所属工作室"`
	AttendDept       string     `json:"attendDept"       orm:"attend_dept"        description:"考勤分析部门，仅用于本地报表分组"`
	IsGraduated      int        `json:"isGraduated"      orm:"is_graduated"       description:"是否已毕业/离职：0=否 1=是"`
	GraduatedAt      time.Time  `json:"graduatedAt"      orm:"graduated_at"       description:"毕业/离职日期"`
	TransferFromDept string     `json:"transferFromDept" orm:"transfer_from_dept" description:"调动前部门"`
	TransferToDept   string     `json:"transferToDept"   orm:"transfer_to_dept"   description:"调动后部门"`
	TransferAt       time.Time  `json:"transferAt"       orm:"transfer_at"        description:"调动日期"`
	Remark           string     `json:"remark"           orm:"remark"             description:"备注"`
	CreatedAt        *time.Time `json:"createdAt"        orm:"created_at"         description:""`
	UpdatedAt        *time.Time `json:"updatedAt"        orm:"updated_at"         description:""`
	DeletedAt        *time.Time `json:"deletedAt"        orm:"deleted_at"         description:""`
}
