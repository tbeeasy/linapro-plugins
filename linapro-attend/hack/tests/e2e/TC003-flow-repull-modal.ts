import { expect, test } from '../../../../../../hack/tests/fixtures/auth';

import { FlowManagementPage } from '../pages/FlowManagementPage';

// TC-3 打卡流水「按日期区间重拉」弹窗。
//
// 2026-12-07 FB-2：弹窗的表单规则曾以普通对象传给 Form.useForm，useForm 内部对规则 watch，
// 打开弹窗即在控制台告警 Invalid watch source。本用例打开弹窗并等默认日期区间加载完成，
// 断言日期区间已填入默认值（弹窗完成初始化）且全程没有该告警。
test.describe('TC-3 打卡流水重拉弹窗', () => {
  test('TC-3a: 打开重拉弹窗完成初始化且无 Invalid watch source 告警', async ({ adminPage }) => {
    const page = new FlowManagementPage(adminPage);
    const warnings: string[] = [];
    adminPage.on('console', (message) => {
      if (message.text().includes('Invalid watch source')) {
        warnings.push(message.text());
      }
    });

    await page.goto();
    await page.openRepull();

    // 默认区间是昨天至今天：两个输入框都有 YYYY-MM-DD 值，说明当前周期已加载、表单已赋值。
    const inputs = page.repullRange.locator('input');
    await expect(inputs.nth(0)).toHaveValue(/^\d{4}-\d{2}-\d{2}$/u);
    await expect(inputs.nth(1)).toHaveValue(/^\d{4}-\d{2}-\d{2}$/u);

    expect(warnings).toEqual([]);
  });
});
