// flow-data.ts 是「打卡流水」页的查询表单、表格列与日期工具，以及重拉弹窗用到的区间判断。
import type { VbenFormSchema } from "#/adapter/form";
import type { VxeGridProps } from "#/adapter/vxe-table";

import { formatTimestamp } from "#/utils/time";

/** 流水查询默认看最近 7 天（含今天）；后端单次最多 31 天。 */
const DEFAULT_QUERY_DAYS = 7;

const DAY_MS = 24 * 60 * 60 * 1000;

/** 格式化为 YYYY-MM-DD（本地日期），避免依赖 dayjs 的隐式时区行为。 */
export function formatDate(value: Date): string {
  const year = value.getFullYear();
  const month = `${value.getMonth() + 1}`.padStart(2, "0");
  const day = `${value.getDate()}`.padStart(2, "0");
  return `${year}-${month}-${day}`;
}

/** 把 YYYY-MM-DD 解析成本地 0 点；格式不对时返回 null。 */
function parseDate(text: string): Date | null {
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

/** 区间含两端的天数；任一端不合法时返回 0。 */
export function countDays(from: string, to: string): number {
  const start = parseDate(from);
  const end = parseDate(to);
  if (!start || !end) {
    return 0;
  }
  return Math.round((end.getTime() - start.getTime()) / DAY_MS) + 1;
}

/** 区间是否全部落在周期内（含两端）。YYYY-MM-DD 可以直接按字符串比较。 */
export function withinPeriod(
  from: string,
  to: string,
  period: { endDate: string; startDate: string },
): boolean {
  return from >= period.startDate && to <= period.endDate;
}

/** 把日期范围组件的值拆成后端字段。 */
export function splitDateRange(range: unknown): {
  dateFrom?: string;
  dateTo?: string;
} {
  if (!Array.isArray(range) || range.length < 2 || !range[0] || !range[1]) {
    return {};
  }
  return { dateFrom: range[0] as string, dateTo: range[1] as string };
}

/** 默认查询范围：最近 7 天（含今天）。 */
function defaultQueryRange(): [string, string] {
  const end = new Date();
  const begin = new Date(end.getTime() - (DEFAULT_QUERY_DAYS - 1) * DAY_MS);
  return [formatDate(begin), formatDate(end)];
}

/** 查询表单 schema。 */
export function buildQuerySchema(): VbenFormSchema[] {
  return [
    {
      component: "RangePicker",
      fieldName: "dateRange",
      label: "打卡日期",
      defaultValue: defaultQueryRange(),
      componentProps: {
        allowClear: false,
        valueFormat: "YYYY-MM-DD",
      },
    },
    {
      component: "Input",
      fieldName: "employeeNo",
      label: "工号",
    },
  ];
}

/** 员工展示：姓名(工号)，目录里查不到时回退 EmpID。 */
export function formatEmployee(row: {
  empId: number;
  employeeName: string;
  employeeNo: string;
}): string {
  const name = row.employeeName?.trim();
  const no = row.employeeNo?.trim();
  if (name && no) {
    return `${name}(${no})`;
  }
  return name || no || `EmpID ${row.empId}`;
}

/** 表格列定义。 */
export function buildColumns(): VxeGridProps["columns"] {
  return [
    {
      field: "checkTime",
      title: "打卡时间",
      formatter: ({ cellValue }) => formatTimestamp(cellValue),
      minWidth: 170,
    },
    {
      field: "employee",
      title: "员工",
      minWidth: 150,
      slots: { default: ({ row }) => formatEmployee(row) },
    },
    {
      field: "flowType",
      title: "类型",
      formatter: ({ cellValue }) => (cellValue === 2 ? "补卡" : "本人打卡"),
      minWidth: 90,
    },
    {
      field: "isField",
      title: "外勤",
      formatter: ({ cellValue }) => (cellValue === 1 ? "是" : "否"),
      minWidth: 70,
    },
    {
      field: "locationName",
      title: "打卡地点",
      minWidth: 260,
      showOverflow: "tooltip",
    },
    {
      field: "comment",
      title: "备注",
      minWidth: 140,
      showOverflow: "tooltip",
    },
    {
      field: "createdAt",
      title: "入库时间",
      formatter: ({ cellValue }) => formatTimestamp(cellValue),
      minWidth: 170,
    },
    {
      field: "recordId",
      title: "飞书流水 ID",
      minWidth: 200,
      showOverflow: "tooltip",
    },
  ];
}
