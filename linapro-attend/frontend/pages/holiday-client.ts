// holiday-client.ts 封装管理端「考勤管理 → 节假日日历」的接口调用：周期列表、周期明细、整周期保存、一致性校验。
import { pluginApiPath, requestClient } from "#/api/request";

const pluginID = "linapro-attend";

function attendApi(pathName: string) {
  return pluginApiPath(pluginID, pathName);
}

/** 日历里的一天（date-only 字段为 YYYY-MM-DD）。 */
export interface HolidayDay {
  workDate: string;
  /** 0=休息 1=上班（调休补班） */
  isWork: number;
  /** 0=否 1=是（法定节假日带薪为 1，普通周末为 0） */
  isAttendance: number;
  /** 0=否 1=是 */
  isStatutoryHoliday: number;
  remark: string;
  /** true=已保存 false=按周六日预填、尚未保存 */
  saved: boolean;
}

/** 周期列表的一行。 */
export interface HolidayPeriod {
  name: string;
  startDate: string;
  endDate: string;
  days: number;
  restDays: number;
  workDays: number;
  statutoryDays: number;
}

/** 周期编辑页明细。 */
export interface HolidayPeriodDetail {
  name: string;
  startDate: string;
  endDate: string;
  days: HolidayDay[];
}

/** 一致性校验里的一个不一致日期。 */
export interface HolidayMismatch {
  workDate: string;
  inCalendar: boolean;
  remark: string;
  shiftMembers: number;
  restMembers: number;
}

/** 一致性校验结果。 */
export interface HolidayCheckResult {
  name: string;
  startDate: string;
  endDate: string;
  checkedDays: number;
  workButRest: HolidayMismatch[];
  restButWork: HolidayMismatch[];
}

/** 保存结果。 */
export interface HolidaySaveResult {
  inserted: number;
  updated: number;
  deleted: number;
}

/** 按年列出 12 个考勤周期。 */
export async function listHolidayPeriods(year: number) {
  return await requestClient.get<{ list: HolidayPeriod[] }>(
    attendApi("holidays/periods"),
    { params: { year } },
  );
}

/** 打开周期编辑页：已保存的日期 + 预填的周六日。 */
export async function getHolidayPeriod(name: string) {
  return await requestClient.get<HolidayPeriodDetail>(
    attendApi(`holidays/periods/${encodeURIComponent(name)}`),
  );
}

/** 整周期覆盖保存；提交空列表表示清空该周期。 */
export async function saveHolidayPeriod(
  name: string,
  days: HolidayDay[],
) {
  return await requestClient.put<HolidaySaveResult>(
    attendApi(`holidays/periods/${encodeURIComponent(name)}`),
    {
      days: days.map((day) => ({
        workDate: day.workDate,
        isWork: day.isWork,
        isAttendance: day.isAttendance,
        isStatutoryHoliday: day.isStatutoryHoliday,
        remark: day.remark,
      })),
    },
  );
}

/** 日历与飞书排班的一致性校验（只读）。 */
export async function checkHolidayPeriod(name: string) {
  return await requestClient.get<HolidayCheckResult>(
    attendApi(`holidays/periods/${encodeURIComponent(name)}/checks`),
  );
}
