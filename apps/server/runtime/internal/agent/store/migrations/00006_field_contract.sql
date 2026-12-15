-- 对齐字段契约: 删去无读写方的 key/status/remark/deleted_at, 时间点列名带 _at, HTTP 状态码列名为 http_status, 来信计数走完整索引, 非空约束名随列的现名.
-- +goose Up

ALTER TABLE agent_bug_reports DROP COLUMN key, DROP COLUMN status, DROP COLUMN remark, DROP COLUMN deleted_at;
ALTER TABLE agent_mcp_servers DROP COLUMN key, DROP COLUMN status, DROP COLUMN remark, DROP COLUMN deleted_at;
ALTER TABLE agent_providers DROP COLUMN key, DROP COLUMN status, DROP COLUMN remark, DROP COLUMN deleted_at;
ALTER TABLE agent_schedules DROP COLUMN key, DROP COLUMN status, DROP COLUMN remark, DROP COLUMN deleted_at;
ALTER TABLE agent_teams DROP COLUMN key, DROP COLUMN status, DROP COLUMN remark, DROP COLUMN deleted_at;
ALTER TABLE agent_sessions DROP COLUMN key, DROP COLUMN remark;
ALTER TABLE agent_shells DROP COLUMN key, DROP COLUMN remark;
ALTER TABLE agent_user_questions DROP COLUMN key, DROP COLUMN remark;
ALTER TABLE agent_workspaces DROP COLUMN remark;

ALTER TABLE agent_sessions RENAME COLUMN deadline TO deadline_at;
ALTER TABLE agent_timers RENAME COLUMN last_fired TO last_fired_at;
ALTER TABLE agent_failed_requests RENAME COLUMN status TO http_status;

-- PeerSends 按 (收信会话, 来信会话, 时间窗) 计数, 含已处理的来信: 部分索引 (processed_at IS NULL) 用不上.
DROP INDEX agent_inputs_from_idx;
CREATE INDEX agent_inputs_from_idx ON agent_inputs USING btree (session_id, from_session_id, created_at) WHERE (from_session_id IS NOT NULL);

-- +goose StatementBegin
DO $$
DECLARE
    r record;
BEGIN
    FOR r IN
        SELECT c.relname AS tbl, con.conname AS old, c.relname || '_' || a.attname || '_not_null' AS new
        FROM pg_constraint con
        JOIN pg_class c ON c.oid = con.conrelid
        JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum = con.conkey[1]
        WHERE c.relnamespace = current_schema()::regnamespace AND con.contype = 'n'
          AND con.conname <> c.relname || '_' || a.attname || '_not_null'
          AND length(c.relname || '_' || a.attname || '_not_null') <= 63
    LOOP
        EXECUTE format('ALTER TABLE %I RENAME CONSTRAINT %I TO %I', r.tbl, r.old, r.new);
    END LOOP;
END $$;
-- +goose StatementEnd

-- +goose Down
-- 约束改名不还原; 删去的列以默认值重建.
DROP INDEX agent_inputs_from_idx;
CREATE INDEX agent_inputs_from_idx ON agent_inputs USING btree (session_id, from_session_id) WHERE (processed_at IS NULL);

ALTER TABLE agent_failed_requests RENAME COLUMN http_status TO status;
ALTER TABLE agent_timers RENAME COLUMN last_fired_at TO last_fired;
ALTER TABLE agent_sessions RENAME COLUMN deadline_at TO deadline;

ALTER TABLE agent_workspaces ADD COLUMN remark text DEFAULT ''::text NOT NULL;
ALTER TABLE agent_user_questions ADD COLUMN key text DEFAULT ''::text NOT NULL, ADD COLUMN remark text DEFAULT ''::text NOT NULL;
ALTER TABLE agent_shells ADD COLUMN key text DEFAULT ''::text NOT NULL, ADD COLUMN remark text DEFAULT ''::text NOT NULL;
ALTER TABLE agent_sessions ADD COLUMN key text DEFAULT ''::text NOT NULL, ADD COLUMN remark text DEFAULT ''::text NOT NULL;
ALTER TABLE agent_teams ADD COLUMN key text DEFAULT ''::text NOT NULL, ADD COLUMN status text DEFAULT 'active'::text NOT NULL,
    ADD COLUMN remark text DEFAULT ''::text NOT NULL, ADD COLUMN deleted_at timestamp with time zone,
    ADD CONSTRAINT agent_teams_status_check CHECK ((status = ANY (ARRAY['active'::text, 'archived'::text])));
ALTER TABLE agent_schedules ADD COLUMN key text DEFAULT ''::text NOT NULL, ADD COLUMN status text DEFAULT 'active'::text NOT NULL,
    ADD COLUMN remark text DEFAULT ''::text NOT NULL, ADD COLUMN deleted_at timestamp with time zone,
    ADD CONSTRAINT agent_schedules_status_check CHECK ((status = ANY (ARRAY['active'::text, 'completed'::text, 'cancelled'::text])));
ALTER TABLE agent_providers ADD COLUMN key text DEFAULT ''::text NOT NULL, ADD COLUMN status text DEFAULT 'active'::text NOT NULL,
    ADD COLUMN remark text DEFAULT ''::text NOT NULL, ADD COLUMN deleted_at timestamp with time zone,
    ADD CONSTRAINT agent_providers_status_check CHECK ((status = ANY (ARRAY['active'::text, 'disabled'::text])));
ALTER TABLE agent_mcp_servers ADD COLUMN key text DEFAULT ''::text NOT NULL, ADD COLUMN status text DEFAULT 'active'::text NOT NULL,
    ADD COLUMN remark text DEFAULT ''::text NOT NULL, ADD COLUMN deleted_at timestamp with time zone,
    ADD CONSTRAINT agent_mcp_servers_status_check CHECK ((status = ANY (ARRAY['active'::text, 'disabled'::text])));
ALTER TABLE agent_bug_reports ADD COLUMN key text DEFAULT ''::text NOT NULL, ADD COLUMN status text DEFAULT 'open'::text NOT NULL,
    ADD COLUMN remark text DEFAULT ''::text NOT NULL, ADD COLUMN deleted_at timestamp with time zone,
    ADD CONSTRAINT agent_bug_reports_status_check CHECK ((status = ANY (ARRAY['open'::text, 'archived'::text])));
UPDATE agent_bug_reports SET status = 'archived' WHERE archived_at IS NOT NULL;
