-- 累计耗时最多的 20 条 SQL (make db-stats); 统计自上次重置或数据库异常退出起累计, 清零执行 SELECT pg_stat_statements_reset().
SET client_min_messages = warning;
CREATE EXTENSION IF NOT EXISTS pg_stat_statements WITH SCHEMA public;
SELECT calls,
    round(total_exec_time) AS total_ms,
    round(mean_exec_time::numeric, 1) AS mean_ms,
    round(max_exec_time) AS max_ms,
    rows,
    left(regexp_replace(query, '\s+', ' ', 'g'), 160) AS query
FROM pg_stat_statements
WHERE dbid = (SELECT oid FROM pg_database WHERE datname = current_database())
ORDER BY total_exec_time DESC
LIMIT 20;
