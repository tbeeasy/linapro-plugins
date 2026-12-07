import { expect, test } from '../../../../../../hack/tests/fixtures/auth';

import { HolidayCalendarPage } from '../pages/HolidayCalendarPage';
import type { HolidayDayRow } from '../support/attend-holiday';
import {
  currentPeriodName,
  newAdminApiFromPage,
  openPeriod,
  savePeriod,
  snapshotRows,
} from '../support/attend-holiday';

// TC-2 节假日日历编辑页的行规则与未保存保护：
//   - 「上班」与「法定节假日」互斥：勾选一个会清掉另一个，补班自动计入应出勤；
//   - 有未保存修改时点「返回」弹确认，选「继续编辑」留在编辑页、选「放弃修改」返回且改动不落库；
//   - 删掉一行「预填待保存」的周六日同样算未保存修改（不能因为改的都是预填行而漏掉确认）。
// 用例开始前通过接口快照当前周期的已保存行，结束前原样写回。
test.describe('TC-2 日历编辑页行规则与未保存保护', () => {
  test('TC-2a: 上班与法定节假日互斥、未保存返回确认', async ({ adminPage }) => {
    const page = new HolidayCalendarPage(adminPage);
    // 先进入租户，再从页面取令牌：接口快照、读回、还原与页面操作必须是同一租户。
    await page.goto();
    const api = await newAdminApiFromPage(adminPage);
    const period = await currentPeriodName(api);
    const snapshot = snapshotRows(await openPeriod(api, period));
    // 目标行取第一个「预填待保存」的周六日：周期首日不一定是例外日期，表格里可能没有这一行。
    const target = (await openPeriod(api, period)).days.find((day) => !day.saved)?.workDate ?? '';
    test.skip(!target, '当前周期没有预填待保存的行，跳过');

    try {
      await page.goto();
      await page.openPeriod(period);

      // 法定节假日：取消上班、计入应出勤带薪。
      await page.toggleStatutory(target, true);
      const row = page.dayRow(target);
      const checkboxes = row.locator('.ant-checkbox-input');
      await expect(checkboxes.nth(0)).not.toBeChecked();
      await expect(checkboxes.nth(1)).toBeChecked();
      await expect(checkboxes.nth(2)).toBeChecked();

      // 再勾选上班：清掉法定节假日，补班计入应出勤。
      await page.toggleWork(target, true);
      await expect(checkboxes.nth(0)).toBeChecked();
      await expect(checkboxes.nth(1)).toBeChecked();
      await expect(checkboxes.nth(2)).not.toBeChecked();

      // 有未保存修改：返回弹确认，选「继续编辑」留在编辑页。
      await page.clickBack();
      const dialog = page.discardDialog;
      await expect(dialog).toContainText('放弃未保存的修改？');
      await dialog.getByRole('button', { name: /继续编辑/u }).click();
      await expect(page.editor).toBeVisible();
      await expect(page.dayRow(target).locator('.ant-checkbox-input').nth(0)).toBeChecked();

      // 选「放弃修改」返回列表，且改动没有落库。
      await page.back({ confirmed: true });
      const stored = await openPeriod(api, period);
      const storedRow = stored.days.find((day) => day.workDate === target);
      expect(storedRow?.isWork ?? 0).toBe(
        snapshot.find((day) => day.workDate === target)?.isWork ?? 0,
      );
      expect(storedRow?.isStatutoryHoliday ?? 0).toBe(
        snapshot.find((day) => day.workDate === target)?.isStatutoryHoliday ?? 0,
      );
    } finally {
      await savePeriod(api, period, snapshot);
    }
  });

  test('TC-2b: 删除预填行也算未保存修改', async ({ adminPage }) => {
    const page = new HolidayCalendarPage(adminPage);
    // 先进入租户，再从页面取令牌：接口快照、读回、还原与页面操作必须是同一租户。
    await page.goto();
    const api = await newAdminApiFromPage(adminPage);
    const period = await currentPeriodName(api);
    const snapshot = snapshotRows(await openPeriod(api, period));
    // 找一个「预填待保存」的周六日：删掉它不会被识别的正是这一类行。
    const prefilled = (await openPeriod(api, period)).days.find((day) => !day.saved);

    try {
      await page.goto();
      await page.openPeriod(period);
      if (!prefilled) {
        // 整个周期的周六日都已保存时无法构造预填行，本用例跳过（不属于产品缺陷）。
        test.skip(true, '当前周期没有预填待保存的行，跳过');
        return;
      }
      const date = prefilled.workDate;
      await expect(page.dayRow(date)).toContainText('预填待保存');

      await page.removeDay(date);

      // 只删了预填行、没有改任何已保存行：点返回仍必须弹确认。
      await page.clickBack();
      await expect(page.discardDialog).toContainText('放弃未保存的修改？');
      await page.discardDialog.getByRole('button', { name: /继续编辑/u }).click();
      await expect(page.editor).toBeVisible();
      await expect(page.dayRow(date)).toHaveCount(0);

      // 选「放弃修改」返回列表，且库里没有任何变化。
      await page.clickBack();
      await expect(page.discardDialog).toContainText('放弃未保存的修改？');
      await page.discardDialog.getByRole('button', { name: /放弃修改/u }).click();
      await expect(page.editor).toBeHidden();
      const stored = await openPeriod(api, period);
      expect(rowSignatures({ days: stored.days.filter((day) => day.saved) })).toEqual(
        rowSignatures({ days: snapshot }),
      );
    } finally {
      await savePeriod(api, period, snapshot);
    }
  });

  // 2026-12-07 修复新增日期弹窗（disabledDate 改按 dayjs、确认回调改为 onConfirm）后补充的异常路径：
  // 已存在的日期与周期外的日期都不能被加进表格，弹窗保持打开并给出提示。
  test('TC-2c: 新增日期拒绝已存在与周期外的日期', async ({ adminPage }) => {
    const page = new HolidayCalendarPage(adminPage);
    // 先进入租户，再从页面取令牌：接口快照、读回、还原与页面操作必须是同一租户。
    await page.goto();
    const api = await newAdminApiFromPage(adminPage);
    const period = await currentPeriodName(api);
    const detail = await openPeriod(api, period);
    const snapshot = snapshotRows(detail);
    // 已存在的日期：取明细第一行（已保存或预填的行都在表格里）。
    const existingDate = detail.days[0]?.workDate ?? '';
    // 周期外的日期：周期首日的前一天。
    const before = new Date(`${detail.startDate}T00:00:00`);
    before.setDate(before.getDate() - 1);
    const pad = (value: number) => `${value}`.padStart(2, '0');
    const outsideDate = `${before.getFullYear()}-${pad(before.getMonth() + 1)}-${pad(before.getDate())}`;
    test.skip(!existingDate, '当前周期明细为空，无法构造已存在的日期，跳过');

    try {
      await page.openPeriod(period);
      const rows = page.editor.locator('tbody tr');
      const rowCount = await rows.count();

      // 已存在的日期：提示已存在，弹窗不关闭，表格不新增行。
      await page.openAddDay();
      await page.fillAddDay(existingDate);
      await page.confirmAddDay();
      await expect(page.page.locator('.ant-message')).toContainText(`${existingDate} 已经存在`);
      await expect(page.addDayModal).toBeVisible();
      await page.cancelAddDay();
      await expect(rows).toHaveCount(rowCount);

      // 周期外的日期：选择器不接受被禁用的日期，确认时提示请选择日期，弹窗不关闭，表格不新增行。
      await page.openAddDay();
      await page.fillAddDay(outsideDate);
      await page.confirmAddDay();
      await expect(page.page.locator('.ant-message')).toContainText('请选择日期');
      await expect(page.addDayModal).toBeVisible();
      await page.cancelAddDay();
      await expect(rows).toHaveCount(rowCount);
      await expect(page.dayRow(outsideDate)).toHaveCount(0);

      // 两次都没有改动：库里的已保存行与快照一致。
      const stored = await openPeriod(api, period);
      expect(rowSignatures({ days: stored.days.filter((day) => day.saved) })).toEqual(
        rowSignatures({ days: snapshot }),
      );
    } finally {
      await savePeriod(api, period, snapshot);
    }
  });
});

// rowSignatures 把周期明细投影成可比较的行签名（忽略 saved 这种展示字段）。
function rowSignatures(detail: { days: Array<Omit<HolidayDayRow, 'saved'>> }) {
  return detail.days.map((day) => [
    day.workDate,
    day.isWork,
    day.isAttendance,
    day.isStatutoryHoliday,
    day.remark,
  ]);
}
