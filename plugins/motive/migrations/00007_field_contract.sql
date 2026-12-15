-- 对齐字段契约: 最近失败说明列名为 error; 作废推理批次时关系保留, 仅清空其来源批次.
-- +goose Up

ALTER TABLE dispatch_retries RENAME COLUMN last_error TO error;
ALTER TABLE planners RENAME COLUMN last_error TO error;

-- 非空约束名随列的现名 (<表>_<列>_not_null).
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

ALTER TABLE relations DROP CONSTRAINT relations_workspace_id_source_reasoning_batch_id_fkey;
ALTER TABLE relations ADD CONSTRAINT relations_workspace_id_source_reasoning_batch_id_fkey FOREIGN KEY (workspace_id, source_reasoning_batch_id)
    REFERENCES reasoning_batches(workspace_id, batch_id) ON DELETE SET NULL (source_reasoning_batch_id) DEFERRABLE;

-- +goose Down
-- 约束改名不还原.
ALTER TABLE relations DROP CONSTRAINT relations_workspace_id_source_reasoning_batch_id_fkey;
ALTER TABLE relations ADD CONSTRAINT relations_workspace_id_source_reasoning_batch_id_fkey FOREIGN KEY (workspace_id, source_reasoning_batch_id)
    REFERENCES reasoning_batches(workspace_id, batch_id) DEFERRABLE;

ALTER TABLE planners RENAME COLUMN error TO last_error;
ALTER TABLE dispatch_retries RENAME COLUMN error TO last_error;
