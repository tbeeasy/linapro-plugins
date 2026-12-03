-- ------------------------------------------------------------
-- 001 linapro-attend schema SQL file
-- 001 linapro-attend 建表 SQL 文件
-- ------------------------------------------------------------
-- Purpose: 正式考勤插件的 12 张业务表（design D11、D19）、平台级默认配置与字典种子数据。
--          所有表都以完整插件 ID 前缀命名；除考勤组 / 班次镜像（按飞书应用归属，design D16）外
--          都带 tenant_id 做租户隔离；
--          DDL 带 IF NOT EXISTS，Seed DML 带 ON CONFLICT DO NOTHING，整个脚本可重复执行。
-- 数据分类: 本文件含 DDL 与 Seed DML（系统运行必需的字典与默认配置），同一迭代只保留
--          这一个 SQL 文件；节假日日历导入数据属演示数据，放在 mock-data/。
-- 软删除: document（单据，需撤回留痕）、emp_ext（员工扩展，人工维护后误删可恢复）与
--         group / shift 镜像（飞书侧已删除的考勤组 / 班次可能仍被历史每日记录引用，design D16）
--         带 deleted_at；流水、每日记录、日历、台账、调休额度、扣减、提醒记录一律硬删除语义
--         （扣减行在拒绝 / 撤回 / 撤销时真删，额度作废走 status 而不是删除）。
--         holiday 的「整周期覆盖保存」要真删行（design D7），因此不能有 deleted_at。
-- 时间维护: created_at / updated_at 由 GoFrame 自动维护，代码侧禁止手写赋值。
-- 主键: 自增 id 一律 GENERATED ALWAYS AS IDENTITY，Seed/Mock 不得显式写入 id。
-- 默认值: 除自增 id 与必然随行写入的业务键列（如 daily 的 work_date）外，所有 NOT NULL 列
--         MUST 带 DEFAULT。批量 upsert 走 GoFrame DO，nil 字段既不进 INSERT 列清单也不进
--         ON CONFLICT DO UPDATE，缺的列由表默认值补齐；新增 NOT NULL 列若不带 DEFAULT，
--         该列在重算时无值时整条 upsert 会直接报错。详见 design D11。
-- ------------------------------------------------------------

-- ============================================================================
-- 1. flow：飞书打卡流水（含补卡产生的 type=2 流水）
-- ============================================================================
-- 幂等键是飞书 record_id：重复事件（实测重推 3 次）走 ON CONFLICT DO NOTHING，
-- 不产生重复行也不改写已有行。emp_id 解析不到时落 0 并告警，不丢数据。
CREATE TABLE IF NOT EXISTS plugin_linapro_attend_flow (
    "id"            BIGINT       GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    "tenant_id"     INT          NOT NULL DEFAULT 0,
    "app_id"        VARCHAR(64)  NOT NULL DEFAULT '',
    -- 飞书流水唯一 ID；补卡流水也是一条独立 record_id。
    "record_id"     VARCHAR(64)  NOT NULL,
    -- 员工内部 EmpID：lark_identity(app_id, user_id) → emp_id；解析不到为 0。
    "emp_id"        BIGINT       NOT NULL DEFAULT 0,
    "employee_no"   VARCHAR(64)  NOT NULL DEFAULT '',
    -- 飞书 user_id 原值，供 emp_id 未解析时人工补映射。
    "lark_user_id"  VARCHAR(128) NOT NULL DEFAULT '',
    -- 实际打卡时间：补卡流水保留被补的时间，不替换为事件到达时间。
    "check_time"    TIMESTAMPTZ,
    -- 流水类型：0=本人打卡，2=补卡。
    "flow_type"     SMALLINT     NOT NULL DEFAULT 0,
    -- 是否外勤卡（1=外勤）。外勤卡经纬度实测为 0，只能依赖 location_name。
    "is_field"      SMALLINT     NOT NULL DEFAULT 0,
    "is_wifi"       SMALLINT     NOT NULL DEFAULT 0,
    "ssid"          VARCHAR(128) NOT NULL DEFAULT '',
    "bssid"         VARCHAR(64)  NOT NULL DEFAULT '',
    "location_name" VARCHAR(512) NOT NULL DEFAULT '',
    "latitude"      DOUBLE PRECISION NOT NULL DEFAULT 0,
    "longitude"     DOUBLE PRECISION NOT NULL DEFAULT 0,
    "photo_urls"    TEXT         NOT NULL DEFAULT '',
    "comment"       VARCHAR(1000) NOT NULL DEFAULT '',
    "risk_result"   VARCHAR(64)  NOT NULL DEFAULT '',
    -- 事件 ID：仅用于排障，不参与去重（同一流水重推时 event_id 不变）。
    "event_id"      VARCHAR(128) NOT NULL DEFAULT '',
    "created_at"    TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "updated_at"    TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP
);

COMMENT ON TABLE  plugin_linapro_attend_flow IS '飞书打卡流水（事件同步落库 + 补卡流水）；按 record_id 幂等';
COMMENT ON COLUMN plugin_linapro_attend_flow."tenant_id"     IS '所属租户；由身份映射推出，不从回调地址推断';
COMMENT ON COLUMN plugin_linapro_attend_flow."app_id"        IS '推送该流水的飞书应用 app_id';
COMMENT ON COLUMN plugin_linapro_attend_flow."record_id"     IS '飞书流水唯一 ID，落库幂等键';
COMMENT ON COLUMN plugin_linapro_attend_flow."emp_id"        IS '员工内部 EmpID；解析不到为 0 并告警，不丢数据';
COMMENT ON COLUMN plugin_linapro_attend_flow."employee_no"   IS '员工工号（飞书事件内携带）';
COMMENT ON COLUMN plugin_linapro_attend_flow."lark_user_id"  IS '飞书 user_id 原值，供 EmpID 未解析时人工补映射';
COMMENT ON COLUMN plugin_linapro_attend_flow."check_time"    IS '实际打卡时间；补卡流水保留被补时间';
COMMENT ON COLUMN plugin_linapro_attend_flow."flow_type"     IS '流水类型：0=本人打卡 2=补卡';
COMMENT ON COLUMN plugin_linapro_attend_flow."is_field"      IS '是否外勤卡：0=场内 1=外勤；外勤卡经纬度为 0';
COMMENT ON COLUMN plugin_linapro_attend_flow."is_wifi"       IS '是否 Wi-Fi 打卡';
COMMENT ON COLUMN plugin_linapro_attend_flow."ssid"          IS 'Wi-Fi 名称';
COMMENT ON COLUMN plugin_linapro_attend_flow."bssid"         IS 'Wi-Fi 热点 MAC';
COMMENT ON COLUMN plugin_linapro_attend_flow."location_name" IS '打卡地址文字；外勤卡唯一的定位依据';
COMMENT ON COLUMN plugin_linapro_attend_flow."latitude"      IS '纬度；外勤卡实测为 0，不得用于距离校验';
COMMENT ON COLUMN plugin_linapro_attend_flow."longitude"     IS '经度；外勤卡实测为 0，不得用于距离校验';
COMMENT ON COLUMN plugin_linapro_attend_flow."photo_urls"    IS '打卡照片地址，多个以逗号拼接';
COMMENT ON COLUMN plugin_linapro_attend_flow."comment"       IS '打卡备注（员工填写）';
COMMENT ON COLUMN plugin_linapro_attend_flow."risk_result"   IS '飞书风险识别结果；空表示未识别';
COMMENT ON COLUMN plugin_linapro_attend_flow."event_id"      IS '事件 ID，仅用于排障，不参与去重';

-- 事件落库幂等键。
CREATE UNIQUE INDEX IF NOT EXISTS uk_plugin_linapro_attend_flow_record
    ON plugin_linapro_attend_flow ("record_id");
-- 员工流水查询：按人按时间倒序（员工端最近 3 个月）。
CREATE INDEX IF NOT EXISTS idx_plugin_linapro_attend_flow_emp_time
    ON plugin_linapro_attend_flow ("tenant_id", "emp_id", "check_time");
-- 管理端按时间区间拉取流水；每日对账也走这一条。
CREATE INDEX IF NOT EXISTS idx_plugin_linapro_attend_flow_time
    ON plugin_linapro_attend_flow ("tenant_id", "check_time");

