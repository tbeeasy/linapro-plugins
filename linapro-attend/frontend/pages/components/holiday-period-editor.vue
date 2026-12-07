<script setup lang="ts">
// holiday-period-editor.vue：周期编辑页（任务 7.5，design D7）。
//
// 打开时取「已保存的日期 + 预填的周六日」；表格里可切换上班 / 计入应出勤 / 法定节假日、
// 改备注、删除行、新增周期内的任意日期。保存时以整张表整周期覆盖（后端单事务插入/更新/删除）。
// 「与飞书排班一致性校验」只展示差异，不改任何数据。
import type { HolidayDay, HolidayMismatch, HolidayPeriod, HolidayPeriodDetail } from "../holiday-client";

import { computed, onMounted, ref } from "vue";

import { useAccess } from "@vben/access";

import { useVbenVxeGrid } from "#/adapter/vxe-table";

import {
  Button,
  Checkbox,
  Input,
  message,
  Modal,
  Popconfirm,
  Table,
} from "ant-design-vue";

import { checkHolidayPeriod, getHolidayPeriod, saveHolidayPeriod } from "../holiday-client";
import {
  buildDayColumns,
  sortDays,
  toggleStatutory,
  toggleWork,
  weekdayOf,
} from "../holiday-data";
import HolidayAddDayModal from "./holiday-add-day-modal.vue";

const props = defineProps<{ period: HolidayPeriod }>();
const emit = defineEmits<{ back: [] }>();

const queryAccessCode = "linapro-attend:holiday:query";
const editAccessCode = "linapro-attend:holiday:edit";
const { hasAccessByCodes } = useAccess();
const canEdit = computed(() => hasAccessByCodes([editAccessCode]));

const detail = ref<HolidayPeriodDetail | null>(null);
// rows 是编辑态的全部行；保存时按它整周期覆盖。
const rows = ref<HolidayDay[]>([]);
// baseline 是打开（或最近一次保存成功）时的整表快照，用来判断有没有未保存的修改。
// 必须连预填行一起存：删掉一行「预填待保存」的周六日同样是未保存的修改。
const baseline = ref<HolidayDay[]>([]);
const saving = ref(false);
const addModalRef = ref<InstanceType<typeof HolidayAddDayModal> | null>(null);

// sameRows 逐行逐字段比较两张表：日期集合、行数或任一标记 / 备注不同都算有修改。
// saved 只影响展示（已保存 / 预填待保存），不参与比较。
function sameRows(left: HolidayDay[], right: HolidayDay[]): boolean {
  if (left.length !== right.length) {
    return false;
  }
  const rightByDate = new Map(right.map((day) => [day.workDate, day]));
  return left.every((day) => {
    const target = rightByDate.get(day.workDate);
    return (
      target !== undefined &&
      day.isWork === target.isWork &&
      day.isAttendance === target.isAttendance &&
      day.isStatutoryHoliday === target.isStatutoryHoliday &&
      day.remark === target.remark
    );
  });
}

const dirty = computed(() => !sameRows(rows.value, baseline.value));

const [Grid, gridApi] = useVbenVxeGrid({
  gridOptions: {
    columns: buildDayColumns(true),
    height: "auto",
    keepSource: true,
    pagerConfig: { enabled: false },
    proxyConfig: {
      ajax: {
        // 适配器按 response.result = 'items' 取行，返回字段必须叫 items。
        query: async () => ({ items: rows.value, total: rows.value.length }),
      },
    },
    rowConfig: { keyField: "workDate" },
    id: "linapro-attend-holiday-days",
  },
});

async function reload() {
  // 首次加载接口返回前表格是空的：显式打开表格 loading，避免把「还没加载」看成「没有例外日期」。
  gridApi.setLoading(true);
  try {
    const result = await getHolidayPeriod(props.period.name);
    detail.value = result;
    rows.value = sortDays(result.days.map((day) => ({ ...day })));
    // 快照与编辑态各存一份副本：之后的改动静默落在 rows 上，不能改到 baseline。
    baseline.value = sortDays(result.days.map((day) => ({ ...day })));
    await gridApi.query();
  } finally {
    gridApi.setLoading(false);
  }
}

