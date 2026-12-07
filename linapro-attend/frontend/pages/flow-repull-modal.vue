<script setup lang="ts">
// flow-repull-modal.vue：管理端「按日期区间重拉」弹窗（design D22「手动重拉」，任务 8.4d / 9.5）。
//
// 交互约定：
// - 日期区间不能晚于服务端的今天、最多 31 天；人员按工号输入，不填表示全体需打卡成员；
// - 「强制按当前班次刷新快照」只在区间全部落在当前考勤周期内时可勾选，否则置灰并提示周期起止；
//   区间改到周期外时自动取消勾选；
// - 勾选后常驻显示影响说明，点「执行」再弹二次确认；未勾选时直接执行、不弹确认；
// - 执行结果用一个结果弹窗展示统计与失败原因，然后通知列表刷新。
import type { Dayjs } from "dayjs";

import type { CurrentPeriod, RepullResult } from "./flow-client";

import { computed, h, reactive, ref, watch } from "vue";

import { useVbenModal } from "@vben/common-ui";

import {
  Alert,
  Checkbox,
  Form,
  FormItem,
  message,
  Modal,
  RangePicker,
  Select,
} from "ant-design-vue";

import {
  getCurrentPeriod,
  REPULL_MAX_DAYS,
  REPULL_MAX_EMPLOYEES,
  repullFlows,
} from "./flow-client";
import { countDays, formatDate, withinPeriod } from "./flow-data";

const emit = defineEmits<{ done: [] }>();

interface FormState {
  dateRange: [string, string] | undefined;
  employeeNos: string[];
  forceRefreshSnapshot: boolean;
}

const formState = reactive<FormState>({
  dateRange: undefined,
  employeeNos: [],
  forceRefreshSnapshot: false,
});

const period = ref<CurrentPeriod | null>(null);

const rangeDays = computed(() => {
  const range = formState.dateRange;
  return range ? countDays(range[0], range[1]) : 0;
});

/** 区间是否全部落在当前考勤周期内：决定「强制刷新」能否勾选。 */
const rangeInPeriod = computed(() => {
  const range = formState.dateRange;
  if (!range || !period.value) {
    return false;
  }
  return withinPeriod(range[0], range[1], period.value);
});

const periodText = computed(() =>
  period.value
    ? `${period.value.startDate} 至 ${period.value.endDate}`
    : "加载中",
);

const scopeText = computed(() =>
  formState.employeeNos.length > 0
    ? `指定的 ${formState.employeeNos.length} 名员工`
    : "本租户全体需打卡成员",
);

// 区间移出当前周期时取消勾选：置灰状态下不能保留一个看不见的「已勾选」。
watch(rangeInPeriod, (inPeriod) => {
  if (!inPeriod) {
    formState.forceRefreshSnapshot = false;
  }
});

// Form.useForm 内部会 watch 规则对象，必须传 reactive，传普通对象会触发 Invalid watch source 告警。
const rules = reactive({
  dateRange: [
    {
      required: true,
      validator: async (
        _rule: unknown,
        value: [string, string] | undefined,
      ) => {
        if (!value || !value[0] || !value[1]) {
          throw new Error("请选择日期区间");
        }
        if (countDays(value[0], value[1]) > REPULL_MAX_DAYS) {
          throw new Error(`日期区间最多 ${REPULL_MAX_DAYS} 天`);
        }
      },
    },
  ],
  employeeNos: [
    {
      validator: async (_rule: unknown, value: string[]) => {
        if ((value?.length ?? 0) > REPULL_MAX_EMPLOYEES) {
          throw new Error(`一次最多指定 ${REPULL_MAX_EMPLOYEES} 个工号`);
        }
      },
    },
  ],
});

const { resetFields, validate, validateInfos } = Form.useForm(formState, rules);

/** 不能选服务端今天之后的日期（未来日期飞书没有流水与打卡结果）。 */
function disabledDate(current: Dayjs) {
  const today = period.value?.today ?? formatDate(new Date());
  return current.format("YYYY-MM-DD") > today;
}

const [BasicModal, modalApi] = useVbenModal({
  class: "w-[640px] max-w-[calc(100vw-32px)]",
  confirmText: "执行",
  onConfirm: handleConfirm,
  onOpenChange: async (isOpen: boolean) => {
    if (!isOpen) {
      return;
    }
    resetFields();
    formState.employeeNos = [];
    formState.forceRefreshSnapshot = false;
    modalApi.setState({ confirmLoading: true });
    try {
      period.value = await getCurrentPeriod();
      // 默认重拉昨天与今天：最常见的是「服务停了一阵，补最近的数据」。
      const today = period.value.today;
      const yesterday = formatDate(
        new Date(new Date(`${today}T00:00:00`).getTime() - 24 * 60 * 60 * 1000),
      );
      formState.dateRange = [yesterday, today];
    } finally {
      modalApi.setState({ confirmLoading: false });
    }
  },
});

/** 强制刷新的二次确认；返回 true 表示继续执行。 */
function confirmForce(from: string, to: string): Promise<boolean> {
  return new Promise((resolve) => {
    Modal.confirm({
      title: "确认强制按当前班次刷新快照？",
      width: 520,
      okText: "确认刷新",
      okType: "danger",
      cancelText: "再想想",
      content: h("div", { "data-testid": "attend-repull-force-confirm" }, [
        h(
          "p",
          `将重算 ${from} 至 ${to}（共 ${countDays(from, to)} 天）${scopeText.value}的考勤记录：`,
        ),
        h("ul", { class: "list-disc pl-5 space-y-1" }, [
          h("li", "班次设置一律按飞书当前配置，不再沿用记录生成时保存的班次；"),
          h(
            "li",
            "过去的日期也会按当前班次重新判定，迟到、早退、缺卡等结果会随之变化；",
          ),
          h("li", "刷新后不会恢复到原来的结果。"),
        ]),
        h(
          "p",
          { class: "mt-2" },
          "如果只是补拉漏掉的打卡数据，请取消勾选「强制按当前班次刷新快照」后再执行。",
        ),
      ]),
      onOk: () => resolve(true),
      onCancel: () => resolve(false),
    });
  });
}

