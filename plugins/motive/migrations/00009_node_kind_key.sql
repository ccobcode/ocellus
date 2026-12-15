-- 主机与资产节点桩的种类键统一为 kind (同日志与资源).
-- +goose Up
UPDATE graph_nodes SET payload = (payload - 'host_kind') || jsonb_build_object('kind', payload->'host_kind')
WHERE node_type = 'host' AND payload ? 'host_kind';
UPDATE graph_nodes SET payload = (payload - 'asset_kind') || jsonb_build_object('kind', payload->'asset_kind')
WHERE node_type = 'asset' AND payload ? 'asset_kind';

-- +goose Down
UPDATE graph_nodes SET payload = (payload - 'kind') || jsonb_build_object('asset_kind', payload->'kind')
WHERE node_type = 'asset' AND payload ? 'kind';
UPDATE graph_nodes SET payload = (payload - 'kind') || jsonb_build_object('host_kind', payload->'kind')
WHERE node_type = 'host' AND payload ? 'kind';
