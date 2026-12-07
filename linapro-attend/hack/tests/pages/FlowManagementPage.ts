// FlowManagementPage.ts：管理端「考勤管理 → 打卡流水」页面对象（插件本地 POM）。
//
// 目前覆盖进入页面与「按日期区间重拉」弹窗的打开；其余交互随 9.5 的 E2E 补充。
import type { Locator, Page } from '@host-tests/support/playwright';

import { expect } from '@host-tests/support/playwright';

import { workspacePath } from '../../../../../../hack/tests/fixtures/config';

import { ensureTenant } from '../support/attend-tenant';

/** 页面对象。 */
export class FlowManagementPage {
  readonly page: Page;

  constructor(page: Page) {
    this.page = page;
  }

  /**
   * 重拉弹窗里的日期区间选择器。
   * antd RangePicker 不把 data-testid 透传到 DOM，按弹窗标题限定后用组件类名定位。
   */
  get repullRange(): Locator {
    return this.page
      .locator('[role="dialog"]')
      .filter({ hasText: '按日期区间重拉' })
      .locator('.ant-picker-range');
  }

  /** 进入页面：先进入租户，再打开菜单路径，等重拉按钮出现。 */
  async goto() {
    await ensureTenant(this.page);
    await this.page.goto(workspacePath('/attend/flows'), { waitUntil: 'domcontentloaded' });
    await expect(this.page.getByTestId('attend-flow-repull-open')).toBeVisible();
  }

  /** 打开「按日期区间重拉」弹窗，等日期区间选择器出现。 */
  async openRepull() {
    await this.page.getByTestId('attend-flow-repull-open').click();
    await expect(this.repullRange).toBeVisible();
  }
}
