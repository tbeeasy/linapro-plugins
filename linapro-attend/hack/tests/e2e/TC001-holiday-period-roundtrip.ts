import { expect, test } from '../../../../../../hack/tests/fixtures/auth';

import { HolidayCalendarPage } from '../pages/HolidayCalendarPage';
import {
  currentPeriodName,
  newAdminApiFromPage,
  openPeriod,
  savePeriod,
  snapshotRows,
} from '../support/attend-holiday';

// TC-1 节假日日历：周期列表 → 打开周期编辑页 → 预填周六日 → 修改 / 删除 / 新增 → 整周期保存 → 重新打开一致 → 与排班核对。
//
// 断言落在业务结果：未配置的周期按周六日预填且标记为「预填待保存」；保存后接口读回的行与页面一致、
// 重复打开不重复插入；删掉的日期保存后不再作为例外、新增的任意日期以已保存行出现；
// 一致性核对弹窗展示已核对天数（只提示、不改数据）。
// 用例开始前通过接口快照当前周期的已保存行，结束前原样写回，可重复运行、不污染其它用例。
test.describe('TC-1 节假日日历周期编辑', () => {
  test('TC-1a: 周期列表、预填、整周期保存与重新打开一致', async ({ adminPage }) => {
    const page = new HolidayCalendarPage(adminPage);
    // 先进入租户，再从页面取令牌：接口快照、读回、还原与页面操作必须是同一租户。
    await page.goto();
    const api = await newAdminApiFromPage(adminPage);
    const period = await currentPeriodName(api);
    const original = snapshotRows(await openPeriod(api, period));
    // 编辑日取接口返回的第一个「预填待保存」行（只有周六日会预填，不能直接拿周期首日）；
    // 新增日取周期内第一个不在明细里的日期，保证新增的确实是新日期。
    const detail = await openPeriod(api, period);
    const pad = (value: number) => `${value}`.padStart(2, '0');
    const format = (date: Date) =>
      `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`;
    const existing = new Set(detail.days.map((day) => day.workDate));
    const editDay = detail.days.find((day) => !day.saved)?.workDate ?? '';
    let addDay = '';
    for (
      let cursor = new Date(`${detail.startDate}T00:00:00`);
      format(cursor) <= detail.endDate;
      cursor = new Date(cursor.getTime() + 86400000)
    ) {
      if (!existing.has(format(cursor))) {
        addDay = format(cursor);
        break;
      }
    }
    // 整个周期的周六日都已保存时构造不出预填行，本用例跳过（不属于产品缺陷）。
    test.skip(!editDay || !addDay, '当前周期没有预填待保存的行或可新增的日期，跳过');

    try {
      await page.goto();

      // 周期列表：12 行一年，含当前周期与状态列。
      await expect(page.page.locator('tbody tr')).toHaveCount(12);
      await expect(page.periodRow(period).getByTestId('attend-holiday-edit')).toBeVisible();

      await page.openPeriod(period);
      const prefilled = page.dayRow(editDay);
      await expect(prefilled).toContainText('预填待保存');
      // 2026-12-07 FB-1 / FB-3：星期列按日期计算、用完整写法显示，预填行一定是星期六或星期日；
      // 预填行的备注默认留空。
      const weekday = ['星期日', '星期一', '星期二', '星期三', '星期四', '星期五', '星期六'][
        new Date(`${editDay}T00:00:00`).getDay()
      ];
      await expect(prefilled).toContainText(weekday!);
      await expect(prefilled.locator('input[placeholder="节日名或备注"]')).toHaveValue('');

      // 修改锚点日：标成法定节假日 + 备注；删除锚点的次日（若存在预填行）；新增锚点前两天。
      await page.toggleStatutory(editDay, true);
      await page.fillRemark(editDay, `E2E 节日 ${period}`);
      await page.addDay(addDay);
      await expect(page.dayRow(addDay)).toContainText('预填待保存');

      await page.save();

      // 页面与库一致：接口读回的行按日期包含锚点日（法定节假日）与新增日。
      const saved = await openPeriod(api, period);
      const byDate = new Map(saved.days.map((day) => [day.workDate, day]));
      expect(byDate.get(editDay)).toMatchObject({
        isAttendance: 1,
        isStatutoryHoliday: 1,
        isWork: 0,
        saved: true,
      });
      expect(byDate.get(editDay)?.remark).toBe(`E2E 节日 ${period}`);
      expect(byDate.get(addDay)?.saved).toBe(true);

      // 重复打开：全部为已保存，不重复出现锚点日。
      await page.back();
      await page.openPeriod(period);
      const rows = page.editor.locator('tbody tr');
      const anchorRows = page.editor.locator('tbody tr').filter({ hasText: editDay });
      await expect(anchorRows).toHaveCount(1);
      await expect(anchorRows).toContainText('已保存');
      await expect(rows.first()).toBeVisible();

      // 删除新增日并保存：该日期不再作为例外存在。
      await page.removeDay(addDay);
      await page.save();
      const afterDelete = await openPeriod(api, period);
      expect(afterDelete.days.some((day) => day.workDate === addDay)).toBe(false);

      // 一致性核对：只展示已核对天数与两类差异，不改日历。
      const check = await page.check();
      await expect(check).toContainText('已核对');
      await expect(check).toContainText('日历是上班日、飞书排班有人休息');
      await expect(check).toContainText('日历是休息日、飞书排班有人有班次');
      const unchanged = await openPeriod(api, period);
      expect(unchanged.days.map((day) => day.workDate)).toEqual(
        afterDelete.days.map((day) => day.workDate),
      );
    } finally {
      await savePeriod(api, period, original);
    }
  });
});
