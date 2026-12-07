# linapro-attend

`linapro-attend` 是 LinaPro 的正式考勤插件。飞书假勤只负责采集打卡流水、排班与审批流；**判定、统计、单据全部在本地完成**，不依赖飞书自己的迟到 / 早退 / 缺卡结果，也不把打卡判定写回飞书假勤；只有审批通过的请假会写回飞书假勤（任务 6.8）。

[English](README.md) | 简体中文

## 能力边界

| 能力 | 说明 |
| --- | --- |
| 打卡流水接入 | 接收两个飞书应用的 `attendance.user_flow.created_v1` 事件，按 `record_id` 幂等落库；落库后向 Redis 写「待归属」标记，worker 每分钟一轮按人合并、按应用分组批量读 `user_tasks`，本地重算 |
| 员工入职 | 同一回调路由接收 `contact.user.created_v3`，回调只验签、解析；后台请 `linapro-employee-core` 同步该员工（失败按 1、5、15 分钟重试，仍失败告警），成功后为需打卡成员预建当天记录 |
| 本地判定 | 迟到、严重迟到、早退、缺卡、未打卡、外勤卡识别；阈值、打卡窗口、休息段一律取飞书班次快照 |
| 节假日日历 | 按租户、按考勤周期（上月 26 日至本月 25 日）维护**例外日期**，支持周期列表与整周期覆盖保存 |
| 单据 | 请假、加班在员工端 H5 发起 → 飞书审批 → 本地入账；补卡走飞书原生，仅按普通流水接入 |
| 汇总与提醒 | 月度汇总（出勤天数与各类异常次数）、打卡提醒（`linapro-lark-push` 考勤分组）、漏打卡与周末加班未申请短信提醒 |

一期**不做**：加班与判定结果写回飞书假勤、导出表、应出勤天数与扣款、KPI、定时全量拉取补偿。

## 目录结构

```text
linapro-attend/
  plugin.yaml
  plugin_embed.go
  Makefile
  backend/
    api/
    internal/
      controller/
      service/
      dao/
      model/do/
      model/entity/
    plugin.go
  frontend/
    pages/
  hack/
    config.yaml
    tests/e2e/
  manifest/
    config/
    sql/
      mock-data/
      uninstall/
```

## 依赖

| 插件 | 用途 | 不可用时 |
| --- | --- | --- |
| `linapro-employee-core` | 员工目录、`lark_identity(app_id, user_id) → emp_id` 身份映射、员工端 `empcap.EmpAuth()` 鉴权 | 员工端整体隐藏；管理端只显示已落库数据 |
| `linapro-lark-push` | 打卡提醒，走 `push_groups.linapro-attend` 考勤分组（用身份应用发送） | 打卡提醒跳过，页面隐藏相关配置，不报错 |

Redis 由插件配置段独立配置（`plugin.linapro-attend.redis`），是**必需依赖**：地址为空时插件注册直接失败。待归属队列与单据员工锁共用同一个连接池。运行中 Redis 故障时，打卡流水仍落库，实时归属由每日对账补算；单据提交抢不到锁时提示「单据正在处理，请稍后再试」。

## 配置

宿主 `config.yaml` 的 `_anchors` 登记飞书凭据与事件 Verification Token，插件段用 YAML 别名引用，凭据只写一遍：

```yaml
_anchors:
  attend_hegs_app_id: &attend_hegs_app_id "cli_xxx"
  attend_hegs_secret: &attend_hegs_secret "xxx"
  attend_hegs_verification_token: &attend_hegs_verification_token "xxx"

plugin:
  linapro-attend:
    lark_apps:
      - app_id: *attend_hegs_app_id
        secret_key: *attend_hegs_secret
        verification_token: *attend_hegs_verification_token
    redis:
      address: "127.0.0.1:6379"
      db: 0
    alert: *ops_alert # 运维告警（可选）
```

完整结构见 `manifest/config/config.example.yaml`。修改上述任一值都需要重启宿主。

### 定时任务开关

全部任务缺省开启。开关在任务注册阶段读取一次，修改后需要重启宿主。

| 配置键 | 缺省 | 作用 |
| --- | --- | --- |
| `jobs_enabled` | `true` | 总开关。置 `false` 时不声明任何定时任务（用于本地开发），插件本身仍加载，事件接入、路由与手动重拉照常工作 |
| `prebuild_enabled` | `true` | 考勤日预建（每天 00:05） |
| `attribution_enabled` | `true` | 打卡归属 worker（每分钟） |
| `settle_enabled` | `true` | 窗口关闭结算（每小时 :00 / :30） |
| `refresh_enabled` | `true` | 排班刷新（每小时 :15 / :45） |
| `reconcile_enabled` | `true` | 每日对账（每天 04:10） |

关闭单个任务只是不再向宿主声明它；打卡事件接入、路由与手动重拉不受影响。

飞书审批定义 code 不在 `config.yaml`：在「参数设置」页填写平台级参数 `plugin.linapro-attend.approval`（JSON，按飞书应用 `app_id` 分组，每组 `leave` / `ot` / `flex_rest` 三张审批定义）。控件 id 不配置，每次提交按控件名称查询审批定义。

飞书开放平台需要申请的权限：`attendance:rule:readonly`（考勤组与班次）、`attendance:task`（流水与 `user_tasks`）、`approval:instance`（创建审批实例、查询审批定义），以及「获取用户 user ID」「获取用户雇佣信息」（员工入职事件带出 `user_id` 与工号）；事件订阅 `attendance.user_flow.created_v1`、员工入职 `contact.user.created_v3` 与审批实例状态变更 `approval_instance`。两个应用各配置插件提供的回调路由，一个应用最多 2 个回调地址。

**请假 / 加班 / 弹性调休表单只用普通控件，不得使用飞书请假控件** —— 飞书请假控件会扣飞书假勤余额，与本地台账冲突。飞书侧不校验必填项，必填校验必须在本地完成。

## 数据表

全部以 `plugin_linapro_attend_` 为前缀并带 `tenant_id`。安装 SQL 在 `manifest/sql/`，字典种子数据在 `002-linapro-attend-dictionary.sql`，节假日日历导入数据在 `manifest/sql/mock-data/`，卸载 SQL 在 `manifest/sql/uninstall/`。

所有 SQL 均可重复执行（`IF NOT EXISTS` / `ON CONFLICT DO NOTHING`）。节假日日历为**例外表**：表里没有的日期视为正常工作日。

## 开发

```bash
# 在插件目录下生成 DAO / DO / Entity（工作目录固定为 backend/）
make dao
```

`hack/config.yaml` 的 `gfcli.gen.dao` 维护 `tables` 与 `removePrefix`，前缀必须与完整插件 ID 一致。

## 审查要点

- 业务表的租户隔离字段、索引与唯一键与设计一致，唯一键即幂等键
- 判定只读班次快照，不读飞书的 `check_in_result` / `check_out_result`
- 打卡事件回调整体处理有 2 秒超时上限，超时返回失败由飞书重推
- 员工入职事件在回调内不调用员工同步，同步与预建在后台执行并自行重试，不依赖飞书重推
- 列表与汇总接口使用批量装配，不按行回查员工、部门或班次
