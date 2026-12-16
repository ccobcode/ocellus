-- 网桥的 status (active / disabled) 只是启停开关, 同其余开关表改为 enabled boolean; 网桥更新流水里的 status 字段随之改为 enabled.
-- +goose Up

ALTER TABLE bridges ADD COLUMN enabled boolean DEFAULT true NOT NULL;
UPDATE bridges SET enabled = (status = 'active');
ALTER TABLE bridges DROP CONSTRAINT bridges_status_check;
ALTER TABLE bridges DROP COLUMN status;

-- 网桥更新流水: fields.status {from, to} 的 'active' / 'disabled' 改为 fields.enabled {from, to} 的布尔值.
UPDATE journal SET detail = jsonb_set(
    detail,
    '{fields}',
    ((detail -> 'fields') - 'status') || jsonb_build_object('enabled', jsonb_build_object(
        'from', detail -> 'fields' -> 'status' -> 'from' = '"active"'::jsonb,
        'to', detail -> 'fields' -> 'status' -> 'to' = '"active"'::jsonb))
)
WHERE kind = 'bridge' AND jsonb_typeof(detail -> 'fields') = 'object' AND detail -> 'fields' ? 'status';

-- +goose Down

UPDATE journal SET detail = jsonb_set(
    detail,
    '{fields}',
    ((detail -> 'fields') - 'enabled') || jsonb_build_object('status', jsonb_build_object(
        'from', CASE WHEN detail -> 'fields' -> 'enabled' -> 'from' = 'true'::jsonb THEN 'active' ELSE 'disabled' END,
        'to', CASE WHEN detail -> 'fields' -> 'enabled' -> 'to' = 'true'::jsonb THEN 'active' ELSE 'disabled' END))
)
WHERE kind = 'bridge' AND jsonb_typeof(detail -> 'fields') = 'object' AND detail -> 'fields' ? 'enabled';

ALTER TABLE bridges ADD COLUMN status text DEFAULT 'active'::text NOT NULL;
UPDATE bridges SET status = CASE WHEN enabled THEN 'active' ELSE 'disabled' END;
ALTER TABLE bridges ADD CONSTRAINT bridges_status_check CHECK ((status = ANY (ARRAY['active'::text, 'disabled'::text])));
ALTER TABLE bridges DROP COLUMN enabled;
