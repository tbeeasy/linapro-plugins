<script setup lang="ts">
// holiday-add-day-modal.vue：周期编辑页的「新增日期」弹窗（任务 7.5）。
//
// 只选日期、不选标记：新行默认是普通休息日，添加后在表格里勾选「上班」或「法定节假日」。
// 日期必须落在当前周期内且不能与已有行重复，由本弹窗先拦一道，后端再兜底校验。
import type { Dayjs } from "dayjs";

import type { HolidayPeriodDetail } from "../holiday-client";

import { computed, ref } from "vue";

import { useVbenModal } from "@vben/common-ui";

import { DatePicker, message } from "ant-design-vue";

import { withinPeriod } from "../holiday-data";

const emit = defineEmits<{ add: [date: string] }>();

const detail = ref<HolidayPeriodDetail | null>(null);
const existing = ref<Set<string>>(new Set());
const picked = ref<string>("");

// 确认回调必须在选项里用 onConfirm 绑定；模板上写 @confirm 不会被 useVbenModal 触发。
const [Modal, modalApi] = useVbenModal({
  onConfirm: handleConfirm,
  title: "新增日期",
  onOpenChange(isOpen) {
    if (isOpen) {
      picked.value = "";
    }
  },
});

// 只允许选周期内的日期：禁用其余日期，避免选中后再报错。
// ant-design-vue 4 的日期选择器传入的是 dayjs 对象（没有 getTime），按 YYYY-MM-DD 字符串比较，
// 与提交时的 withinPeriod 口径一致，也不涉及时区换算。
const disabledDate = computed(() => {
  const period = detail.value;
  if (!period) {
    return () => true;
  }
  return (current: Dayjs) => !withinPeriod(current.format("YYYY-MM-DD"), period);
});

function open(period: HolidayPeriodDetail, taken: Set<string>) {
  detail.value = period;
  existing.value = taken;
  modalApi.open();
}

function handleConfirm() {
  const period = detail.value;
  if (!picked.value || !period) {
    message.warning("请选择日期");
    return;
  }
  if (!withinPeriod(picked.value, period)) {
    message.warning("日期必须落在当前周期内");
    return;
  }
  if (existing.value.has(picked.value)) {
    message.warning(`${picked.value} 已经存在，请直接修改该行`);
    return;
  }
  emit("add", picked.value);
  modalApi.close();
}

defineExpose({ open });
</script>

<template>
  <Modal>
    <div class="flex flex-col gap-2" data-testid="attend-holiday-add-modal">
      <span class="text-sm">
        周期 {{ detail?.startDate }} 至 {{ detail?.endDate }}；新增行默认是休息日，添加后在表格里调整标记。
      </span>
      <DatePicker
        v-model:value="picked"
        :disabled-date="disabledDate"
        class="w-full"
        data-testid="attend-holiday-add-date"
        placeholder="选择日期"
        value-format="YYYY-MM-DD"
      />
    </div>
  </Modal>
</template>
