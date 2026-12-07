# linapro-attend

`linapro-attend` is the production attendance plugin for LinaPro. Feishu Attendance only collects punch flows, schedules, and approval flows. **Judgement, statistics, and documents are all computed locally** — the plugin does not rely on Feishu's own late / early / missing-punch results, and does not write punch judgements back to Feishu Attendance. Only approved leave is written back to Feishu Attendance (task 6.8).

English | [简体中文](README.zh-CN.md)

## Scope

| Capability | Description |
| --- | --- |
| Punch flow ingest | Receives `attendance.user_flow.created_v1` events from both Feishu apps and stores them idempotently by `record_id`. Each stored flow pushes a "pending attribution" marker to Redis; a worker runs once a minute, merges by employee, batches by app, and reads `user_tasks` to recompute locally |
| Employee onboarding | The same callback route receives `contact.user.created_v3`; the callback only verifies and parses it. In the background the plugin asks `linapro-employee-core` to sync the employee (retrying after 1, 5, and 15 minutes, then alerting), and on success prebuilds today's record for employees who must punch |
| Local judgement | Late, serious late, early leave, missing punch, no punch, and field-punch detection. Thresholds, punch windows, and rest segments always come from the Feishu shift snapshot |
| Holiday calendar | Per-tenant exception calendar organised by attendance cycle (26th of the previous month to the 25th of the current month), with a cycle list and whole-cycle overwrite save |
| Documents | Leave and overtime are created on the employee H5, approved in Feishu, and posted locally. Punch correction stays native to Feishu and is ingested as an ordinary flow |
| Summary and notify | Monthly summary (attendance days and anomaly counts), punch reminder through the `linapro-lark-push` attendance group, and SMS reminders for missing punches and unrequested weekend overtime |

Out of scope for phase one: writing overtime or judgements back to Feishu Attendance, export sheets, expected-attendance days and deductions, KPI, and scheduled full pulls.

## Layout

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

## Dependencies

| Plugin | Purpose | Behaviour when unavailable |
| --- | --- | --- |
| `linapro-employee-core` | Employee directory, `lark_identity(app_id, user_id) → emp_id` identity mapping, employee `empcap.EmpAuth()` | Employee routes are hidden; the admin side only shows already stored data |
| `linapro-lark-push` | Punch reminder through `push_groups.linapro-attend` (sent by the identity app) | Punch reminders are skipped and related settings are hidden, without errors |

Redis is configured in the plugin's own section (`plugin.linapro-attend.redis`) and is a **required dependency**: plugin registration fails when the address is empty. The pending-attribution queue and the per-employee document lock share one connection pool. If Redis fails at runtime, punch flows are still stored and real-time attribution is recovered by the nightly reconciliation; document submission that cannot acquire the lock is rejected with "document is being processed, please retry".

## Configuration

Feishu credentials and event Verification Tokens are registered once in the host `config.yaml` `_anchors` block, and referenced through YAML aliases:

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
    alert: *ops_alert # ops alerts (optional)
```

See `manifest/config/config.example.yaml` for the full structure. Any change to these values requires a host restart.

### Scheduled-job switches

All jobs are enabled by default. The switches are read once while jobs are registered, so changing them requires a host restart.

| Key | Default | Effect |
| --- | --- | --- |
| `jobs_enabled` | `true` | Master switch. When `false`, no job is declared (useful for local development); the plugin still loads and serves events, routes and manual repull |
| `prebuild_enabled` | `true` | Daily 00:05 attendance-day prebuild |
| `attribution_enabled` | `true` | Per-minute punch attribution worker |
| `settle_enabled` | `true` | Half-hourly window-close settlement |
| `refresh_enabled` | `true` | Half-hourly shift-snapshot refresh |
| `reconcile_enabled` | `true` | Daily 04:10 reconciliation |

Disabling one job only stops the host from scheduling it; punch event ingestion, routes and manual repull keep working.

Feishu approval definition codes are not in `config.yaml`: fill in the platform-level parameter `plugin.linapro-attend.approval` on the Parameter Settings page (JSON grouped by Feishu `app_id`, each group holding the `leave` / `ot` / `flex_rest` approval definitions). Control IDs are not configured; each submission looks them up by control name from the approval definition.

Feishu scopes: `attendance:rule:readonly` (groups and shifts), `attendance:task` (flows and `user_tasks`), `approval:instance` (creating approval instances and reading approval definitions), plus the contact scopes for reading user IDs and employment info (the onboarding event carries `user_id` and the employee number), and the `attendance.user_flow.created_v1`, employee onboarding (`contact.user.created_v3`), and approval instance status change (`approval_instance`) event subscriptions. Each app needs the plugin's callback route configured; Feishu allows at most two callback URLs per app.

**Leave, overtime and flexible-rest forms must use plain controls only, never Feishu leave controls** — the Feishu leave control deducts Feishu Attendance balances and conflicts with the local ledger. Feishu does not validate required fields, so required checks must be done locally.

## Tables

Every table is prefixed with `plugin_linapro_attend_` and carries `tenant_id`. Install SQL lives in `manifest/sql/`, dictionary seed data in `002-linapro-attend-dictionary.sql`, holiday calendar import data in `manifest/sql/mock-data/`, and uninstall SQL in `manifest/sql/uninstall/`.

All SQL is re-runnable (`IF NOT EXISTS` / `ON CONFLICT DO NOTHING`). The holiday calendar is an **exception table**: any date absent from it is treated as a normal working day.

## Development

```bash
# Generate DAO / DO / Entity inside the plugin (working directory is backend/)
make dao
```

`hack/config.yaml` holds `gfcli.gen.dao` with `tables` and `removePrefix`; the prefix must match the full plugin ID.

## Review checklist

- Tenant isolation, indexes, and unique keys match the design; unique keys double as idempotency keys
- Judgement reads only the shift snapshot, never Feishu's `check_in_result` / `check_out_result`
- The punch event callback has a 2 second processing ceiling; exceeding it returns a failure so Feishu retries
- The onboarding event never calls the employee sync inside the callback; sync and prebuild run in the background with their own retries instead of relying on Feishu redelivery
- List and summary endpoints assemble data in batches, never per row
