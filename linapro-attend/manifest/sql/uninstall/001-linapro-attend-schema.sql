-- ------------------------------------------------------------
-- 001 linapro-attend uninstall SQL file
-- 001 linapro-attend 卸载 SQL 文件
-- ------------------------------------------------------------
-- 按项目约定，卸载 SQL 位于 manifest/sql/uninstall/，由宿主在用户选择「清理插件数据」时执行。
--
-- 是否删表的判断（本插件结论：全部删除）：
--   本插件的 12 张表都是「飞书数据的本地派生 + 本地业务记录」，没有跨插件共享的契约数据，
--   也没有不可再生的唯一副本：
--   - flow / daily / group / shift：可从飞书重拉重算（管理端「按日期区间重拉」入口）；
--   - holiday：可由 mock-data/01_holiday_2026.sql 与 HR 的周期编辑重建；
--   - document / leave_balance / comp_grant / leave_deduction：属本地业务数据，卸载即终止该能力，保留也无入口可用；
--   - emp_ext / notify_recipient / notify_log：人工导入或配置数据，卸载后保留会造成
--     「重装即恢复」的错觉。
--   与 linapro-lark-push 不同（其 api_key 表保留，因为删掉会让对外推送接口整体失效），
--   本插件卸载不影响其它插件与宿主，因此全部 DROP。
--
-- 注意：宿主的卸载流程先执行插件清理钩子，再执行本文件；本文件只负责数据表。
-- 顺序按外键依赖无关（本插件不建外键），倒序删除便于阅读。
-- 全部带 IF EXISTS，可重复执行。
-- ------------------------------------------------------------

DROP TABLE IF EXISTS plugin_linapro_attend_notify_log;
DROP TABLE IF EXISTS plugin_linapro_attend_notify_recipient;
DROP TABLE IF EXISTS plugin_linapro_attend_emp_ext;
DROP TABLE IF EXISTS plugin_linapro_attend_leave_deduction;
DROP TABLE IF EXISTS plugin_linapro_attend_comp_grant;
DROP TABLE IF EXISTS plugin_linapro_attend_leave_balance;
DROP TABLE IF EXISTS plugin_linapro_attend_document;
DROP TABLE IF EXISTS plugin_linapro_attend_shift;
DROP TABLE IF EXISTS plugin_linapro_attend_group;
DROP TABLE IF EXISTS plugin_linapro_attend_holiday;
DROP TABLE IF EXISTS plugin_linapro_attend_daily;
DROP TABLE IF EXISTS plugin_linapro_attend_flow;

-- 字典类型与字典数据不在此删除：宿主字典表为多插件共享，且 is_builtin=1 的内置项
-- 已被宿主删除守卫保护。重装后 001-linapro-attend-schema.sql 会按 ON CONFLICT DO NOTHING 复用。

-- 插件注册的平台级默认配置按前缀删除；租户管理员创建的覆盖行同样以该前缀开头，
-- 一并删除，避免重装后残留旧值。字典行不在此删除（原因见上）。
DELETE FROM sys_config WHERE "key" LIKE 'plugin.linapro-attend.%';
