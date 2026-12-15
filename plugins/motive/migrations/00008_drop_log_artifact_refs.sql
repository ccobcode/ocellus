-- 日志正文完整存于 logs.body, 删去指向宿主原始副本的 artifact_ref 与 artifact_hash.
-- +goose Up
ALTER TABLE logs DROP COLUMN artifact_ref;
ALTER TABLE logs DROP COLUMN artifact_hash;

-- +goose Down
ALTER TABLE logs ADD COLUMN artifact_hash text DEFAULT ''::text NOT NULL;
ALTER TABLE logs ADD COLUMN artifact_ref text;