-- ============================================================================
-- 2. daily：每日考勤记录（含班次快照、归属、判定结果、处理状态）
-- ============================================================================
-- 班次快照必须落在本表（design D5）：考勤组/班次在飞书侧被删除重建后 id 全变，
-- 只存 shift_id 会让历史记录失去判定依据。
CREATE TABLE IF NOT EXISTS plugin_linapro_attend_daily (
    "id"          BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    "tenant_id"   INT         NOT NULL DEFAULT 0,
    "app_id"      VARCHAR(64) NOT NULL DEFAULT '',
    "emp_id"      BIGINT      NOT NULL DEFAULT 0,
    -- 考勤日：由飞书 user_tasks 的 day 给出，不按打卡时间自行切分。
    "work_date"   DATE        NOT NULL,
    -- 排班状态：1=有班次 2=休息日（飞书 shift_id="0"） 3=未排班（user_tasks 无记录，shift_id="-1"）。
    "schedule_status" SMALLINT NOT NULL DEFAULT 0,
    -- 处理状态：0=待处理 1=已完成 2=失败；每日对账按此判断是否重算。
    "status"      SMALLINT    NOT NULL DEFAULT 0,
    -- 飞书原始 id，仅排障用；判定一律读下面的快照列。
    "group_id"    VARCHAR(64) NOT NULL DEFAULT '',
    "shift_id"    VARCHAR(64) NOT NULL DEFAULT '',
    -- ---- 班次快照 ----
    "shift_name"  VARCHAR(128) NOT NULL DEFAULT '',
    -- 应上班 / 应下班（本地时区）；跨天班下班时间为次日时刻。
    "shift_on_time"  TIMESTAMPTZ,
    "shift_off_time" TIMESTAMPTZ,
    "checkin_window_start"  TIMESTAMPTZ,
    "checkin_window_end"    TIMESTAMPTZ,
    "checkout_window_start" TIMESTAMPTZ,
    "checkout_window_end"   TIMESTAMPTZ,
    -- 休息段，JSON 数组：[{"start":"12:00","end":"13:00"}]；每个班次不同。
    "rest_segments" VARCHAR(512) NOT NULL DEFAULT '',
    "late_minutes_as_late"        INT NOT NULL DEFAULT 0,
    "late_minutes_as_serious_late" INT NOT NULL DEFAULT 0,
    "late_minutes_as_lack"        INT NOT NULL DEFAULT 0,
    "early_minutes_as_early"      INT NOT NULL DEFAULT 0,
    "early_minutes_as_lack"       INT NOT NULL DEFAULT 0,
    "is_flexible"      SMALLINT NOT NULL DEFAULT 0,
    "flexible_minutes" INT      NOT NULL DEFAULT 0,
    -- 晚走晚到规则快照，JSON：[{"late_off_minutes":60,"late_on_minutes":60}]。
    "late_off_late_on_rule" VARCHAR(512) NOT NULL DEFAULT '',
    -- ---- 归属（读飞书 user_tasks，design D4）----
    "check_in_record_id"  VARCHAR(64) NOT NULL DEFAULT '',
    "check_out_record_id" VARCHAR(64) NOT NULL DEFAULT '',
    "check_in_time"       TIMESTAMPTZ,
    "check_out_time"      TIMESTAMPTZ,
    -- 归属卡是否外勤：0=场内 1=外勤；用于排除外勤的场景。
    "check_in_is_field"   SMALLINT NOT NULL DEFAULT 0,
    "check_out_is_field"  SMALLINT NOT NULL DEFAULT 0,
    -- ---- 判定状态（design D13：取值由字典 linapro_attend_status 定义）----
    -- 0=未判定 1=正常 2=迟到 3=严重迟到 4=早退 5=缺卡 6=休息 7=未排班。
    -- 上班端不取早退，下班端不取迟到 / 严重迟到；休息 / 未排班两列写同一个值。
    -- 0 表示该端打卡窗口未关、还没有结论，缺卡结算只补这个值。
    "check_in_status"  SMALLINT NOT NULL DEFAULT 0,
    "check_out_status" SMALLINT NOT NULL DEFAULT 0,
    "late_minutes"  INT NOT NULL DEFAULT 0,
    "early_minutes" INT NOT NULL DEFAULT 0,
    -- ---- 单据覆盖（design D13 / D21）：与判定状态并存，例如「迟到 + 请假」----
    -- 取值复用字典 linapro_attend_doc_type：0=无 1=请假 3=弹性调休。
    "check_in_leave_type"  SMALLINT NOT NULL DEFAULT 0,
    "check_out_leave_type" SMALLINT NOT NULL DEFAULT 0,
    -- 依据哪张单据覆盖了该端：存单据号，重算整行覆盖（单据撤回后清空）。
    "check_in_doc_no"  VARCHAR(64) NOT NULL DEFAULT '',
    "check_out_doc_no" VARCHAR(64) NOT NULL DEFAULT '',
    -- 判定失败原因或对账备注。
    "remark"      VARCHAR(512) NOT NULL DEFAULT '',
    -- 最后一次重算时间；与 updated_at 分开表达业务语义，避免被自动时间维护覆盖。
    "recalculated_at" TIMESTAMPTZ,
    "created_at"  TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "updated_at"  TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

COMMENT ON TABLE  plugin_linapro_attend_daily IS '每日考勤记录：排班快照 + 飞书归属 + 本地判定状态与单据覆盖';
COMMENT ON COLUMN plugin_linapro_attend_daily."work_date"        IS '考勤日，取自飞书 user_tasks 的 day';
COMMENT ON COLUMN plugin_linapro_attend_daily."schedule_status"  IS '排班状态：1=有班次 2=休息日 3=未排班';
COMMENT ON COLUMN plugin_linapro_attend_daily."status"           IS '处理状态：0=待处理 1=已完成 2=失败';
COMMENT ON COLUMN plugin_linapro_attend_daily."group_id"         IS '飞书考勤组 ID，仅排障用；判定不依赖';
COMMENT ON COLUMN plugin_linapro_attend_daily."shift_id"         IS '飞书班次 ID，仅排障用；判定不依赖';
COMMENT ON COLUMN plugin_linapro_attend_daily."shift_on_time"    IS '班次快照：应上班时间';
COMMENT ON COLUMN plugin_linapro_attend_daily."shift_off_time"   IS '班次快照：应下班时间，跨天班为次日时刻';
COMMENT ON COLUMN plugin_linapro_attend_daily."checkin_window_start"  IS '班次快照：上班打卡窗口起始';
COMMENT ON COLUMN plugin_linapro_attend_daily."checkin_window_end"    IS '班次快照：上班打卡窗口结束';
COMMENT ON COLUMN plugin_linapro_attend_daily."checkout_window_start" IS '班次快照：下班打卡窗口起始';
COMMENT ON COLUMN plugin_linapro_attend_daily."checkout_window_end"   IS '班次快照：下班打卡窗口结束';
COMMENT ON COLUMN plugin_linapro_attend_daily."rest_segments"    IS '班次快照：休息段 JSON 数组';
COMMENT ON COLUMN plugin_linapro_attend_daily."late_minutes_as_late"         IS '班次快照：迟到阈值（分钟）';
COMMENT ON COLUMN plugin_linapro_attend_daily."late_minutes_as_serious_late" IS '班次快照：严重迟到阈值（分钟）';
COMMENT ON COLUMN plugin_linapro_attend_daily."late_minutes_as_lack"         IS '班次快照：超过即按缺卡计的迟到分钟数';
COMMENT ON COLUMN plugin_linapro_attend_daily."early_minutes_as_early"       IS '班次快照：早退阈值（分钟）';
COMMENT ON COLUMN plugin_linapro_attend_daily."early_minutes_as_lack"        IS '班次快照：超过即按缺卡计的早退分钟数';
COMMENT ON COLUMN plugin_linapro_attend_daily."is_flexible"      IS '班次快照：是否弹性班次';
COMMENT ON COLUMN plugin_linapro_attend_daily."flexible_minutes" IS '班次快照：弹性分钟数';
COMMENT ON COLUMN plugin_linapro_attend_daily."late_off_late_on_rule" IS '班次快照：晚走晚到规则 JSON';
COMMENT ON COLUMN plugin_linapro_attend_daily."check_in_record_id"  IS '飞书 user_tasks 给出的上班卡 record_id';
COMMENT ON COLUMN plugin_linapro_attend_daily."check_out_record_id" IS '飞书 user_tasks 给出的下班卡 record_id';
COMMENT ON COLUMN plugin_linapro_attend_daily."check_in_time"       IS '上班卡实际打卡时间';
COMMENT ON COLUMN plugin_linapro_attend_daily."check_out_time"      IS '下班卡实际打卡时间';
COMMENT ON COLUMN plugin_linapro_attend_daily."check_in_is_field"   IS '上班卡是否外勤：0=场内 1=外勤';
COMMENT ON COLUMN plugin_linapro_attend_daily."check_out_is_field"  IS '下班卡是否外勤：0=场内 1=外勤';
COMMENT ON COLUMN plugin_linapro_attend_daily."check_in_status"   IS '上班判定状态（字典 linapro_attend_status）：0=未判定 1=正常 2=迟到 3=严重迟到 5=缺卡 6=休息 7=未排班';
COMMENT ON COLUMN plugin_linapro_attend_daily."check_out_status"  IS '下班判定状态（字典 linapro_attend_status）：0=未判定 1=正常 4=早退 5=缺卡 6=休息 7=未排班';
COMMENT ON COLUMN plugin_linapro_attend_daily."late_minutes"        IS '迟到分钟数（打卡时间截到分钟后的实际差值）';
COMMENT ON COLUMN plugin_linapro_attend_daily."early_minutes"       IS '早走分钟数（打卡时间截到分钟后的实际差值）';
COMMENT ON COLUMN plugin_linapro_attend_daily."check_in_leave_type"  IS '上班端被哪类单据覆盖（取值同字典 linapro_attend_doc_type）：0=无 1=请假 3=弹性调休';
COMMENT ON COLUMN plugin_linapro_attend_daily."check_out_leave_type" IS '下班端被哪类单据覆盖（取值同字典 linapro_attend_doc_type）：0=无 1=请假 3=弹性调休';
COMMENT ON COLUMN plugin_linapro_attend_daily."check_in_doc_no"     IS '覆盖上班端的单据号；空表示未覆盖';
COMMENT ON COLUMN plugin_linapro_attend_daily."check_out_doc_no"    IS '覆盖下班端的单据号；空表示未覆盖';
COMMENT ON COLUMN plugin_linapro_attend_daily."remark"              IS '判定失败原因或对账备注';
COMMENT ON COLUMN plugin_linapro_attend_daily."recalculated_at"     IS '最后一次本地重算时间';

-- 重算按 (租户, 员工, 考勤日) upsert，唯一键即幂等键。
CREATE UNIQUE INDEX IF NOT EXISTS uk_plugin_linapro_attend_daily_emp_date
    ON plugin_linapro_attend_daily ("tenant_id", "emp_id", "work_date");
-- 管理端每日列表与每日对账扫描未完成记录。
CREATE INDEX IF NOT EXISTS idx_plugin_linapro_attend_daily_date_status
    ON plugin_linapro_attend_daily ("tenant_id", "work_date", "status");
-- 月度汇总：按周期区间聚合某员工，覆盖员工端「最近 3 个月」。
CREATE INDEX IF NOT EXISTS idx_plugin_linapro_attend_daily_emp_date
    ON plugin_linapro_attend_daily ("tenant_id", "emp_id", "work_date", "check_in_status", "check_out_status");
-- 缺卡结算（任务 5.8）：每 30 分钟扫「待处理且下班打卡窗口已关闭」的记录。
-- 条件是 checkout_window_end 而不是 shift_off_time：飞书与钉钉都在打卡窗口关闭时才结算当天考勤，
-- 我们提前判缺卡会与员工在 App 里看到的冲突（2026-11-23 确认）。
CREATE INDEX IF NOT EXISTS idx_plugin_linapro_attend_daily_status_window
    ON plugin_linapro_attend_daily ("status", "checkout_window_end");

-- ============================================================================
-- 3. holiday：节假日例外日历（按租户，只存例外日期）
-- ============================================================================
-- 表里没有的日期默认视为计入应出勤的正常工作日（design D7）。
-- is_attendance 独立于 is_work：法定节假日 is_work=0 但 is_attendance=1。
CREATE TABLE IF NOT EXISTS plugin_linapro_attend_holiday (
    "id"          BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    "tenant_id"   INT         NOT NULL DEFAULT 0,
    "work_date"   DATE        NOT NULL,
    -- 当天是否上班：0=休息 1=上班（调休补班为 1）。
    "is_work"     SMALLINT    NOT NULL DEFAULT 0,
    -- 是否计入应出勤：法定节假日带薪为 1，普通周末为 0。一期只保存不参与计算。
    "is_attendance" SMALLINT  NOT NULL DEFAULT 0,
    -- 是否法定节假日：用于区分加班倍数。
    "is_statutory_holiday" SMALLINT NOT NULL DEFAULT 0,
    "remark"      VARCHAR(255) NOT NULL DEFAULT '',
    "created_at"  TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "updated_at"  TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

COMMENT ON TABLE  plugin_linapro_attend_holiday IS '节假日例外日历：只存周六日、法定节假日与调休补班，不存普通工作日';
COMMENT ON COLUMN plugin_linapro_attend_holiday."work_date"            IS '日期；与 tenant_id 联合唯一';
COMMENT ON COLUMN plugin_linapro_attend_holiday."is_work"             IS '当天是否上班：0=休息 1=上班（补班）';
COMMENT ON COLUMN plugin_linapro_attend_holiday."is_attendance"       IS '是否计入应出勤：法定节假日带薪为 1，普通周末为 0';
COMMENT ON COLUMN plugin_linapro_attend_holiday."is_statutory_holiday" IS '是否法定节假日：用于区分加班倍数';
COMMENT ON COLUMN plugin_linapro_attend_holiday."remark"              IS '节日名与备注，例如「国庆补班」';

-- 整周期覆盖保存据此 upsert；查重也走这条。
CREATE UNIQUE INDEX IF NOT EXISTS uk_plugin_linapro_attend_holiday_date
    ON plugin_linapro_attend_holiday ("tenant_id", "work_date");

-- ============================================================================
-- 4. group：飞书考勤组镜像（只读同步）
-- ============================================================================
-- 不设 tenant_id：考勤组是飞书企业（应用）级配置，同一个飞书企业里可以有多个租户的员工，
-- 起区分作用的是 app_id；租户隔离由每日记录的班次快照承担（design D16）。
-- 飞书侧本次未返回的行不硬删，同步时把 deleted_at 置为当前时间，以后又出现就清空。
CREATE TABLE IF NOT EXISTS plugin_linapro_attend_group (
    "id"          BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- 不同飞书企业的考勤组 id 互不相干，唯一键必须把 app_id 一并纳入。
    "app_id"      VARCHAR(64) NOT NULL DEFAULT '',
    "group_id"    VARCHAR(64) NOT NULL,
    "group_name"  VARCHAR(255) NOT NULL DEFAULT '',
    -- 组类型：0=固定班制 2=排班制（飞书 group_type 原值）。
    "group_type"  SMALLINT    NOT NULL DEFAULT 0,
    -- 固定班制的周一到周日 → 班次 id 映射，JSON 对象。
    "punch_day_shift_ids" TEXT NOT NULL DEFAULT '',
    -- 补卡规则快照：是否允许补卡、次数上限、可补天数。
    "allow_remedy"       SMALLINT NOT NULL DEFAULT 0,
    "remedy_limit_count" INT      NOT NULL DEFAULT 0,
    "remedy_date_num"    INT      NOT NULL DEFAULT 0,
    -- 外勤打卡是否开启、是否需要事后审批。
    "allow_field_punch"  SMALLINT NOT NULL DEFAULT 0,
    "field_punch_need_approval" SMALLINT NOT NULL DEFAULT 0,
    -- 需打卡成员数，用于列表展示与对账，不用于判定。
    "need_punch_member_count" INT NOT NULL DEFAULT 0,
    -- 最后一次同步时间：判断镜像是否陈旧。
    "synced_at"   TIMESTAMPTZ,
    "created_at"  TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "updated_at"  TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "deleted_at"  TIMESTAMPTZ
);

COMMENT ON TABLE  plugin_linapro_attend_group IS '飞书考勤组只读镜像：同步落库，判定不实时回调飞书';
COMMENT ON COLUMN plugin_linapro_attend_group."app_id"       IS '所属飞书应用 app_id';
COMMENT ON COLUMN plugin_linapro_attend_group."group_id"     IS '飞书考勤组 ID；组删除重建后会变';
COMMENT ON COLUMN plugin_linapro_attend_group."group_type"   IS '组类型：0=固定班制 2=排班制';
COMMENT ON COLUMN plugin_linapro_attend_group."punch_day_shift_ids" IS '固定班制周一至周日的班次映射 JSON';
COMMENT ON COLUMN plugin_linapro_attend_group."allow_remedy" IS '是否允许飞书原生补卡';
COMMENT ON COLUMN plugin_linapro_attend_group."remedy_limit_count" IS '补卡次数上限（飞书配置，本地不另建限制）';
COMMENT ON COLUMN plugin_linapro_attend_group."remedy_date_num"    IS '可补卡的天数范围';
COMMENT ON COLUMN plugin_linapro_attend_group."allow_field_punch"  IS '是否开启外勤打卡';
COMMENT ON COLUMN plugin_linapro_attend_group."field_punch_need_approval" IS '外勤打卡是否需要事后审批';
COMMENT ON COLUMN plugin_linapro_attend_group."need_punch_member_count"   IS '需打卡成员数';
COMMENT ON COLUMN plugin_linapro_attend_group."synced_at"    IS '最后一次从飞书同步的时间';
COMMENT ON COLUMN plugin_linapro_attend_group."deleted_at"   IS '飞书侧已不存在时的标记时间；为空表示仍有效，再次出现时清空';

-- 同步按此 upsert；按 id 取详情（含已删除行）也走这条。
CREATE UNIQUE INDEX IF NOT EXISTS uk_plugin_linapro_attend_group_app_group
    ON plugin_linapro_attend_group ("app_id", "group_id");
-- 列表只取未删除行，同步标记删除时按应用扫描未删除行。
CREATE INDEX IF NOT EXISTS idx_plugin_linapro_attend_group_app_deleted
    ON plugin_linapro_attend_group ("app_id", "deleted_at");

-- ============================================================================
-- 5. shift：飞书班次镜像（阈值与休息段的唯一来源）
-- ============================================================================
-- 与 group 相同：不设 tenant_id，按 app_id 归属；飞书侧本次未返回的班次只标记 deleted_at。
-- 班次 id 不会被复用、编辑班次也不改 id，按 id 取到的就是该班次最后的设置（design D16）。
CREATE TABLE IF NOT EXISTS plugin_linapro_attend_shift (
    "id"          BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    "app_id"      VARCHAR(64) NOT NULL DEFAULT '',
    "shift_id"    VARCHAR(64) NOT NULL,
    "shift_name"  VARCHAR(128) NOT NULL DEFAULT '',
    -- 原始 24 点以上写法（例如 "19:30" / "27:00"），保留原值便于排障。
    "on_time"     VARCHAR(16) NOT NULL DEFAULT '',
    "off_time"    VARCHAR(16) NOT NULL DEFAULT '',
    -- 解析后的分钟偏移：27:00 解析为 1620，便于本地判定跨天班。
    "on_minutes"  INT NOT NULL DEFAULT 0,
    "off_minutes" INT NOT NULL DEFAULT 0,
    "on_advance_minutes" INT NOT NULL DEFAULT 0,
    "off_delay_minutes"  INT NOT NULL DEFAULT 0,
    "late_minutes_as_late"         INT NOT NULL DEFAULT 0,
    "late_minutes_as_serious_late" INT NOT NULL DEFAULT 0,
    "late_minutes_as_lack"         INT NOT NULL DEFAULT 0,
    "early_minutes_as_early"       INT NOT NULL DEFAULT 0,
    "early_minutes_as_lack"        INT NOT NULL DEFAULT 0,
    "is_flexible"      SMALLINT NOT NULL DEFAULT 0,
    "flexible_minutes" INT      NOT NULL DEFAULT 0,
    "rest_segments"    VARCHAR(512) NOT NULL DEFAULT '',
    "late_off_late_on_rule" VARCHAR(512) NOT NULL DEFAULT '',
    "synced_at"   TIMESTAMPTZ,
    "created_at"  TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "updated_at"  TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "deleted_at"  TIMESTAMPTZ
);

COMMENT ON TABLE  plugin_linapro_attend_shift IS '飞书班次只读镜像：每日记录据此写班次快照';
COMMENT ON COLUMN plugin_linapro_attend_shift."app_id"        IS '所属飞书应用 app_id';
COMMENT ON COLUMN plugin_linapro_attend_shift."shift_id"      IS '飞书班次 ID；班次删除重建后会变';
COMMENT ON COLUMN plugin_linapro_attend_shift."on_time"       IS '上班时间原值，支持 24 点以上写法';
COMMENT ON COLUMN plugin_linapro_attend_shift."off_time"      IS '下班时间原值，例如 27:00 表示次日 03:00';
COMMENT ON COLUMN plugin_linapro_attend_shift."on_minutes"    IS '上班时间分钟偏移，27:00 → 1620';
COMMENT ON COLUMN plugin_linapro_attend_shift."off_minutes"   IS '下班时间分钟偏移，27:00 → 1620';
COMMENT ON COLUMN plugin_linapro_attend_shift."on_advance_minutes"  IS '上班打卡窗口提前分钟数';
COMMENT ON COLUMN plugin_linapro_attend_shift."off_delay_minutes"   IS '下班打卡窗口延后分钟数';
COMMENT ON COLUMN plugin_linapro_attend_shift."late_minutes_as_late"         IS '迟到阈值（分钟）';
COMMENT ON COLUMN plugin_linapro_attend_shift."late_minutes_as_serious_late" IS '严重迟到阈值（分钟）';
COMMENT ON COLUMN plugin_linapro_attend_shift."late_minutes_as_lack"         IS '超过即按缺卡计的迟到分钟数';
COMMENT ON COLUMN plugin_linapro_attend_shift."early_minutes_as_early"       IS '早退阈值（分钟）';
COMMENT ON COLUMN plugin_linapro_attend_shift."early_minutes_as_lack"        IS '超过即按缺卡计的早退分钟数';
COMMENT ON COLUMN plugin_linapro_attend_shift."is_flexible"      IS '是否弹性班次';
COMMENT ON COLUMN plugin_linapro_attend_shift."flexible_minutes" IS '弹性分钟数';
COMMENT ON COLUMN plugin_linapro_attend_shift."rest_segments"    IS '休息段 JSON 数组';
COMMENT ON COLUMN plugin_linapro_attend_shift."late_off_late_on_rule" IS '晚走晚到规则 JSON';
COMMENT ON COLUMN plugin_linapro_attend_shift."synced_at"     IS '最后一次从飞书同步的时间';
COMMENT ON COLUMN plugin_linapro_attend_shift."deleted_at"    IS '飞书侧已不存在时的标记时间；为空表示仍有效，再次出现时清空；按 id 写班次快照时不过滤';

-- 同步按此 upsert；判定按 (app_id, shift_id) 集合取班次（含已删除行）也走这条。
CREATE UNIQUE INDEX IF NOT EXISTS uk_plugin_linapro_attend_shift_app_shift
    ON plugin_linapro_attend_shift ("app_id", "shift_id");
-- 列表只取未删除行，同步标记删除时按应用扫描未删除行。
CREATE INDEX IF NOT EXISTS idx_plugin_linapro_attend_shift_app_deleted
    ON plugin_linapro_attend_shift ("app_id", "deleted_at");

-- ============================================================================
-- 6. document：请假 / 加班 / 弹性调休单据
-- ============================================================================
-- 不在业务表保存飞书 open_id；关联内部 emp_id 与本地 doc_no。
-- doc_no 同时作为提交飞书审批的 uuid，飞书对重复 uuid 返回 60012，按「已创建」处理（design D9）。
-- 枚举列一律 SMALLINT，取值由字典定义（design D13，2026-11-24 决策 2）。
-- 额度相关信息不进本表：预占 / 扣减记在 leave_deduction，调休额度记在 comp_grant（design D19，决策 27）。
CREATE TABLE IF NOT EXISTS plugin_linapro_attend_document (
    "id"          BIGINT       GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    "tenant_id"   INT          NOT NULL DEFAULT 0,
    -- 本地单据号，提交飞书审批时作为 uuid，天然防重。
    "doc_no"      VARCHAR(64)  NOT NULL,
    -- 单据类型：1=请假 2=加班 3=弹性调休（字典 linapro_attend_doc_type）。
    "doc_type"    SMALLINT     NOT NULL DEFAULT 0,
    "emp_id"      BIGINT       NOT NULL DEFAULT 0,
    "employee_no" VARCHAR(64)  NOT NULL DEFAULT '',
    "employee_name" VARCHAR(128) NOT NULL DEFAULT '',
    -- 职务：员工在表单里手填，落快照（员工目录没有职务字段，design D9）。
    "position"    VARCHAR(128) NOT NULL DEFAULT '',
    -- 单据状态：1=审批中 2=已通过 3=已拒绝 4=已撤回 5=已撤销（字典 linapro_attend_doc_status）。
    "status"      SMALLINT     NOT NULL DEFAULT 0,
    -- 假期类型：1=年假 2=病假 3=调休 4=事假 5=婚假 6=陪产假；仅请假单使用，其余为 0。
    "leave_type"  SMALLINT     NOT NULL DEFAULT 0,
    -- 请假 / 弹性调休时段；判定覆盖按它与班次求交集（任务 5.5），提交时的重叠校验也按它。
    "start_time"  TIMESTAMPTZ,
    "end_time"    TIMESTAMPTZ,
    -- 时长：按假期类型只填一个（年假 / 调休 / 婚假 / 陪产假按天，病假 / 事假按小时）；
    -- 加班单的「加班时长（天）」也存在 duration_days，发放调休额度时直接读它（design D19）。
    "duration_days"  NUMERIC(8,2) NOT NULL DEFAULT 0,
    "duration_hours" NUMERIC(8,2) NOT NULL DEFAULT 0,
    -- 加班日期与加班小时数：加班单与弹性调休使用；弹性调休校验「调休时长 ≤ 加班时长」。
    "ot_date"     DATE,
    "ot_hours"    NUMERIC(8,2) NOT NULL DEFAULT 0,
    -- 加班补偿：1=加班费 2=调休 3=两者都要（仅法定节假日）；非加班单为 0。
    "ot_comp"     SMALLINT     NOT NULL DEFAULT 0,
    "reason"      VARCHAR(1000) NOT NULL DEFAULT '',
    -- 附件 / 图片：飞书审批文件上传返回的 code 与文件名，JSON 数组；本地不存文件本体。
    "attachments" TEXT         NOT NULL DEFAULT '',
    -- 提交时使用的飞书应用（员工登录所在企业的身份应用），审批事件据此校验来源。
    "app_id"      VARCHAR(64)  NOT NULL DEFAULT '',
    -- 飞书审批实例 code；创建成功后回填，审批事件在没有 uuid 时按它匹配单据。
    "instance_code" VARCHAR(128) NOT NULL DEFAULT '',
    "created_at"  TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "updated_at"  TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "deleted_at"  TIMESTAMPTZ
);

COMMENT ON TABLE  plugin_linapro_attend_document IS '请假 / 加班 / 弹性调休单据：员工端 H5 发起、飞书审批、本地入账；补卡不走本表';
COMMENT ON COLUMN plugin_linapro_attend_document."doc_no"        IS '本地单据号，同时作为飞书审批实例的 uuid 防重键';
COMMENT ON COLUMN plugin_linapro_attend_document."doc_type"      IS '单据类型：1=请假 2=加班 3=弹性调休';
COMMENT ON COLUMN plugin_linapro_attend_document."emp_id"        IS '申请人内部 EmpID';
COMMENT ON COLUMN plugin_linapro_attend_document."employee_no"   IS '申请人工号';
COMMENT ON COLUMN plugin_linapro_attend_document."employee_name" IS '申请人姓名快照，避免列表回查员工目录';
COMMENT ON COLUMN plugin_linapro_attend_document."position"      IS '职务快照，员工在表单里手填';
COMMENT ON COLUMN plugin_linapro_attend_document."status"        IS '单据状态：1=审批中 2=已通过 3=已拒绝 4=已撤回 5=已撤销';
COMMENT ON COLUMN plugin_linapro_attend_document."leave_type"    IS '假期类型：1=年假 2=病假 3=调休 4=事假 5=婚假 6=陪产假；非请假单为 0';
COMMENT ON COLUMN plugin_linapro_attend_document."start_time"    IS '请假 / 调休时段开始；加班单为加班开始';
COMMENT ON COLUMN plugin_linapro_attend_document."end_time"      IS '请假 / 调休时段结束；加班单为加班结束';
COMMENT ON COLUMN plugin_linapro_attend_document."duration_days" IS '时长（天）：年假 / 调休 / 婚假 / 陪产假与加班单使用';
COMMENT ON COLUMN plugin_linapro_attend_document."duration_hours" IS '时长（小时）：病假 / 事假使用';
COMMENT ON COLUMN plugin_linapro_attend_document."ot_date"       IS '加班日期：加班单与弹性调休使用';
COMMENT ON COLUMN plugin_linapro_attend_document."ot_hours"      IS '加班小时数（向下取整）：弹性调休使用';
COMMENT ON COLUMN plugin_linapro_attend_document."ot_comp"       IS '加班补偿：1=加班费 2=调休 3=两者都要；非加班单为 0';
COMMENT ON COLUMN plugin_linapro_attend_document."reason"        IS '请假 / 加班事由';
COMMENT ON COLUMN plugin_linapro_attend_document."attachments"   IS '附件与图片：飞书审批文件 code 与文件名的 JSON 数组';
COMMENT ON COLUMN plugin_linapro_attend_document."app_id"        IS '提交审批使用的飞书应用 app_id';
COMMENT ON COLUMN plugin_linapro_attend_document."instance_code" IS '飞书审批实例 code；创建成功后回填';

CREATE UNIQUE INDEX IF NOT EXISTS uk_plugin_linapro_attend_document_no
    ON plugin_linapro_attend_document ("tenant_id", "doc_no");
-- 审批事件没有 uuid 时按实例 code 回查单据；未回填的空串不参与唯一约束。
CREATE UNIQUE INDEX IF NOT EXISTS uk_plugin_linapro_attend_document_instance
    ON plugin_linapro_attend_document ("instance_code") WHERE "instance_code" <> '';
-- 员工端「我的单据」：按人按创建时间倒序。
CREATE INDEX IF NOT EXISTS idx_plugin_linapro_attend_document_emp
    ON plugin_linapro_attend_document ("tenant_id", "emp_id", "created_at");
-- 管理端按状态筛选（待审批队列、已通过单据）。
CREATE INDEX IF NOT EXISTS idx_plugin_linapro_attend_document_status
    ON plugin_linapro_attend_document ("tenant_id", "status");
-- 判定按「员工 + 时间区间」批量取请假 / 弹性调休单据（任务 5.5），一批只查一次；
-- 提交时的时间重叠校验（design D17）也走这一条。
CREATE INDEX IF NOT EXISTS idx_plugin_linapro_attend_document_emp_time
    ON plugin_linapro_attend_document ("tenant_id", "emp_id", "start_time");

-- ============================================================================
-- 7. leave_balance：年假 / 病假余额台账（不写回飞书假勤，design D19）
-- ============================================================================
-- 一行是一个有效期内的额度：年假按入职周年一期、单位天；病假按考勤周期一期、单位小时。
-- 调休不在本表（见 comp_grant）。剩余 = granted + adjust − used − 预占（leave_deduction 中状态为预占的 amount 之和）。
CREATE TABLE IF NOT EXISTS plugin_linapro_attend_leave_balance (
    "id"          BIGINT       GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    "tenant_id"   INT          NOT NULL DEFAULT 0,
    "emp_id"      BIGINT       NOT NULL DEFAULT 0,
    -- 假期类型：1=年假 2=病假（字典 linapro_attend_leave_type）。
    "leave_type"  SMALLINT     NOT NULL DEFAULT 0,
    -- 有效期起止（含两端）；提交时取覆盖请假开始日的那一行。
    "valid_from"  DATE         NOT NULL,
    "valid_to"    DATE         NOT NULL,
    -- 发放额度、人工调整额度（可为负）与已用额度；单位由假期类型决定（年假天、病假小时）。
    "granted"     NUMERIC(8,2) NOT NULL DEFAULT 0,
    "adjust"      NUMERIC(8,2) NOT NULL DEFAULT 0,
    "used"        NUMERIC(8,2) NOT NULL DEFAULT 0,
    "remark"      VARCHAR(512) NOT NULL DEFAULT '',
    "created_at"  TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "updated_at"  TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP
);

COMMENT ON TABLE  plugin_linapro_attend_leave_balance IS '年假 / 病假余额台账：按员工 + 假期类型 + 有效期结算，不写回飞书';
COMMENT ON COLUMN plugin_linapro_attend_leave_balance."emp_id"     IS '员工内部 EmpID';
COMMENT ON COLUMN plugin_linapro_attend_leave_balance."leave_type" IS '假期类型：1=年假 2=病假';
COMMENT ON COLUMN plugin_linapro_attend_leave_balance."valid_from" IS '有效期起始（含）：年假为入职周年日，病假为考勤周期起始日';
COMMENT ON COLUMN plugin_linapro_attend_leave_balance."valid_to"   IS '有效期结束（含）';
COMMENT ON COLUMN plugin_linapro_attend_leave_balance."granted"    IS '发放额度；单位随假期类型（年假天、病假小时）';
COMMENT ON COLUMN plugin_linapro_attend_leave_balance."adjust"     IS '人工调整额度，可为负；单位同上';
COMMENT ON COLUMN plugin_linapro_attend_leave_balance."used"       IS '已用额度，审批通过时累加、撤销时减回；单位同上';
COMMENT ON COLUMN plugin_linapro_attend_leave_balance."remark"     IS '台账备注（发放与调整原因）';

-- 发放按 (租户, 员工, 类型, 有效期起始) upsert；提交时「取覆盖某日的那一行」也走这条（前缀 + valid_from 范围）。
CREATE UNIQUE INDEX IF NOT EXISTS uk_plugin_linapro_attend_balance_emp_type_from
    ON plugin_linapro_attend_leave_balance ("tenant_id", "emp_id", "leave_type", "valid_from");

-- ============================================================================
-- 7a. comp_grant：调休额度（单位天，design D19）
-- ============================================================================
-- 加班单审批通过且补偿含调休时自动发放一笔；HR 也可手工发放（source_doc_no 为空）。
-- 「已过期」不存状态：按 status=1 AND expire_at < 当前日期 判定（决策 25）。
-- 只能展期一次：extended_at 非空即已展期，没有 extended_times 列（决策 24、31）。
CREATE TABLE IF NOT EXISTS plugin_linapro_attend_comp_grant (
    "id"            BIGINT       GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    "tenant_id"     INT          NOT NULL DEFAULT 0,
    "emp_id"        BIGINT       NOT NULL DEFAULT 0,
    -- 来源加班单号；手工发放为空串。
    "source_doc_no" VARCHAR(64)  NOT NULL DEFAULT '',
    "days"          NUMERIC(8,2) NOT NULL DEFAULT 0,
    "used_days"     NUMERIC(8,2) NOT NULL DEFAULT 0,
    "valid_from"    DATE         NOT NULL,
    -- 当前到期日（含）；展期后改写。
    "expire_at"     DATE         NOT NULL,
    -- 发放时算出的到期日，之后不变。
    "original_expire_at" DATE    NOT NULL,
    -- 展期时间；为空表示未展期。
    "extended_at"   TIMESTAMPTZ,
    -- 状态：1=正常 2=已作废（字典 linapro_attend_comp_grant_status）。
    "status"        SMALLINT     NOT NULL DEFAULT 1,
    "remark"        VARCHAR(512) NOT NULL DEFAULT '',
    "created_at"    TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "updated_at"    TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP
);

COMMENT ON TABLE  plugin_linapro_attend_comp_grant IS '调休额度：加班通过自动发放或 HR 手工发放；已过期按到期日判定不存状态';
COMMENT ON COLUMN plugin_linapro_attend_comp_grant."emp_id"             IS '员工内部 EmpID';
COMMENT ON COLUMN plugin_linapro_attend_comp_grant."source_doc_no"      IS '来源加班单号；手工发放为空';
COMMENT ON COLUMN plugin_linapro_attend_comp_grant."days"               IS '额度（天），最小 0.5';
COMMENT ON COLUMN plugin_linapro_attend_comp_grant."used_days"          IS '已用（天），调休请假通过时累加、撤销时减回';
COMMENT ON COLUMN plugin_linapro_attend_comp_grant."valid_from"         IS '有效期起始：加班日次日';
COMMENT ON COLUMN plugin_linapro_attend_comp_grant."expire_at"          IS '当前到期日（含），展期后改写';
COMMENT ON COLUMN plugin_linapro_attend_comp_grant."original_expire_at" IS '发放时算出的到期日，之后不变';
COMMENT ON COLUMN plugin_linapro_attend_comp_grant."extended_at"        IS '展期时间；为空表示未展期（只能展期一次）';
COMMENT ON COLUMN plugin_linapro_attend_comp_grant."status"             IS '状态：1=正常 2=已作废';
COMMENT ON COLUMN plugin_linapro_attend_comp_grant."remark"             IS '备注';

-- 员工可选额度与过期判断：按 (租户, 员工, 状态, 到期日) 过滤。
CREATE INDEX IF NOT EXISTS idx_plugin_linapro_attend_comp_grant_emp
    ON plugin_linapro_attend_comp_grant ("tenant_id", "emp_id", "status", "expire_at");
-- 同一加班单只发放一笔；手工发放（空串）不参与约束。
CREATE UNIQUE INDEX IF NOT EXISTS uk_plugin_linapro_attend_comp_grant_source
    ON plugin_linapro_attend_comp_grant ("tenant_id", "source_doc_no") WHERE "source_doc_no" <> '';

-- ============================================================================
-- 7b. leave_deduction：请假扣减（预占 / 已扣，design D19）
-- ============================================================================
-- 一张需要扣额度的请假单一行：提交时插「预占」，审批通过同事务改「已扣」，拒绝 / 撤回删行，
-- 撤销已通过单据按它退还后删行。单据表不加任何额度列（决策 27）。
CREATE TABLE IF NOT EXISTS plugin_linapro_attend_leave_deduction (
    "id"          BIGINT       GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    "tenant_id"   INT          NOT NULL DEFAULT 0,
    "doc_no"      VARCHAR(64)  NOT NULL,
    -- 假期类型：1=年假 2=病假 3=调休；决定 source_id 指向哪张表、amount 的单位。
    "leave_type"  SMALLINT     NOT NULL DEFAULT 0,
    -- 年假 / 病假指 leave_balance.id，调休指 comp_grant.id。
    "source_id"   BIGINT       NOT NULL DEFAULT 0,
    -- 扣减数量；单位随假期类型（年假 / 调休天，病假小时）。
    "amount"      NUMERIC(8,2) NOT NULL DEFAULT 0,
    -- 状态：1=预占 2=已扣（字典 linapro_attend_deduction_status）。
    "status"      SMALLINT     NOT NULL DEFAULT 1,
    "created_at"  TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "updated_at"  TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP
);

COMMENT ON TABLE  plugin_linapro_attend_leave_deduction IS '请假扣减：一张单一行，预占计入余额，通过时改已扣';
COMMENT ON COLUMN plugin_linapro_attend_leave_deduction."doc_no"     IS '请假单号，与单据一一对应';
COMMENT ON COLUMN plugin_linapro_attend_leave_deduction."leave_type" IS '假期类型：1=年假 2=病假 3=调休';
COMMENT ON COLUMN plugin_linapro_attend_leave_deduction."source_id"  IS '额度行 id：年假 / 病假指 leave_balance.id，调休指 comp_grant.id';
COMMENT ON COLUMN plugin_linapro_attend_leave_deduction."amount"     IS '扣减数量；单位随假期类型';
COMMENT ON COLUMN plugin_linapro_attend_leave_deduction."status"     IS '状态：1=预占 2=已扣';

CREATE UNIQUE INDEX IF NOT EXISTS uk_plugin_linapro_attend_deduction_doc
    ON plugin_linapro_attend_leave_deduction ("tenant_id", "doc_no");
-- 按额度行汇总预占：剩余额度 = 额度 − 已用 − 同一 source_id 下预占之和。
CREATE INDEX IF NOT EXISTS idx_plugin_linapro_attend_deduction_source
    ON plugin_linapro_attend_leave_deduction ("source_id", "leave_type", "status");

-- ============================================================================
-- 8. emp_ext：员工扩展信息（公司主体 / 工作室 / 考勤分析部门 / 毕业 / 调动）
-- ============================================================================
-- 一期不含手机号（手机号单独在 notify_recipient 表维护）。
CREATE TABLE IF NOT EXISTS plugin_linapro_attend_emp_ext (
    "id"          BIGINT       GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    "tenant_id"   INT          NOT NULL DEFAULT 0,
    "emp_id"      BIGINT       NOT NULL,
    "company_entity"    VARCHAR(128) NOT NULL DEFAULT '',
    "studio"            VARCHAR(128) NOT NULL DEFAULT '',
    -- 考勤分析部门：与飞书考勤组绑定部门不同，仅用于本地报表分组。
    "attend_dept"       VARCHAR(128) NOT NULL DEFAULT '',
    "is_graduated"      SMALLINT     NOT NULL DEFAULT 0,
    "graduated_at"      DATE,
    -- 调动记录：调出 / 调入部门与调动日期。
    "transfer_from_dept" VARCHAR(128) NOT NULL DEFAULT '',
    "transfer_to_dept"   VARCHAR(128) NOT NULL DEFAULT '',
    "transfer_at"        DATE,
    "remark"      VARCHAR(512) NOT NULL DEFAULT '',
    "created_at"  TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "updated_at"  TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "deleted_at"  TIMESTAMPTZ
);

COMMENT ON TABLE  plugin_linapro_attend_emp_ext IS '员工扩展信息：公司主体、工作室、考勤分析部门、毕业与调动；由导入维护';
COMMENT ON COLUMN plugin_linapro_attend_emp_ext."emp_id"             IS '员工内部 EmpID';
COMMENT ON COLUMN plugin_linapro_attend_emp_ext."company_entity"     IS '公司主体';
COMMENT ON COLUMN plugin_linapro_attend_emp_ext."studio"             IS '所属工作室';
COMMENT ON COLUMN plugin_linapro_attend_emp_ext."attend_dept"        IS '考勤分析部门，仅用于本地报表分组';
COMMENT ON COLUMN plugin_linapro_attend_emp_ext."is_graduated"       IS '是否已毕业/离职：0=否 1=是';
COMMENT ON COLUMN plugin_linapro_attend_emp_ext."graduated_at"       IS '毕业/离职日期';
COMMENT ON COLUMN plugin_linapro_attend_emp_ext."transfer_from_dept" IS '调动前部门';
COMMENT ON COLUMN plugin_linapro_attend_emp_ext."transfer_to_dept"   IS '调动后部门';
COMMENT ON COLUMN plugin_linapro_attend_emp_ext."transfer_at"        IS '调动日期';
COMMENT ON COLUMN plugin_linapro_attend_emp_ext."remark"             IS '备注';

CREATE UNIQUE INDEX IF NOT EXISTS uk_plugin_linapro_attend_emp_ext_emp
    ON plugin_linapro_attend_emp_ext ("tenant_id", "emp_id");

-- ============================================================================
-- 9. notify_recipient：提醒收信人配置（短信手机号与提醒时间）
-- ============================================================================
-- 手机号不从飞书接口获取，只读本表（design D12）。
CREATE TABLE IF NOT EXISTS plugin_linapro_attend_notify_recipient (
    "id"          BIGINT       GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    "tenant_id"   INT          NOT NULL DEFAULT 0,
    "emp_id"      BIGINT       NOT NULL,
    "employee_no" VARCHAR(64)  NOT NULL DEFAULT '',
    "employee_name" VARCHAR(128) NOT NULL DEFAULT '',
    -- 短信收信手机号；为空表示该员工不接收短信提醒（跳过并记日志）。
    "phone"       VARCHAR(32)  NOT NULL DEFAULT '',
    -- 是否启用短信提醒：0=停用 1=启用。
    "enabled"     SMALLINT     NOT NULL DEFAULT 1,
    -- 漏打卡提醒时间点，格式 HH:mm；为空取租户配置默认值。
    "notify_time" VARCHAR(8)   NOT NULL DEFAULT '',
    "remark"      VARCHAR(512) NOT NULL DEFAULT '',
    "created_at"  TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "updated_at"  TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "deleted_at"  TIMESTAMPTZ
);

COMMENT ON TABLE  plugin_linapro_attend_notify_recipient IS '提醒收信人配置：短信手机号与提醒时间，支持导入维护';
COMMENT ON COLUMN plugin_linapro_attend_notify_recipient."emp_id"        IS '员工内部 EmpID';
COMMENT ON COLUMN plugin_linapro_attend_notify_recipient."employee_no"  IS '工号';
COMMENT ON COLUMN plugin_linapro_attend_notify_recipient."employee_name" IS '姓名，导入时保留原文';
COMMENT ON COLUMN plugin_linapro_attend_notify_recipient."phone"        IS '短信收信手机号；为空表示不接收短信提醒';
COMMENT ON COLUMN plugin_linapro_attend_notify_recipient."enabled"      IS '是否启用短信提醒：0=停用 1=启用';
COMMENT ON COLUMN plugin_linapro_attend_notify_recipient."notify_time"  IS '漏打卡提醒时间点 HH:mm；为空取租户配置默认值';
COMMENT ON COLUMN plugin_linapro_attend_notify_recipient."remark"       IS '备注';

CREATE UNIQUE INDEX IF NOT EXISTS uk_plugin_linapro_attend_recipient_emp
    ON plugin_linapro_attend_notify_recipient ("tenant_id", "emp_id");

-- ============================================================================
-- 10. notify_log：提醒发送记录（发送幂等依据）
-- ============================================================================
CREATE TABLE IF NOT EXISTS plugin_linapro_attend_notify_log (
    "id"          BIGINT       GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    "tenant_id"   INT          NOT NULL DEFAULT 0,
    "emp_id"      BIGINT       NOT NULL,
    "work_date"   DATE         NOT NULL,
    -- 提醒类型：lack_punch=漏打卡 weekend_ot=周末加班未申请 punch=打卡提醒（取值由字典定义）。
    "notify_type" VARCHAR(32)  NOT NULL,
    -- 发送渠道：sms=LinkedSee 短信 lark=飞书推送。
    "channel"     VARCHAR(16)  NOT NULL DEFAULT '',
    -- 发送状态：1=成功 0=失败；失败保存原因便于排查。
    "status"      SMALLINT     NOT NULL DEFAULT 0,
    "fail_reason" VARCHAR(512) NOT NULL DEFAULT '',
    "created_at"  TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "updated_at"  TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP
);

COMMENT ON TABLE  plugin_linapro_attend_notify_log IS '提醒发送记录：同一员工同一考勤日同一类型只发送一次';
COMMENT ON COLUMN plugin_linapro_attend_notify_log."emp_id"      IS '员工内部 EmpID';
COMMENT ON COLUMN plugin_linapro_attend_notify_log."work_date"   IS '提醒对应的考勤日';
COMMENT ON COLUMN plugin_linapro_attend_notify_log."notify_type" IS '提醒类型：lack_punch=漏打卡 weekend_ot=周末加班未申请 punch=打卡提醒';
COMMENT ON COLUMN plugin_linapro_attend_notify_log."channel"     IS '发送渠道：sms=LinkedSee 短信 lark=飞书推送';
COMMENT ON COLUMN plugin_linapro_attend_notify_log."status"      IS '发送状态：1=成功 0=失败';
COMMENT ON COLUMN plugin_linapro_attend_notify_log."fail_reason" IS '失败原因';

-- 发送前查重与唯一键挡重复执行，是提醒幂等的唯一依据。
CREATE UNIQUE INDEX IF NOT EXISTS uk_plugin_linapro_attend_notify_log_once
    ON plugin_linapro_attend_notify_log ("tenant_id", "emp_id", "work_date", "notify_type");
-- 运维按日期排查当日发送情况。
CREATE INDEX IF NOT EXISTS idx_plugin_linapro_attend_notify_log_date
    ON plugin_linapro_attend_notify_log ("tenant_id", "work_date", "notify_type");

-- ============================================================================
-- 11. 平台级默认配置（sys_config）
-- ============================================================================
-- 考勤周期起始日（design D6 / D14）：租户管理员在「参数设置」页对它「创建租户覆盖」
-- 即可得到本租户的值；没有租户行时宿主回落平台行。
-- 幂等依据是宿主 sys_config 的唯一索引 uk_sys_config_tenant_key(tenant_id, key)，
-- 因此可以放心用 ON CONFLICT DO NOTHING；不写自增 id。
INSERT INTO sys_config ("tenant_id", "name", "key", "value", "value_type", "is_builtin", "system_manageable", "remark")
VALUES (0, '考勤周期起始日', 'plugin.linapro-attend.cycle_start_day', '26', 'number', 1, 1,
        '考勤周期从每月该日开始（默认 26 日即上月 26 日至本月 25 日），周期名取结束月份；取值范围 1~28')
ON CONFLICT ("tenant_id", "key") DO NOTHING;

-- 飞书审批定义 code（design D9 / D14，2026-11-24 决策 15）：平台级一行，按飞书应用分组，
-- 每个应用三张审批定义（请假 / 加班 / 弹性调休）。控件 id 不配置，提交时按控件名称查审批定义。
-- 只读平台行，不做租户覆盖；初始值为空对象，上线前由运维在「参数设置」页填写，
-- 例如 {"cli_xxx": {"leave": "<code>", "ot": "<code>", "flex_rest": "<code>"}}。
INSERT INTO sys_config ("tenant_id", "name", "key", "value", "value_type", "is_builtin", "system_manageable", "remark")
VALUES (0, '考勤飞书审批定义', 'plugin.linapro-attend.approval', '{}', 'json', 1, 1,
        '按飞书应用 app_id 分组的审批定义 code：{"<app_id>": {"leave": "<code>", "ot": "<code>", "flex_rest": "<code>"}}；缺某应用或某类单据时该类单据无法提交')
ON CONFLICT ("tenant_id", "key") DO NOTHING;

-- ============================================================================
-- 12. 字典种子数据（design D13：判定状态、单据类型、单据状态、假期类型、提醒类型、
--     流水类型、排班状态、处理状态、加班补偿、调休额度状态、扣减状态共 11 类）
--     单据相关枚举（单据类型 / 状态 / 假期类型 / 加班补偿 / 调休额度状态 / 扣减状态）一律存数字
--     （2026-11-24 决策 2），字典 value 写数字字符串。
-- ============================================================================
-- 数据分类：Seed DML（系统运行必需），与 mock-data/ 下的演示数据分开维护。
-- 幂等：全部 ON CONFLICT DO NOTHING。sys_dict_type 的冲突依据是字典类型唯一键，
--       sys_dict_data 的冲突依据是 (dict_type, value) 唯一键；不显式写自增 id。
-- 可编辑性：is_builtin=1 时宿主禁止删除、也禁止删除其内置字典数据；插件自有枚举需要在
--           后台增删时，运维先在字典管理页取消内置标记。
-- ============================================================================
-- 字典类型
-- ============================================================================
INSERT INTO sys_dict_type ("tenant_id", "name", "type", "status", "is_builtin", "remark", "created_at", "updated_at")
VALUES (0, '考勤判定状态', 'linapro_attend_status', 1, 1, '每日考勤记录上下班两端的判定状态；请假不是判定状态，单据覆盖另列记录', NOW(), NOW())
ON CONFLICT DO NOTHING;

INSERT INTO sys_dict_type ("tenant_id", "name", "type", "status", "is_builtin", "remark", "created_at", "updated_at")
VALUES (0, '考勤单据类型', 'linapro_attend_doc_type', 1, 1, '请假 / 加班 / 弹性调休单据类型', NOW(), NOW())
ON CONFLICT DO NOTHING;

INSERT INTO sys_dict_type ("tenant_id", "name", "type", "status", "is_builtin", "remark", "created_at", "updated_at")
VALUES (0, '考勤单据状态', 'linapro_attend_doc_status', 1, 1, '单据审批状态', NOW(), NOW())
ON CONFLICT DO NOTHING;

INSERT INTO sys_dict_type ("tenant_id", "name", "type", "status", "is_builtin", "remark", "created_at", "updated_at")
VALUES (0, '考勤假期类型', 'linapro_attend_leave_type', 1, 1, '本地假期余额台账使用的假期类型', NOW(), NOW())
ON CONFLICT DO NOTHING;

INSERT INTO sys_dict_type ("tenant_id", "name", "type", "status", "is_builtin", "remark", "created_at", "updated_at")
VALUES (0, '考勤提醒类型', 'linapro_attend_notify_type', 1, 1, '打卡提醒与短信提醒类型', NOW(), NOW())
ON CONFLICT DO NOTHING;

INSERT INTO sys_dict_type ("tenant_id", "name", "type", "status", "is_builtin", "remark", "created_at", "updated_at")
VALUES (0, '考勤流水类型', 'linapro_attend_flow_type', 1, 1, '本人打卡与飞书原生补卡', NOW(), NOW())
ON CONFLICT DO NOTHING;

INSERT INTO sys_dict_type ("tenant_id", "name", "type", "status", "is_builtin", "remark", "created_at", "updated_at")
VALUES (0, '考勤排班状态', 'linapro_attend_schedule_status', 1, 1, '有班次 / 休息日 / 未排班', NOW(), NOW())
ON CONFLICT DO NOTHING;

INSERT INTO sys_dict_type ("tenant_id", "name", "type", "status", "is_builtin", "remark", "created_at", "updated_at")
VALUES (0, '考勤处理状态', 'linapro_attend_process_status', 1, 1, '每日记录的处理状态，供每日对账判断是否重算', NOW(), NOW())
ON CONFLICT DO NOTHING;

INSERT INTO sys_dict_type ("tenant_id", "name", "type", "status", "is_builtin", "remark", "created_at", "updated_at")
VALUES (0, '考勤加班补偿', 'linapro_attend_ot_comp', 1, 1, '加班单的补偿方式；两者都要仅用于法定节假日加班', NOW(), NOW())
ON CONFLICT DO NOTHING;

INSERT INTO sys_dict_type ("tenant_id", "name", "type", "status", "is_builtin", "remark", "created_at", "updated_at")
VALUES (0, '考勤调休额度状态', 'linapro_attend_comp_grant_status', 1, 1, '调休额度状态；已过期按到期日判定不存状态', NOW(), NOW())
ON CONFLICT DO NOTHING;

INSERT INTO sys_dict_type ("tenant_id", "name", "type", "status", "is_builtin", "remark", "created_at", "updated_at")
VALUES (0, '考勤请假扣减状态', 'linapro_attend_deduction_status', 1, 1, '请假扣减记录状态：预占 / 已扣', NOW(), NOW())
ON CONFLICT DO NOTHING;

-- ============================================================================
-- 字典数据：考勤判定状态 linapro_attend_status
-- ============================================================================
-- 「请假」不在本字典内：单据覆盖记在 check_in_leave_type / check_out_leave_type，取值复用
-- linapro_attend_doc_type（design D13）。没有「未打卡」：与缺卡合并，用打卡时间是否为空区分。
INSERT INTO sys_dict_data ("tenant_id", "dict_type", "label", "value", "sort", "tag_style", "status", "is_builtin", "created_at", "updated_at")
VALUES
    (0, 'linapro_attend_status', '未判定',   '0', 0, 'default', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_status', '正常',     '1', 1, 'success', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_status', '迟到',     '2', 2, 'warning', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_status', '严重迟到', '3', 3, 'danger',  1, 1, NOW(), NOW()),
    (0, 'linapro_attend_status', '早退',     '4', 4, 'warning', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_status', '缺卡',     '5', 5, 'danger',  1, 1, NOW(), NOW()),
    (0, 'linapro_attend_status', '休息',     '6', 6, 'info',    1, 1, NOW(), NOW()),
    (0, 'linapro_attend_status', '未排班',   '7', 7, 'info',    1, 1, NOW(), NOW())
ON CONFLICT DO NOTHING;

-- ============================================================================
-- 字典数据：单据类型 linapro_attend_doc_type
-- ============================================================================
-- 补卡不在本字典内：补卡走飞书原生，不产生本地单据（design D8）。
-- 弹性调休只调整当日判定、不扣任何余额（design D9、D13，任务 5.5）。
INSERT INTO sys_dict_data ("tenant_id", "dict_type", "label", "value", "sort", "tag_style", "status", "is_builtin", "created_at", "updated_at")
VALUES
    (0, 'linapro_attend_doc_type', '请假',     '1', 1, 'primary', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_doc_type', '加班',     '2', 2, 'warning', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_doc_type', '弹性调休', '3', 3, 'info',    1, 1, NOW(), NOW())
ON CONFLICT DO NOTHING;

-- ============================================================================
-- 字典数据：单据状态 linapro_attend_doc_status
-- ============================================================================
INSERT INTO sys_dict_data ("tenant_id", "dict_type", "label", "value", "sort", "tag_style", "status", "is_builtin", "created_at", "updated_at")
VALUES
    (0, 'linapro_attend_doc_status', '审批中', '1', 1, 'warning', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_doc_status', '已通过', '2', 2, 'success', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_doc_status', '已拒绝', '3', 3, 'danger',  1, 1, NOW(), NOW()),
    (0, 'linapro_attend_doc_status', '已撤回', '4', 4, 'info',    1, 1, NOW(), NOW()),
    (0, 'linapro_attend_doc_status', '已撤销', '5', 5, 'info',    1, 1, NOW(), NOW())
ON CONFLICT DO NOTHING;

-- ============================================================================
-- 字典数据：假期类型 linapro_attend_leave_type
-- ============================================================================
INSERT INTO sys_dict_data ("tenant_id", "dict_type", "label", "value", "sort", "tag_style", "status", "is_builtin", "created_at", "updated_at")
VALUES
    (0, 'linapro_attend_leave_type', '年假',   '1', 1, 'primary', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_leave_type', '病假',   '2', 2, 'warning', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_leave_type', '调休',   '3', 3, 'info',    1, 1, NOW(), NOW()),
    (0, 'linapro_attend_leave_type', '事假',   '4', 4, 'default', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_leave_type', '婚假',   '5', 5, 'success', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_leave_type', '陪产假', '6', 6, 'success', 1, 1, NOW(), NOW())
ON CONFLICT DO NOTHING;

-- ============================================================================
-- 字典数据：加班补偿 linapro_attend_ot_comp
-- ============================================================================
-- 普通加班员工二选一（1 / 2），员工端不提供 3；法定节假日加班固定为 3（design D9，决策 29）。
INSERT INTO sys_dict_data ("tenant_id", "dict_type", "label", "value", "sort", "tag_style", "status", "is_builtin", "created_at", "updated_at")
VALUES
    (0, 'linapro_attend_ot_comp', '加班费',   '1', 1, 'primary', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_ot_comp', '调休',     '2', 2, 'info',    1, 1, NOW(), NOW()),
    (0, 'linapro_attend_ot_comp', '两者都要', '3', 3, 'warning', 1, 1, NOW(), NOW())
ON CONFLICT DO NOTHING;

-- ============================================================================
-- 字典数据：调休额度状态 linapro_attend_comp_grant_status
-- ============================================================================
-- 「已过期」不在字典内：按 status=1 AND expire_at < 当前日期 判定（决策 25）。
INSERT INTO sys_dict_data ("tenant_id", "dict_type", "label", "value", "sort", "tag_style", "status", "is_builtin", "created_at", "updated_at")
VALUES
    (0, 'linapro_attend_comp_grant_status', '正常',   '1', 1, 'success', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_comp_grant_status', '已作废', '2', 2, 'info',    1, 1, NOW(), NOW())
ON CONFLICT DO NOTHING;

-- ============================================================================
-- 字典数据：请假扣减状态 linapro_attend_deduction_status
-- ============================================================================
INSERT INTO sys_dict_data ("tenant_id", "dict_type", "label", "value", "sort", "tag_style", "status", "is_builtin", "created_at", "updated_at")
VALUES
    (0, 'linapro_attend_deduction_status', '预占', '1', 1, 'warning', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_deduction_status', '已扣', '2', 2, 'success', 1, 1, NOW(), NOW())
ON CONFLICT DO NOTHING;

-- ============================================================================
-- 字典数据：提醒类型 linapro_attend_notify_type
-- ============================================================================
INSERT INTO sys_dict_data ("tenant_id", "dict_type", "label", "value", "sort", "tag_style", "status", "is_builtin", "created_at", "updated_at")
VALUES
    (0, 'linapro_attend_notify_type', '打卡提醒',         'punch',      1, 'primary', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_notify_type', '漏打卡提醒',       'lack_punch', 2, 'danger',  1, 1, NOW(), NOW()),
    (0, 'linapro_attend_notify_type', '周末加班未申请提醒', 'weekend_ot', 3, 'warning', 1, 1, NOW(), NOW())
ON CONFLICT DO NOTHING;

-- ============================================================================
-- 字典数据：流水类型 linapro_attend_flow_type
-- ============================================================================
-- 取值与飞书流水 type 字段一致，便于原样落库与对照。
INSERT INTO sys_dict_data ("tenant_id", "dict_type", "label", "value", "sort", "tag_style", "status", "is_builtin", "created_at", "updated_at")
VALUES
    (0, 'linapro_attend_flow_type', '本人打卡', '0', 1, 'primary', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_flow_type', '补卡',     '2', 2, 'warning', 1, 1, NOW(), NOW())
ON CONFLICT DO NOTHING;

-- ============================================================================
-- 字典数据：排班状态 linapro_attend_schedule_status
-- ============================================================================
-- 「未排班」不能当成「休息日」：排班制员工某天没排班时，不参与缺卡计算。
INSERT INTO sys_dict_data ("tenant_id", "dict_type", "label", "value", "sort", "tag_style", "status", "is_builtin", "created_at", "updated_at")
VALUES
    (0, 'linapro_attend_schedule_status', '有班次', '1', 1, 'success', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_schedule_status', '休息日', '2', 2, 'info',    1, 1, NOW(), NOW()),
    (0, 'linapro_attend_schedule_status', '未排班', '3', 3, 'warning', 1, 1, NOW(), NOW())
ON CONFLICT DO NOTHING;

-- ============================================================================
-- 字典数据：处理状态 linapro_attend_process_status
-- ============================================================================
INSERT INTO sys_dict_data ("tenant_id", "dict_type", "label", "value", "sort", "tag_style", "status", "is_builtin", "created_at", "updated_at")
VALUES
    (0, 'linapro_attend_process_status', '待处理', '0', 1, 'warning', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_process_status', '已完成', '1', 2, 'success', 1, 1, NOW(), NOW()),
    (0, 'linapro_attend_process_status', '失败',   '2', 3, 'danger',  1, 1, NOW(), NOW())
ON CONFLICT DO NOTHING;
