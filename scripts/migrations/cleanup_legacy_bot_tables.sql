-- 显式运维清理脚本（不在自动 migration 目录中，不会随启动执行）。
-- 旧 v1 Bot 链路已下线，这些表不再被任何服务读写；请先备份并完成 v2 验收，
-- 确认没有历史审计需求后再手工执行。
--
--   psql "$AIM_LOGIC_DSN" -f scripts/migrations/cleanup_legacy_bot_tables.sql
--
-- 注意：不删除 user_info 中 user_type='bot' 的历史用户，避免破坏历史消息外键/展示。
DROP TABLE IF EXISTS bot_token_permissions;
DROP TABLE IF EXISTS bot_event_actions;
DROP TABLE IF EXISTS bot_actions;
DROP TABLE IF EXISTS bot_tokens;
DROP TABLE IF EXISTS bot_webhooks;
DROP TABLE IF EXISTS user_bots;