/** 用一个结果弹窗展示本次重拉的统计与失败原因。 */
function showResult(result: RepullResult) {
  const lines = [
    `区间：${result.dateFrom} 至 ${result.dateTo}${result.forceRefreshSnapshot ? "（强制刷新快照）" : ""}`,
    `参与成员：${result.members} 人`,
    `补拉流水：${result.fetchedFlows} 条，新写入 ${result.insertedFlows} 条`,
    `重写快照：${result.rewritten} 条，快照未变：${result.unchanged} 条`,
    `重写打卡归属：${result.attributed} 条，今天补建记录：${result.prebuilt} 条`,
  ];
  if (result.missingPast > 0) {
    lines.push(`过去的日期没有记录、未新建：${result.missingPast} 人天`);
  }
  if (result.skipped > 0) {
    lines.push(
      `排到默认班次或班次缺失而保持原样：${result.skipped} 条（已告警）`,
    );
  }
  const warnings: string[] = [];
  if (result.mirrorFailedApps.length > 0) {
    warnings.push(
      `考勤组与班次同步失败、沿用现有配置：${result.mirrorFailedApps.join("、")}`,
    );
  }
  if (result.notFoundEmployeeNos.length > 0) {
    warnings.push(
      `以下工号不在本租户任何考勤组的需打卡成员中，未重拉：${result.notFoundEmployeeNos.join("、")}`,
    );
  }
  for (const failure of result.failures) {
    warnings.push(`应用 ${failure.appId} 未完成：${failure.reason}`);
  }
  const showModal = warnings.length > 0 ? Modal.warning : Modal.success;
  showModal({
    title: warnings.length > 0 ? "重拉完成，部分未完成" : "重拉完成",
    width: 560,
    content: h("div", { "data-testid": "attend-repull-result" }, [
      ...lines.map((line) => h("div", line)),
      ...warnings.map((line) =>
        h("div", { class: "mt-1 text-orange-600" }, line),
      ),
    ]),
  });
}

async function handleConfirm() {
  try {
    await validate();
  } catch {
    return;
  }
  const range = formState.dateRange;
  if (!range) {
    return;
  }
  const [dateFrom, dateTo] = range;
  if (
    formState.forceRefreshSnapshot &&
    !(await confirmForce(dateFrom, dateTo))
  ) {
    return;
  }
  modalApi.lock(true);
  try {
    const result = await repullFlows({
      dateFrom,
      dateTo,
      employeeNos: formState.employeeNos.map((no) => no.trim()).filter(Boolean),
      forceRefreshSnapshot: formState.forceRefreshSnapshot,
    });
    message.success("重拉完成");
    modalApi.close();
    showResult(result);
    emit("done");
  } finally {
    modalApi.lock(false);
  }
}
</script>

<template>
  <BasicModal title="按日期区间重拉">
    <Alert
      class="mb-4"
      message="用于补数据：先同步飞书考勤组与班次，再补拉区间内的打卡流水，最后重拉排班与打卡结果并重算。过去的日期只更新已有记录、不新建。"
      show-icon
      type="info"
    />
    <Form layout="vertical">
      <FormItem label="日期区间" v-bind="validateInfos.dateRange">
        <RangePicker
          v-model:value="formState.dateRange"
          :allow-clear="false"
          :disabled-date="disabledDate"
          class="w-full"
          data-testid="attend-repull-range"
          value-format="YYYY-MM-DD"
        />
        <div class="mt-1 text-xs text-gray-500">
          最多 {{ REPULL_MAX_DAYS }} 天，不能晚于今天；当前已选
          {{ rangeDays }} 天
        </div>
      </FormItem>
      <FormItem label="人员" v-bind="validateInfos.employeeNos">
        <Select
          v-model:value="formState.employeeNos"
          :open="false"
          :token-separators="[',', '，', ' ', '\n']"
          data-testid="attend-repull-employees"
          mode="tags"
          placeholder="输入工号后回车，可粘贴多个；不填表示本租户全体需打卡成员"
        />
      </FormItem>
      <FormItem class="mb-0">
        <Checkbox
          v-model:checked="formState.forceRefreshSnapshot"
          :disabled="!rangeInPeriod"
          data-testid="attend-repull-force"
        >
          强制按当前班次刷新快照
        </Checkbox>
        <div
          v-if="!rangeInPeriod"
          class="mt-1 text-xs text-gray-500"
          data-testid="attend-repull-force-hint"
        >
          强制刷新只能用于当前考勤周期（{{ periodText }}）
        </div>
        <Alert
          v-if="formState.forceRefreshSnapshot"
          class="mt-2"
          data-testid="attend-repull-force-impact"
          show-icon
          type="warning"
        >
          <template #message>
            勾选后不再比较班次：所选区间内的全部记录一律按飞书当前的班次设置重写并重新判定，过去的日期也会重算，迟到、早退、缺卡等结果可能变化，且不会恢复。只想补拉漏掉的打卡数据时不要勾选。
          </template>
        </Alert>
      </FormItem>
    </Form>
  </BasicModal>
</template>
