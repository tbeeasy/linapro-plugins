<script lang="ts">
// 管理端「考勤管理 → 打卡流水」页面（任务 9.5）。plugin.yaml 菜单 path=/attend/flows 指向本页；
// pluginPageMeta.routePath 必须与菜单 path 完全一致，由 page-registry 匹配渲染。
export const pluginPageMeta = {
  routePath: "/attend/flows",
  title: "打卡流水",
};
</script>

<script setup lang="ts">
import { useAccess } from "@vben/access";
import { Page, useVbenModal } from "@vben/common-ui";

import { useVbenVxeGrid } from "#/adapter/vxe-table";

import { listFlows } from "./flow-client";
import { buildColumns, buildQuerySchema, splitDateRange } from "./flow-data";
import FlowRepullModal from "./flow-repull-modal.vue";

// 「按日期区间重拉」单独受按钮权限控制：只有列表权限的角色看不到入口。
const repullAccessCode = "linapro-attend:flow:repull";
const { hasAccessByCodes } = useAccess();

const [RepullModal, repullModalApi] = useVbenModal({
  connectedComponent: FlowRepullModal,
});

/**
 * 流水是飞书原始数据的只读副本：页面没有新增、编辑、删除入口。
 * 打卡日期区间必填（后端单次最多 31 天），缺省最近 7 天在 schema 里给出。
 */
const [Grid, gridApi] = useVbenVxeGrid({
  formOptions: {
    schema: buildQuerySchema(),
    commonConfig: {
      labelWidth: 80,
      componentProps: { allowClear: true },
    },
    wrapperClass: "grid-cols-1 md:grid-cols-2 lg:grid-cols-3",
  },
  gridOptions: {
    columns: buildColumns(),
    height: "auto",
    keepSource: true,
    pagerConfig: {},
    // 后端固定按打卡时间倒序，不接受排序参数，因此不开启列排序。
    proxyConfig: {
      ajax: {
        query: async ({ page }: any, formValues: Record<string, any> = {}) => {
          const { dateFrom, dateTo } = splitDateRange(formValues.dateRange);
          const employeeNo =
            typeof formValues.employeeNo === "string"
              ? formValues.employeeNo.trim()
              : "";
          return await listFlows({
            pageNum: page.currentPage,
            pageSize: page.pageSize,
            dateFrom: dateFrom ?? "",
            dateTo: dateTo ?? "",
            ...(employeeNo ? { employeeNo } : {}),
          });
        },
      },
    },
    rowConfig: {
      keyField: "id",
    },
    id: "linapro-attend-flow-index",
  },
});

function handleRepull() {
  repullModalApi.open();
}

async function handleRepullDone() {
  await gridApi.query();
}
</script>

<template>
  <Page :auto-content-height="true">
    <Grid table-title="打卡流水">
      <template #toolbar-tools>
        <a-button
          v-if="hasAccessByCodes([repullAccessCode])"
          data-testid="attend-flow-repull-open"
          type="primary"
          @click="handleRepull"
        >
          按日期区间重拉
        </a-button>
      </template>
    </Grid>

    <RepullModal @done="handleRepullDone" />
  </Page>
</template>
