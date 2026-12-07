<script lang="ts">
// 管理端「考勤管理 → 节假日日历」入口（任务 7.5）。plugin.yaml 菜单 path=/attend/holidays；
// pluginPageMeta.routePath 必须与菜单 path 完全一致，由 page-registry 匹配渲染。
export const pluginPageMeta = {
  routePath: "/attend/holidays",
  title: "节假日日历",
};
</script>

<script setup lang="ts">
// 单挂载点内切换「周期列表 / 周期编辑页」两个视图（不提供逐日期单独打开的入口）：
//   - 列表一行一个周期（12 行/年），点「编辑」进入该周期的编辑页；
//   - 编辑页按日期增删改明细，保存时整周期覆盖；
//   - 编辑页可发起「与飞书排班一致性校验」，只提示不修改。
import type { HolidayPeriod } from "./holiday-client";

import { onMounted, ref } from "vue";

import { useAccess } from "@vben/access";
import { Page } from "@vben/common-ui";

import { useVbenVxeGrid } from "#/adapter/vxe-table";

import { Button, Select } from "ant-design-vue";

import { listHolidayPeriods } from "./holiday-client";
import { buildPeriodColumns } from "./holiday-data";
import HolidayPeriodEditor from "./components/holiday-period-editor.vue";

const queryAccessCode = "linapro-attend:holiday:query";
const { hasAccessByCodes } = useAccess();

// 年份选项：当年往前 5 年、往后 1 年，覆盖补录历史周期与次年节假日安排。
const currentYear = new Date().getFullYear();
const YEAR_OPTIONS = Array.from({ length: 7 }, (_, index) => {
  const value = currentYear - 5 + index;
  return { label: `${value} 年`, value };
});
const year = ref(currentYear);

// 编辑视图状态：editing 非空时渲染周期编辑页。
const editing = ref<HolidayPeriod | null>(null);

interface PeriodRow extends HolidayPeriod {
  range: string;
  status: string;
}

const [Grid, gridApi] = useVbenVxeGrid({
  gridOptions: {
    columns: buildPeriodColumns(),
    height: "auto",
    keepSource: true,
    pagerConfig: { enabled: false },
    proxyConfig: {
      ajax: {
        query: async () => {
          const { list } = await listHolidayPeriods(year.value);
          // 适配器按 response.result = 'items' 取行，返回字段必须叫 items。
          return {
            items: list.map((item): PeriodRow => ({
              ...item,
              range: `${item.startDate} ~ ${item.endDate}`,
              status: item.days > 0 ? "已配置" : "未配置",
            })),
            total: list.length,
          };
        },
      },
    },
    rowConfig: { keyField: "name" },
    id: "linapro-attend-holiday-index",
  },
});

async function handleYearChange(value: unknown) {
  year.value = Number(value);
  await gridApi.query();
}

function handleEdit(row: PeriodRow) {
  editing.value = row;
}

// 从编辑页返回：刷新列表计数，让刚保存的周期显示新的例外天数。
async function handleBack() {
  editing.value = null;
  await gridApi.query();
}

onMounted(async () => {
  await gridApi.query();
});
</script>

<template>
  <Page :auto-content-height="true">
    <HolidayPeriodEditor
      v-if="editing"
      :period="editing"
      @back="handleBack"
    />
    <Grid v-else table-title="节假日日历">
      <template #toolbar-tools>
        <div class="flex items-center gap-2">
          <span class="text-sm">年份</span>
          <Select
            :options="YEAR_OPTIONS"
            :value="year"
            class="w-28"
            data-testid="attend-holiday-year"
            @change="handleYearChange"
          />
        </div>
      </template>
      <template #action="{ row }">
        <Button
          v-if="hasAccessByCodes([queryAccessCode])"
          data-testid="attend-holiday-edit"
          type="link"
          @click="handleEdit(row)"
        >
          编辑
        </Button>
        <span v-else>—</span>
      </template>
    </Grid>
  </Page>
</template>
