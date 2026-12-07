// attend-holiday.ts：节假日日历 E2E 的接口与数据准备（插件本地 support）。
//
// 复用管理端 E2E 会话的令牌与当前租户（不伪造身份），直接调插件接口做「保存前快照、用例结束还原」，
// 保证用例可重复运行且不留脏数据；页面断言仍全部走 UI。
import type { APIRequestContext, Page } from '@host-tests/support/playwright';

import { readFileSync } from 'node:fs';

import { request } from '@host-tests/support/playwright';

import { config, pluginApiPath } from '../../../../../../hack/tests/fixtures/config';

const pluginId = 'linapro-attend';

/** 插件管理端接口路径（走宿主 /x/<plugin-id>/api/v1 代理）。 */
export function attendApiPath(pathName: string) {
  return pluginApiPath(pluginId, pathName);
}

/** 周期明细里的一行。 */
export interface HolidayDayRow {
  isAttendance: number;
  isStatutoryHoliday: number;
  isWork: number;
  remark: string;
  saved: boolean;
  workDate: string;
}

/** 周期编辑页明细。 */
export interface HolidayPeriodDetail {
  days: HolidayDayRow[];
  endDate: string;
  name: string;
  startDate: string;
}

/**
 * newAdminApi 用 storageState 文件里的令牌与租户建立接口上下文。
 * 注意：globalSetup 写入的是平台视角令牌，租户由令牌本身决定；平台令牌带 X-Tenant-Code 会被拒绝（403）。
 * 页面切换租户后要与页面操作同一租户时，改用 newAdminApiFromPage。
 */
export async function newAdminApi(storageStatePath: string): Promise<APIRequestContext> {
  return newApiContext(
    readSession(JSON.parse(readFileSync(storageStatePath, 'utf8')) as StorageState),
  );
}

/**
 * newAdminApiFromPage 用当前页面会话的令牌与租户建立接口上下文。
 * 页面切换租户会重签令牌，新令牌只在浏览器里；globalSetup 写的 storageState 文件仍是平台视角，
 * 用它调接口会和页面操作不同的租户。所以页面进入租户后，必须从页面上下文取令牌。
 */
export async function newAdminApiFromPage(page: Page): Promise<APIRequestContext> {
  const session = readSession((await page.context().storageState()) as StorageState);
  // 必须在租户内：读不到当前租户时说明页面仍在平台视角，继续会让接口与页面操作不同租户的数据。
  if (!session.tenantCode) {
    throw new Error('页面未处于任何租户内，请先调用 ensureTenant');
  }
  return newApiContext(session);
}

/** newApiContext 按令牌与租户编码建立接口上下文。 */
async function newApiContext({
  token,
  tenantCode,
}: {
  tenantCode: string;
  token: string;
}): Promise<APIRequestContext> {
  const headers: Record<string, string> = { Authorization: `Bearer ${token}` };
  if (tenantCode) {
    headers['X-Tenant-Code'] = tenantCode;
  }
  return request.newContext({
    baseURL: config.backendBaseURL,
    extraHTTPHeaders: headers,
  });
}

/** StorageState 是 storageState 中本文件用到的部分。 */
interface StorageState {
  origins?: Array<{ localStorage?: Array<{ name: string; value: string }> }>;
}

/** readSession 从 storageState 解析 accessToken 与当前租户编码。 */
function readSession(state: StorageState): { tenantCode: string; token: string } {
  const entries = (state.origins ?? []).flatMap((origin) => origin.localStorage ?? []);
  let token = '';
  let tenantCode = '';
  for (const entry of entries) {
    // 代操作时宿主把原平台令牌另存在 impersonation-original-* 键下（裸 JWT），不能当成当前令牌。
    if (entry.name.includes('impersonation-original')) {
      continue;
    }
    if (!token) {
      // 优先取 JSON 值里的 accessToken 字段（access store 持久化结果），避免误取 refreshToken 等其他 JWT。
      try {
        const parsed = JSON.parse(entry.value) as { accessToken?: unknown };
        if (typeof parsed?.accessToken === 'string' && parsed.accessToken) {
          token = parsed.accessToken;
        }
      } catch {
        // 值不是 JSON 时忽略。
      }
    }
    if (!tenantCode && entry.name.includes('tenant-state')) {
      try {
        const parsed = JSON.parse(entry.value) as {
          currentTenant?: { code?: string };
        };
        tenantCode = parsed.currentTenant?.code ?? '';
      } catch {
        // 值不是 JSON 时忽略该条目。
      }
    }
  }
  if (!token) {
    throw new Error('管理端 storageState 中未找到 accessToken（请确认 globalSetup 已完成登录）');
  }
  return { token, tenantCode };
}

/** openPeriod 读取周期明细（已保存行 + 预填）。 */
export async function openPeriod(
  api: APIRequestContext,
  name: string,
): Promise<HolidayPeriodDetail> {
  const response = await api.get(attendApiPath(`holidays/periods/${encodeURIComponent(name)}`));
  if (!response.ok()) {
    throw new Error(`读取周期 ${name} 失败：HTTP ${response.status()} ${await response.text()}`);
  }
  return ((await response.json()) as { data: HolidayPeriodDetail }).data;
}

/** savePeriod 整周期覆盖保存（用例结束时还原快照用）。 */
export async function savePeriod(
  api: APIRequestContext,
  name: string,
  days: Array<Omit<HolidayDayRow, 'saved'>>,
): Promise<void> {
  const response = await api.put(attendApiPath(`holidays/periods/${encodeURIComponent(name)}`), {
    data: { days },
  });
  if (!response.ok()) {
    throw new Error(`保存周期 ${name} 失败：HTTP ${response.status()} ${await response.text()}`);
  }
}

/** snapshot 取某周期已保存的行，供用例结束时原样写回。 */
export function snapshotRows(detail: HolidayPeriodDetail): Array<Omit<HolidayDayRow, 'saved'>> {
  return detail.days
    .filter((day) => day.saved)
    .map(({ isAttendance, isStatutoryHoliday, isWork, remark, workDate }) => ({
      isAttendance,
      isStatutoryHoliday,
      isWork,
      remark,
      workDate,
    }));
}

/** 当前考勤周期名（按服务端今天计算），用作编辑对象，避免写死年份。 */
export async function currentPeriodName(api: APIRequestContext): Promise<string> {
  const response = await api.get(attendApiPath('periods/current'));
  if (!response.ok()) {
    throw new Error(`读取当前周期失败：HTTP ${response.status()} ${await response.text()}`);
  }
  const body = (await response.json()) as { data: { name: string } };
  return body.data.name;
}
