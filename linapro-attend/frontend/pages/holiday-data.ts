// holiday-data.ts 是「节假日日历」页的周期列表列、编辑页表格列与编辑页的行操作（本地增删、标记切换）。
import type { VxeGridProps } from "#/adapter/vxe-table";

import type { HolidayDay } from "./holiday-client";

/** 周期列表的列。 */
export function buildPeriodColumns(): NonNullable<VxeGridProps["columns"]> {
  return [
    { field: "name", title: "周期", width: 110 },
    { field: "range", title: "日期范围", minWidth: 200 },
    { field: "days", title: "例外天数", width: 100 },
    { field: "restDays", title: "休息", width: 80 },
    { field: "workDays", title: "补班", width: 80 },
    { field: "statutoryDays", title: "法定节假日", width: 110 },
    { field: "status", title: "状态", width: 100 },
    { title: "操作", width: 100, fixed: "right", slots: { default: "action" } },
  ];
}

/** 编辑页表格的列：三个 0/1 标记用表格内的复选展示，日期与备注可改。 */
export function buildDayColumns(editable: boolean): NonNullable<VxeGridProps["columns"]> {
  return [
    { field: "workDate", title: "日期", width: 120 },
    // 接口行只有 workDate，星期在前端按日期计算，不依赖接口字段。
    {
      field: "weekday",
      title: "星期",
      width: 80,
      formatter: ({ row }) => weekdayOf((row as HolidayDay).workDate),
    },
    { field: "isWork", title: "上班", width: 80, slots: { default: "isWork" } },
    {
      field: "isAttendance",
      title: "计入应出勤",
      width: 110,
      slots: { default: "isAttendance" },
    },
    {
      field: "isStatutoryHoliday",
      title: "法定节假日",
      width: 110,
      slots: { default: "isStatutoryHoliday" },
    },
    { field: "remark", title: "节日名 / 备注", minWidth: 180, slots: { default: "remark" } },
    { field: "saved", title: "状态", width: 90, slots: { default: "saved" } },
    ...(editable
      ? [{ title: "操作", width: 90, fixed: "right" as const, slots: { default: "action" } }]
      : []),
  ];
}

/** 星期几的中文名，用完整写法「星期X」（与 JS getDay 一致：0=星期日）。 */
const WEEKDAYS = ["星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"];

/** 把 YYYY-MM-DD 解析成本地 0 点；格式不对时返回 null。 */
export function parseDate(text: string): Date | null {
  const matched = /^(\d{4})-(\d{2})-(\d{2})$/.exec(text);
  if (!matched) {
    return null;
  }
  return new Date(
    Number(matched[1]),
    Number(matched[2]) - 1,
    Number(matched[3]),
  );
}

/** 格式化为 YYYY-MM-DD（本地日期）。 */
export function formatDate(value: Date): string {
  const year = value.getFullYear();
  const month = `${value.getMonth() + 1}`.padStart(2, "0");
  const day = `${value.getDate()}`.padStart(2, "0");
  return `${year}-${month}-${day}`;
}

/** 返回 YYYY-MM-DD 是星期几的中文名；格式不对时返回空串。 */
export function weekdayOf(text: string): string {
  const date = parseDate(text);
  return date ? WEEKDAYS[date.getDay()]! : "";
}

/**
 * 切换「上班」标记：补班日一定计入应出勤，取消上班时同时取消计入应出勤；
 * 法定节假日不能同时是上班日，打开上班时清掉法定节假日标记（与后端校验一致，前端先拦一道）。
 */
export function toggleWork(day: HolidayDay, value: boolean): HolidayDay {
  if (value) {
    return {
      ...day,
      isWork: 1,
      isAttendance: 1,
      isStatutoryHoliday: 0,
    };
  }
  return { ...day, isWork: 0, isAttendance: 0, isStatutoryHoliday: 0 };
}

/** 切换「法定节假日」标记：打开时同时取消上班并计入应出勤（带薪），关闭时取消计入应出勤。 */
export function toggleStatutory(day: HolidayDay, value: boolean): HolidayDay {
  if (value) {
    return {
      ...day,
      isWork: 0,
      isStatutoryHoliday: 1,
      isAttendance: 1,
    };
  }
  return { ...day, isStatutoryHoliday: 0, isAttendance: 0 };
}

/** 把编辑页的行按日期升序排好（新增行插到正确位置，保存前用）。 */
export function sortDays(days: HolidayDay[]): HolidayDay[] {
  return [...days].sort((left, right) =>
    left.workDate < right.workDate ? -1 : left.workDate > right.workDate ? 1 : 0,
  );
}

/** 判断日期是否在周期内（含两端，YYYY-MM-DD 可直接比较）。 */
export function withinPeriod(
  date: string,
  range: { endDate: string; startDate: string },
): boolean {
  return date >= range.startDate && date <= range.endDate;
}
