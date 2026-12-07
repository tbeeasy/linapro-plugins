// attend-tenant.ts：考勤插件 E2E 进入租户的共用步骤（插件本地 support）。
//
// 日历等管理端数据按租户隔离，用例必须先确认处在某个租户里，页面操作与接口读写才是同一份数据。
// 判断依据是宿主租户状态源 localStorage['linapro:tenant-state'] 的 currentTenant，而不是切换器的
// DOM 状态：租户列表加载过程中下拉框可能短暂出现选中项，按 DOM 判断会误认为已在租户内。
import type { Page } from '@host-tests/support/playwright';

import { expect } from '@host-tests/support/playwright';

import { workspacePath } from '../../../../../../hack/tests/fixtures/config';

/** tenantState 读取宿主持久化的租户状态；读取或解析失败时返回空对象。 */
async function tenantState(page: Page): Promise<{ code: string; tenants: number }> {
  return page.evaluate(() => {
    try {
      const parsed = JSON.parse(localStorage.getItem('linapro:tenant-state') || '{}') as {
        currentTenant?: { code?: string };
        tenants?: unknown[];
      };
      return { code: parsed.currentTenant?.code ?? '', tenants: parsed.tenants?.length ?? 0 };
    } catch {
      return { code: '', tenants: 0 };
    }
  });
}

/** ensureTenant 确保页面处在某个租户内：已在租户内直接返回，否则经切换器进入第一个可选租户。 */
export async function ensureTenant(page: Page) {
  await page.goto(workspacePath('/dashboard/analytics'), { waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId('tenant-switcher')).toBeVisible();
  // 先等租户列表加载完成，再判断当前租户，避免在加载过程中做出判断。
  await expect.poll(async () => (await tenantState(page)).tenants, { timeout: 15000 }).toBeGreaterThan(0);
  if ((await tenantState(page)).code) {
    return;
  }
  await page.getByTestId('tenant-switcher-select').click();
  const option = page.locator('.ant-select-dropdown:visible .ant-select-item-option').first();
  await expect(option).toBeVisible();
  await option.click();
  // 切换租户会重签令牌并刷新路由：等租户状态落定后再返回。
  await expect.poll(async () => (await tenantState(page)).code, { timeout: 15000 }).not.toBe('');
}
