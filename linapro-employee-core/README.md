# linapro-employee-core

Provider-agnostic employee identity and authentication core, shared by the
attendance, survey, 360-evaluation and Lark-push plugins. Employees sign in via
Lark (Feishu); business data references the internal `EmpID` (never the Lark
`open_id`), so a future identity-provider switch (for example DingTalk) does
not touch business tables.

## What it owns

- **Employee table** — internal `EmpID` surrogate key, globally unique on live
  `moka_employee_no`, each row belonging to exactly one tenant (`tenant_id`);
  a company change migrates the row instead of creating another. `status` backs
  real-time offboarding. Moka HCM is the source of truth for whether an employee
  exists.
- **Lark identity mapping (`lark_identity`)** — `(lark_app_id, lark_open_id) →
  emp_id`, plus `lark_user_id` and `id_source` (`own` / `assoc`). One person
  across several Lark enterprises gets one row per identity, all pointing at the
  same `emp_id`. Only `own` rows can be used to sign in.
- **Department membership** — table and read model are kept but not populated
  yet; reserved for a future department source.
- **Write gateway** — `UpsertEmployee`, `MarkDeparted`, `UpsertLarkIdentity`.
  All writes to the employee and identity tables go through here.
- **Login and session** — `POST /emp/login` (Lark code exchange, rejects
  unregistered or departed employees, never auto-provisions) and `GET /emp/me`.
  Employee JWT uses an independent signing key, 2h TTL, no refresh. `EmpAuth()`
  verifies the token and re-checks `status` on every request, injecting
  `EmpContext{EmpID, TenantID}`.
- **Directory sync job** — pulls all employees from Moka, maps the company (the
  first segment of the Moka department path) to a tenant, then matches each
  configured Lark app's contacts by employee number to fill `lark_identity`, and
  reconciles departures.
- **Single-employee sync** — `empcap.SyncEmployeeByLarkOpenID` back-fills one
  employee on demand (for example a Lark contact onboarding event) instead of
  waiting for the hourly job: fetch by employee number from Moka, map company →
  tenant, upsert the profile and this app's own identity. It deliberately skips
  departure reconciliation, assoc identities and other apps' identities — those
  stay with the full sync.
- **`cap/empcap`** — the public contract other source plugins import via a
  go.mod `replace` directive: `EmpAuth()`, `EmpContext`, batch employee reads,
  person-field `open_id` resolution, and own-only push addressing.
- **Admin "Contacts → Employees" page** — paginated view of the synced roster
  (departed employees included), meant for diagnosing "why can't this person
  sign in / receive pushes". Only fields the sync never writes are editable:
  manual Lark identity bind/unbind and the linked system account. Name, employee
  number, tenant and employment status are owned by the Moka sync and read-only.
  There is **no create or delete**: a hand-made employee has no Moka employee
  number anchor, and a deleted one comes back on the next sync. Permission codes:
  `linapro-employee-core:employee:list` / `:query` / `:edit`.

## Configuration

| Key | Purpose |
|---|---|
| `plugin.linapro-employee-core.lark_apps` | Flat array of Lark apps: `app_id`, `secret_key`, optional `name` (admin display name; the UI falls back to `app_id` when empty), optional `assoc`, optional `identity_app_id` (see below) |
| `plugin.linapro-employee-core.emp_jwt_secret` | Employee JWT signing key; login and `EmpAuth` fail closed when missing |
| `plugin.linapro-employee-core.moka.*` | Moka HCM credentials used by the sync job |
| `plugin.linapro-employee-core.sync_interval_minutes` | Minute of each hour at which the sync job runs (default `0`) |
| sys_config `plugin.linapro-employee-core.company_tenant_map` | JSON `{"company name": tenant_id}`; the key is the first segment of the Moka department path (Moka has no separate company field). Shared by the full and the single-employee sync; sync aborts when empty |

`lark_apps` holds two kinds of apps, told apart by `identity_app_id`:

| Kind | `identity_app_id` | Behavior |
|---|---|---|
| Identity app | empty | Directory sync, writes `lark_identity`, listed in the admin "bind Lark identity" dropdown; login resolves the employee by `open_id` |
| Login app | an identity app's `app_id` | Used only for employee login (e.g. the "360 Assessment Assistant" web app); skipped by sync and the admin dropdown. Login exchanges the code with its own credentials, takes the `user_id`, and resolves the employee by (`identity_app_id`, `user_id`); an empty `user_id` is rejected |

`identity_app_id` must point to an identity app in the same list (not itself or
another login app), and `app_id` must be unique. Otherwise both login and sync
fail with `PLUGIN_EMPLOYEE_CORE_LARK_APPS_CONFIG_INVALID`. A login app needs the
"Obtain user ID" permission in the Lark console.

Secrets are never stored in the database. Message-push app credentials are not
here; they belong to `linapro-lark-push` (a push app may also be registered here
as a login app).

## What it does NOT own

Data permission / scope (each consumer decides what an employee may see), Lark
WS org-change events, the department data source, and the Lark ↔ org-core
department-tree mapping / manager subtree.

See `openspec/changes/linapro-employee-core/` for the full design.
