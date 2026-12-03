// flow-client.ts 封装管理端「考勤管理 → 打卡流水」的接口调用：流水列表、按日期区间重拉、当前考勤周期。
import { pluginApiPath, requestClient } from "#/api/request";

const pluginID = "linapro-attend";

/** 重拉区间天数上限（含两端），与后端 daytask.RepullMaxDays 一致。 */
export const REPULL_MAX_DAYS = 31;

/** 一次最多指定的工号数，与后端 daytask.RepullMaxEmployees 一致。 */
export const REPULL_MAX_EMPLOYEES = 200;

/**
 * 重拉同步执行：先同步镜像、再按 50 人一批补拉流水与重算，飞书接口失败还会按 30 秒间隔重试，
 * 人数多时可能要几分钟，默认 10 秒超时不够用。
 */
const REPULL_TIMEOUT_MS = 10 * 60 * 1000;

function attendApi(pathName: string) {
  return pluginApiPath(pluginID, pathName);
}

/** 一条打卡流水。 */
export interface FlowItem {
  id: number;
  recordId: string;
  appId: string;
  empId: number;
  employeeNo: string;
  employeeName: string;
  /** 实际打卡时间（Unix 毫秒）；补卡为被补的时间。 */
  checkTime: number;
  /** 0=本人打卡 2=补卡 */
  flowType: number;
  /** 0=否 1=外勤 */
  isField: number;
  isWifi: number;
  ssid: string;
  locationName: string;
  comment: string;
  /** 本地入库时间（Unix 毫秒）。 */
  createdAt: number;
}

export interface FlowListParams {
  pageNum?: number;
  pageSize?: number;
  /** YYYY-MM-DD */
  dateFrom: string;
  /** YYYY-MM-DD */
  dateTo: string;
  employeeNo?: string;
}

export async function listFlows(params: FlowListParams) {
  return await requestClient.get<{ list: FlowItem[]; total: number }>(
    attendApi("flows"),
    { params },
  );
}

/** 当前考勤周期（date-only 字段均为 YYYY-MM-DD）。 */
export interface CurrentPeriod {
  name: string;
  startDate: string;
  endDate: string;
  /** 服务端的今天：重拉区间终点不能晚于它。 */
  today: string;
}

export async function getCurrentPeriod() {
  return await requestClient.get<CurrentPeriod>(attendApi("periods/current"));
}

export interface RepullParams {
  dateFrom: string;
  dateTo: string;
  /** 为空表示本租户全体需打卡成员。 */
  employeeNos: string[];
  forceRefreshSnapshot: boolean;
}

export interface RepullResult {
  dateFrom: string;
  dateTo: string;
  forceRefreshSnapshot: boolean;
  mirrorFailedApps: string[];
  members: number;
  fetchedFlows: number;
  insertedFlows: number;
  rewritten: number;
  unchanged: number;
  skipped: number;
  missingPast: number;
  prebuilt: number;
  attributed: number;
  notFoundEmployeeNos: string[];
  failures: { appId: string; reason: string }[];
}

export async function repullFlows(params: RepullParams) {
  return await requestClient.post<RepullResult>(
    attendApi("flows/repulls"),
    params,
    { timeout: REPULL_TIMEOUT_MS },
  );
}
