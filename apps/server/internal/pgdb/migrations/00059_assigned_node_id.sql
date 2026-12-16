-- 探针与节点任务锁定的执行节点列由 target_node_id 改名 assigned_node_id: target_* 留给探测目标, *_node_id 留给 Motive 图节点; 索引, 外键与探针流水明细里的同名键随之改名.
-- +goose Up

ALTER TABLE probes RENAME COLUMN target_node_id TO assigned_node_id;
ALTER TABLE node_tasks RENAME COLUMN target_node_id TO assigned_node_id;

ALTER TABLE probes RENAME CONSTRAINT probes_target_node_id_fkey TO probes_assigned_node_id_fkey;
ALTER TABLE node_tasks RENAME CONSTRAINT node_tasks_target_node_id_fkey TO node_tasks_assigned_node_id_fkey;

ALTER INDEX idx_probes_queued_target_node RENAME TO idx_probes_queued_assigned_node;
ALTER INDEX idx_node_tasks_queued_target RENAME TO idx_node_tasks_queued_assigned;

-- 探针流水: 创建明细的顶层键, 改线明细 from / to 里的键.
UPDATE journal SET detail = (detail - 'target_node_id') || jsonb_build_object('assigned_node_id', detail -> 'target_node_id')
WHERE kind = 'probe' AND detail ? 'target_node_id';

UPDATE journal SET detail = jsonb_set(detail, '{from}', ((detail -> 'from') - 'target_node_id') || jsonb_build_object('assigned_node_id', detail -> 'from' -> 'target_node_id'))
WHERE kind = 'probe' AND jsonb_typeof(detail -> 'from') = 'object' AND detail -> 'from' ? 'target_node_id';

UPDATE journal SET detail = jsonb_set(detail, '{to}', ((detail -> 'to') - 'target_node_id') || jsonb_build_object('assigned_node_id', detail -> 'to' -> 'target_node_id'))
WHERE kind = 'probe' AND jsonb_typeof(detail -> 'to') = 'object' AND detail -> 'to' ? 'target_node_id';

-- +goose Down

UPDATE journal SET detail = jsonb_set(detail, '{to}', ((detail -> 'to') - 'assigned_node_id') || jsonb_build_object('target_node_id', detail -> 'to' -> 'assigned_node_id'))
WHERE kind = 'probe' AND jsonb_typeof(detail -> 'to') = 'object' AND detail -> 'to' ? 'assigned_node_id';

UPDATE journal SET detail = jsonb_set(detail, '{from}', ((detail -> 'from') - 'assigned_node_id') || jsonb_build_object('target_node_id', detail -> 'from' -> 'assigned_node_id'))
WHERE kind = 'probe' AND jsonb_typeof(detail -> 'from') = 'object' AND detail -> 'from' ? 'assigned_node_id';

UPDATE journal SET detail = (detail - 'assigned_node_id') || jsonb_build_object('target_node_id', detail -> 'assigned_node_id')
WHERE kind = 'probe' AND detail ? 'assigned_node_id';

ALTER INDEX idx_node_tasks_queued_assigned RENAME TO idx_node_tasks_queued_target;
ALTER INDEX idx_probes_queued_assigned_node RENAME TO idx_probes_queued_target_node;

ALTER TABLE node_tasks RENAME CONSTRAINT node_tasks_assigned_node_id_fkey TO node_tasks_target_node_id_fkey;
ALTER TABLE probes RENAME CONSTRAINT probes_assigned_node_id_fkey TO probes_target_node_id_fkey;

ALTER TABLE node_tasks RENAME COLUMN assigned_node_id TO target_node_id;
ALTER TABLE probes RENAME COLUMN assigned_node_id TO target_node_id;