// 表格行是 rows 里的原始对象：改动直接落回 rows，保存时整体提交。
function updateRow(row: HolidayDay, patch: Partial<HolidayDay>) {
  Object.assign(row, patch);
  rows.value = [...rows.value];
}

function handleToggleWork(row: HolidayDay, event: { target: { checked: boolean } }) {
  Object.assign(row, toggleWork(row, event.target.checked));
  rows.value = [...rows.value];
}

function handleToggleStatutory(row: HolidayDay, event: { target: { checked: boolean } }) {
  Object.assign(row, toggleStatutory(row, event.target.checked));
  rows.value = [...rows.value];
}

function handleToggleAttendance(row: HolidayDay, event: { target: { checked: boolean } }) {
  // 补班与法定节假日都强制计入应出勤，这里只允许在休息日上手动切换（一期不参与计算）。
  if (row.isWork === 1) {
    return;
  }
  updateRow(row, { isAttendance: event.target.checked ? 1 : 0 });
}

function handleRemove(row: HolidayDay) {
  rows.value = rows.value.filter((item) => item.workDate !== row.workDate);
  gridApi.query();
}

function handleAdd(date: string) {
  rows.value = sortDays([
    ...rows.value,
    {
      workDate: date,
      isWork: 0,
      isAttendance: 0,
      isStatutoryHoliday: 0,
      remark: "",
      saved: false,
    },
  ]);
  gridApi.query();
}

function openAddModal() {
  if (!detail.value) {
    return;
  }
  const taken = new Set(rows.value.map((day) => day.workDate));
  addModalRef.value?.open(detail.value, taken);
}

async function handleSave() {
  saving.value = true;
  try {
    const result = await saveHolidayPeriod(props.period.name, rows.value);
    message.success(
      `已保存：新增 ${result.inserted}、更新 ${result.updated}、删除 ${result.deleted}`,
    );
    // 保存后重新打开，让整行状态（saved、规范化后的备注）与库一致。
    await reload();
  } finally {
    saving.value = false;
  }
}

function confirmBack() {
  if (!dirty.value) {
    emit("back");
    return;
  }
  Modal.confirm({
    title: "放弃未保存的修改？",
    content: "本页对日历的修改还没有保存，返回后这些修改会丢失。",
    okText: "放弃修改",
    cancelText: "继续编辑",
    onOk() {
      emit("back");
    },
  });
}

// ---- 一致性校验 ----

const checking = ref(false);
const checkResult = ref<{
  checkedDays: number;
  restButWork: HolidayMismatch[];
  workButRest: HolidayMismatch[];
} | null>(null);
const checkVisible = ref(false);

async function handleCheck() {
  checking.value = true;
  try {
    const result = await checkHolidayPeriod(props.period.name);
    checkResult.value = {
      checkedDays: result.checkedDays,
      workButRest: result.workButRest,
      restButWork: result.restButWork,
    };
    checkVisible.value = true;
  } finally {
    checking.value = false;
  }
}

const mismatchColumns = [
  { dataIndex: "workDate", key: "workDate", title: "日期", width: 120 },
  { dataIndex: "remark", key: "remark", title: "日历备注", width: 120 },
  { dataIndex: "shiftMembers", key: "shiftMembers", title: "排班上班人数", width: 120 },
  { dataIndex: "restMembers", key: "restMembers", title: "排班休息人数", width: 120 },
];

onMounted(reload);
</script>

