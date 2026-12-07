// HolidayCalendarPage.ts：管理端「考勤管理 → 节假日日历」页面对象（插件本地 POM）。
//
// 覆盖周期列表（年份选择、编辑入口）与周期编辑页（表格行、三个标记的勾选、备注、新增、删除、保存、
// 返回时的未保存确认、一致性校验弹窗）的全部交互。定位优先使用页面上的 data-testid。
import type { Locator, Page } from '@host-tests/support/playwright';

import { expect } from '@host-tests/support/playwright';

import { workspacePath } from '../../../../../../hack/tests/fixtures/config';

import { ensureTenant } from '../support/attend-tenant';

const menuPattern = /考勤管理|节假日日历/u;

/** 页面对象。 */
export class HolidayCalendarPage {
  readonly page: Page;

  constructor(page: Page) {
    this.page = page;
  }

  /** 左侧菜单（含插件菜单）所在的侧栏。 */
  get sidebarMenu(): Locator {
    return this.page.locator('aside').filter({ has: this.page.locator('ul[role="menu"]') }).first();
  }

  /** 周期编辑页根节点。 */
  get editor(): Locator {
    return this.page.getByTestId('attend-holiday-editor');
  }

  /** 进入页面：直接打开菜单路径，并等周期列表渲染完成。 */
  async goto() {
    // 插件菜单只在租户内生效：管理端会话默认停在平台视角，平台视角下没有插件菜单，
    // 直接打开菜单路径会得到 404 页。所以每次都先确认处在某个租户里。
    await this.ensureTenant();
    await this.page.goto(workspacePath('/attend/holidays'), { waitUntil: 'domcontentloaded' });
    await expect(this.sidebarMenu.getByText(menuPattern).first()).toBeVisible();
    await expect(this.page.getByTestId('attend-holiday-year')).toBeVisible();
  }

  /** 进入租户：共用步骤见 support/attend-tenant.ts。 */
  private async ensureTenant() {
    await ensureTenant(this.page);
  }

  /** 周期列表的一行（按首列的周期名精确定位）。 */
  periodRow(name: string): Locator {
    return this.page.locator('tr').filter({
      has: this.page.locator('td').first().getByText(name, { exact: true }),
    }).first();
  }

  /** 点某周期的「编辑」进入编辑页，并等表格出现该周期标题。 */
  async openPeriod(name: string) {
    await this.periodRow(name).getByTestId('attend-holiday-edit').click();
    await expect(this.editor).toBeVisible();
    await expect(this.editor).toContainText(`周期 ${name}`);
  }

  /** 编辑页某一行（按日期定位）。 */
  dayRow(workDate: string): Locator {
    return this.editor.locator('tr', { hasText: workDate }).first();
  }

  /** 勾选 / 取消某行的「上班」。 */
  async toggleWork(workDate: string, checked: boolean) {
    await this.setCheckbox(this.dayRow(workDate), 0, checked);
  }

  /** 勾选 / 取消某行的「计入应出勤」。 */
  async toggleAttendance(workDate: string, checked: boolean) {
    await this.setCheckbox(this.dayRow(workDate), 1, checked);
  }

  /** 勾选 / 取消某行的「法定节假日」。 */
  async toggleStatutory(workDate: string, checked: boolean) {
    await this.setCheckbox(this.dayRow(workDate), 2, checked);
  }

  /** 改某行的备注。 */
  async fillRemark(workDate: string, remark: string) {
    const input = this.dayRow(workDate).locator('input[placeholder="节日名或备注"]');
    await input.fill(remark);
  }

  /** 删除某行（Popconfirm 确认）。 */
  async removeDay(workDate: string) {
    await this.dayRow(workDate).getByRole('button', { name: /删除/u }).click();
    await this.page.locator('.ant-popover:visible').locator('.ant-btn-primary').click();
  }

  /** 「新增日期」弹窗的内容区。 */
  get addDayModal(): Locator {
    return this.page.getByTestId('attend-holiday-add-modal');
  }

  // 弹窗用的是 useVbenModal（不是 antd Modal，没有 .ant-modal-footer）：按宿主页面对象的通用写法，
  // 在包含本弹窗内容的 dialog 里找「确认」「取消」按钮。
  private get addDayDialog(): Locator {
    return this.page.locator('[role="dialog"]').filter({ has: this.addDayModal });
  }

  /** 打开「新增日期」弹窗。 */
  async openAddDay() {
    await this.editor.getByTestId('attend-holiday-add').click();
    await expect(this.addDayModal).toBeVisible();
  }

  /** 在弹窗的日期框输入日期并回车；被禁用的日期（周期外）不会被选择器接受。 */
  async fillAddDay(workDate: string) {
    // antd 日期选择器的输入框未打开时是 readonly，必须先点击进入输入态再填写。
    const input = this.addDayModal.locator('input');
    await input.click();
    await input.fill(workDate);
    await input.press('Enter');
  }

  /** 点弹窗的「确认」（不断言弹窗关闭，异常路径下弹窗应保持打开）。 */
  async confirmAddDay() {
    await this.addDayDialog.getByRole('button', { name: /确\s*认/u }).click();
  }

  /** 点弹窗的「取消」并等弹窗关闭。 */
  async cancelAddDay() {
    await this.addDayDialog.getByRole('button', { name: /取\s*消/u }).click();
    await expect(this.addDayModal).toBeHidden();
  }

  /** 新增日期：打开弹窗、选日期、确认，并等弹窗关闭。 */
  async addDay(workDate: string) {
    await this.openAddDay();
    await this.fillAddDay(workDate);
    await this.confirmAddDay();
    await expect(this.addDayModal).toBeHidden();
  }

  /** 点「保存」，等保存成功的提示。 */
  async save() {
    await this.editor.getByTestId('attend-holiday-save').click();
    await expect(this.page.locator('.ant-message')).toContainText('已保存');
  }

  /** 点「与飞书排班核对」，返回弹窗内容。 */
  async check(): Promise<Locator> {
    await this.editor.getByTestId('attend-holiday-check').click();
    const result = this.page.getByTestId('attend-holiday-check-result');
    await expect(result).toBeVisible();
    return result;
  }

  /** 未保存修改的确认弹窗。 */
  get discardDialog(): Locator {
    return this.page.locator('.ant-modal-confirm:visible');
  }

  /** 点「返回」但不处理可能弹出的确认框，由调用方决定点「继续编辑」还是「放弃修改」。 */
  async clickBack() {
    await this.editor.getByTestId('attend-holiday-back').click();
  }

  /** 返回周期列表；有未保存修改时返回会弹确认，confirmed 控制是否点「放弃修改」。 */
  async back(options: { confirmed?: boolean } = {}) {
    await this.clickBack();
    if (options.confirmed) {
      await expect(this.discardDialog).toContainText('放弃未保存的修改？');
      await this.discardDialog.getByRole('button', { name: /放弃修改/u }).click();
    }
    await expect(this.editor).toBeHidden();
  }

  // setCheckbox 按列序号切换行内第 index 个复选框。
  private async setCheckbox(row: Locator, index: number, checked: boolean) {
    const box = row.locator('.ant-checkbox-input').nth(index);
    await (checked ? box.check() : box.uncheck());
  }
}
