-- 资源节点桩补上 Ocellus 资源编号 (payload.ocellus_id, 取自桩编号 ocellus:resource:<编号>), 控制台据此链接到资源页; 此前建的桩没有这个字段.
-- +goose Up
UPDATE graph_nodes
SET payload = payload || jsonb_build_object('ocellus_id', substring(node_id FROM '[0-9]+$')::bigint)
WHERE node_type = 'resource' AND node_id ~ '^ocellus:resource:[0-9]+$' AND NOT (payload ? 'ocellus_id');

-- +goose Down
-- 数据回填, 回滚不删除: 新建的资源桩本就带 ocellus_id, 无法区分回填的与原有的.