<template>
  <div class="flex h-full flex-col gap-3" data-testid="attend-holiday-editor">
    <div class="flex flex-wrap items-center gap-3">
      <Button data-testid="attend-holiday-back" @click="confirmBack">返回</Button>
      <span class="text-base font-medium">
        周期 {{ period.name }}（{{ detail?.startDate ?? period.startDate }} 至
        {{ detail?.endDate ?? period.endDate }}）
      </span>
      <span class="text-muted-foreground text-sm">共 {{ rows.length }} 行</span>
      <div class="ml-auto flex items-center gap-2">
        <Button
          v-if="hasAccessByCodes([queryAccessCode])"
          :loading="checking"
          data-testid="attend-holiday-check"
          @click="handleCheck"
        >
          与飞书排班核对
        </Button>
        <template v-if="canEdit">
          <Button data-testid="attend-holiday-add" @click="openAddModal">新增日期</Button>
          <Button
            :loading="saving"
            data-testid="attend-holiday-save"
            type="primary"
            @click="handleSave"
          >
            保存
          </Button>
        </template>
      </div>
    </div>
    <div class="text-muted-foreground text-xs">
      只保存例外日期：周六日、法定节假日与调休补班。保存会以本页整周期覆盖，删掉的行保存后不再作为例外。
    </div>
    <Grid table-title="周期明细">
      <template #isWork="{ row }">
        <Checkbox
          :checked="row.isWork === 1"
          :disabled="!canEdit"
          @change="handleToggleWork(row, $event)"
        />
      </template>
      <template #isAttendance="{ row }">
        <Checkbox
          :checked="row.isAttendance === 1"
          :disabled="!canEdit || row.isWork === 1"
          @change="handleToggleAttendance(row, $event)"
        />
      </template>
      <template #isStatutoryHoliday="{ row }">
        <Checkbox
          :checked="row.isStatutoryHoliday === 1"
          :disabled="!canEdit"
          @change="handleToggleStatutory(row, $event)"
        />
      </template>
      <template #remark="{ row }">
        <Input
          :disabled="!canEdit"
          :maxlength="255"
          :value="row.remark"
          placeholder="节日名或备注"
          size="small"
          @update:value="(value: string) => updateRow(row, { remark: value })"
        />
      </template>
      <template #saved="{ row }">
        <span :class="row.saved ? 'text-green-600' : 'text-orange-500'">
          {{ row.saved ? "已保存" : "预填待保存" }}
        </span>
      </template>
      <template #action="{ row }">
        <Popconfirm
          :title="`删除 ${row.workDate}（${weekdayOf(row.workDate)}）？保存后该日期不再作为例外`"
          ok-text="删除"
          cancel-text="取消"
          @confirm="handleRemove(row)"
        >
          <Button danger size="small" type="link">删除</Button>
        </Popconfirm>
      </template>
    </Grid>

    <HolidayAddDayModal ref="addModalRef" @add="handleAdd" />

    <Modal v-model:open="checkVisible" title="日历与飞书排班核对" width="720px">
      <div v-if="checkResult" class="flex flex-col gap-4" data-testid="attend-holiday-check-result">
        <div class="text-sm">
          已核对 {{ checkResult.checkedDays }} 天（只统计固定班制考勤组成员的飞书排班；排班制与尚无每日记录的日期不参与）。
          核对只提示，不会修改日历或排班。
        </div>
        <div>
          <div class="mb-1 font-medium">日历是上班日、飞书排班有人休息</div>
          <Table
            v-if="checkResult.workButRest.length > 0"
            :columns="mismatchColumns"
            :data-source="checkResult.workButRest"
            :pagination="false"
            row-key="workDate"
            size="small"
          />
          <div v-else class="text-muted-foreground text-sm">无</div>
        </div>
        <div>
          <div class="mb-1 font-medium">日历是休息日、飞书排班有人有班次</div>
          <Table
            v-if="checkResult.restButWork.length > 0"
            :columns="mismatchColumns"
            :data-source="checkResult.restButWork"
            :pagination="false"
            row-key="workDate"
            size="small"
          />
          <div v-else class="text-muted-foreground text-sm">无</div>
        </div>
      </div>
    </Modal>
  </div>
</template>
