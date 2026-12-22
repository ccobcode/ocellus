-- 知识库改名为 library: 表与约束, 节点种类, 事件种类与去重键, 事件与回执载荷里的键和种类值. 节点编号, 短编号 (n<序号>) 与版本不变.
-- +goose Up
ALTER TABLE knowledge RENAME TO library;
ALTER SEQUENCE knowledge_rowid_seq RENAME TO library_rowid_seq;
ALTER TABLE library RENAME CONSTRAINT knowledge_pkey TO library_pkey;
ALTER TABLE library RENAME CONSTRAINT knowledge_status_check TO library_status_check;
ALTER TABLE library RENAME CONSTRAINT knowledge_workspace_id_node_id_fkey TO library_workspace_id_node_id_fkey;
ALTER TRIGGER graph_knowledge_sync ON library RENAME TO graph_library_sync;

-- 非空约束名随表的现名 (<表>_<列>_not_null).
-- +goose StatementBegin
DO $$
DECLARE
    r record;
BEGIN
    FOR r IN
        SELECT conname AS old, 'library_' || substring(conname FROM length('knowledge_') + 1) AS new
        FROM pg_constraint WHERE conrelid = 'library'::regclass AND contype = 'n' AND starts_with(conname, 'knowledge_')
    LOOP
        EXECUTE format('ALTER TABLE library RENAME CONSTRAINT %I TO %I', r.old, r.new);
    END LOOP;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION graph_node_detail_sync() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    node_summary TEXT;
    node_status TEXT;
    detail_type TEXT;
BEGIN
    CASE TG_TABLE_NAME
        WHEN 'goals' THEN
            node_summary := NEW.title;
            node_status := NEW.status;
            detail_type := 'goal';
        WHEN 'library' THEN
            node_summary := NEW.claim;
            node_status := NEW.status;
            detail_type := 'library';
        WHEN 'hypotheses' THEN
            node_summary := NEW.claim;
            node_status := NEW.status;
            detail_type := 'hypothesis';
        WHEN 'logs' THEN
            node_summary := NEW.summary;
            node_status := 'recorded';
            detail_type := 'log';
        WHEN 'tasks' THEN
            node_summary := NEW.subject;
            node_status := NEW.status;
            detail_type := 'task';
        WHEN 'goal_reviews' THEN
            node_summary := NEW.reason;
            node_status := NEW.recommendation;
            detail_type := 'goal_review';
    END CASE;
    UPDATE graph_nodes
    SET summary = node_summary,
        status = node_status,
        detail_ref = jsonb_build_object('type', detail_type, 'id', NEW.node_id),
        version = version + 1,
        updated_at = now()
    WHERE workspace_id = NEW.workspace_id AND node_id = NEW.node_id;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

ALTER TABLE graph_nodes DROP CONSTRAINT graph_nodes_node_type_check;
UPDATE graph_nodes SET node_type = 'library', detail_ref = jsonb_set(detail_ref, '{type}', '"library"')
WHERE node_type = 'knowledge';
ALTER TABLE graph_nodes ADD CONSTRAINT graph_nodes_node_type_check CHECK ((node_type = ANY (ARRAY['goal'::text, 'library'::text, 'hypothesis'::text, 'task'::text, 'finding'::text, 'log'::text, 'resource'::text, 'goal_review'::text, 'digest'::text, 'host'::text, 'asset'::text])));

-- 冷链摘要末尾的分类计数 (...: task 2, knowledge 3, log 1).
UPDATE graph_nodes SET summary = regexp_replace(summary, '(: (?:[a-z_]+ [0-9]+, )*)knowledge ([0-9]+(?:, [a-z_]+ [0-9]+)*)$', '\1library \2')
WHERE node_type = 'digest';

ALTER TABLE reasoning_queue DROP CONSTRAINT reasoning_queue_trigger_kind_check;
UPDATE reasoning_queue SET trigger_kind = 'library.' || substring(trigger_kind FROM length('knowledge.') + 1)
WHERE starts_with(trigger_kind, 'knowledge.');
ALTER TABLE reasoning_queue ADD CONSTRAINT reasoning_queue_trigger_kind_check CHECK ((trigger_kind = ANY (ARRAY['library.created'::text, 'library.superseded'::text, 'library.refuted'::text, 'hypothesis.changed'::text, 'task.submitted'::text, 'task.completed'::text, 'dispatch.failed'::text, 'task.abandoned'::text, 'finding.created'::text, 'finding.refuted'::text, 'resource.created'::text, 'goal.created'::text, 'goal.decided'::text, 'resource.changed'::text, 'artifacts.recorded'::text, 'host.surveyed'::text, 'survey.batch'::text, 'probe.finished'::text, 'library.merged'::text, 'node.removed'::text, 'events.cleared'::text])));

UPDATE event_keys SET key = 'library.' || substring(key FROM length('knowledge.') + 1) WHERE starts_with(key, 'knowledge.');

-- 载荷按 JSONB 的规范文本改写: 串值里的引号带反斜杠, 所以只命中键名与 type / record_type 的值, 不碰正文.
UPDATE reasoning_queue
SET payload = regexp_replace(
    regexp_replace(payload::text, '"(type|record_type)": "knowledge"', '"\1": "library"', 'g'),
    '(?<!\\)"(old_|new_|)knowledge_(ids?)": ', '"\1library_\2": ', 'g')::jsonb
WHERE payload::text LIKE '%knowledge%';
-- node.removed 的 types 是 {节点编号: 种类}.
UPDATE reasoning_queue
SET payload = jsonb_set(payload, '{types}', (
    SELECT jsonb_object_agg(key, CASE WHEN value = '"knowledge"' THEN '"library"' ELSE value END) FROM jsonb_each(payload->'types')))
WHERE trigger_kind = 'node.removed' AND jsonb_path_exists(payload, '$.types.* ? (@ == "knowledge")');

-- 早先的回执行存有整份提交正文, 其中的键一并改写.
UPDATE execution_submissions
SET payload = regexp_replace(payload::text, '(?<!\\)"knowledge(_updates|_refs|_id|)": ', '"library\1": ', 'g')::jsonb
WHERE payload::text LIKE '%knowledge%';

-- +goose Down
UPDATE execution_submissions
SET payload = regexp_replace(payload::text, '(?<!\\)"library(_updates|_refs|_id|)": ', '"knowledge\1": ', 'g')::jsonb
WHERE payload::text LIKE '%library%';

UPDATE reasoning_queue
SET payload = jsonb_set(payload, '{types}', (
    SELECT jsonb_object_agg(key, CASE WHEN value = '"library"' THEN '"knowledge"' ELSE value END) FROM jsonb_each(payload->'types')))
WHERE trigger_kind = 'node.removed' AND jsonb_path_exists(payload, '$.types.* ? (@ == "library")');
UPDATE reasoning_queue
SET payload = regexp_replace(
    regexp_replace(payload::text, '"(type|record_type)": "library"', '"\1": "knowledge"', 'g'),
    '(?<!\\)"(old_|new_|)library_(ids?)": ', '"\1knowledge_\2": ', 'g')::jsonb
WHERE payload::text LIKE '%library%';

UPDATE event_keys SET key = 'knowledge.' || substring(key FROM length('library.') + 1) WHERE starts_with(key, 'library.');

ALTER TABLE reasoning_queue DROP CONSTRAINT reasoning_queue_trigger_kind_check;
UPDATE reasoning_queue SET trigger_kind = 'knowledge.' || substring(trigger_kind FROM length('library.') + 1)
WHERE starts_with(trigger_kind, 'library.');
ALTER TABLE reasoning_queue ADD CONSTRAINT reasoning_queue_trigger_kind_check CHECK ((trigger_kind = ANY (ARRAY['knowledge.created'::text, 'knowledge.superseded'::text, 'knowledge.refuted'::text, 'hypothesis.changed'::text, 'task.submitted'::text, 'task.completed'::text, 'dispatch.failed'::text, 'task.abandoned'::text, 'finding.created'::text, 'finding.refuted'::text, 'resource.created'::text, 'goal.created'::text, 'goal.decided'::text, 'resource.changed'::text, 'artifacts.recorded'::text, 'host.surveyed'::text, 'survey.batch'::text, 'probe.finished'::text, 'knowledge.merged'::text, 'node.removed'::text, 'events.cleared'::text])));

UPDATE graph_nodes SET summary = regexp_replace(summary, '(: (?:[a-z_]+ [0-9]+, )*)library ([0-9]+(?:, [a-z_]+ [0-9]+)*)$', '\1knowledge \2')
WHERE node_type = 'digest';
ALTER TABLE graph_nodes DROP CONSTRAINT graph_nodes_node_type_check;
UPDATE graph_nodes SET node_type = 'knowledge', detail_ref = jsonb_set(detail_ref, '{type}', '"knowledge"')
WHERE node_type = 'library';
ALTER TABLE graph_nodes ADD CONSTRAINT graph_nodes_node_type_check CHECK ((node_type = ANY (ARRAY['goal'::text, 'knowledge'::text, 'hypothesis'::text, 'task'::text, 'finding'::text, 'log'::text, 'resource'::text, 'goal_review'::text, 'digest'::text, 'host'::text, 'asset'::text])));

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION graph_node_detail_sync() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    node_summary TEXT;
    node_status TEXT;
    detail_type TEXT;
BEGIN
    CASE TG_TABLE_NAME
        WHEN 'goals' THEN
            node_summary := NEW.title;
            node_status := NEW.status;
            detail_type := 'goal';
        WHEN 'knowledge' THEN
            node_summary := NEW.claim;
            node_status := NEW.status;
            detail_type := 'knowledge';
        WHEN 'hypotheses' THEN
            node_summary := NEW.claim;
            node_status := NEW.status;
            detail_type := 'hypothesis';
        WHEN 'logs' THEN
            node_summary := NEW.summary;
            node_status := 'recorded';
            detail_type := 'log';
        WHEN 'tasks' THEN
            node_summary := NEW.subject;
            node_status := NEW.status;
            detail_type := 'task';
        WHEN 'goal_reviews' THEN
            node_summary := NEW.reason;
            node_status := NEW.recommendation;
            detail_type := 'goal_review';
    END CASE;
    UPDATE graph_nodes
    SET summary = node_summary,
        status = node_status,
        detail_ref = jsonb_build_object('type', detail_type, 'id', NEW.node_id),
        version = version + 1,
        updated_at = now()
    WHERE workspace_id = NEW.workspace_id AND node_id = NEW.node_id;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
DECLARE
    r record;
BEGIN
    FOR r IN
        SELECT conname AS old, 'knowledge_' || substring(conname FROM length('library_') + 1) AS new
        FROM pg_constraint WHERE conrelid = 'library'::regclass AND contype = 'n' AND starts_with(conname, 'library_')
    LOOP
        EXECUTE format('ALTER TABLE library RENAME CONSTRAINT %I TO %I', r.old, r.new);
    END LOOP;
END $$;
-- +goose StatementEnd

ALTER TRIGGER graph_library_sync ON library RENAME TO graph_knowledge_sync;
ALTER TABLE library RENAME CONSTRAINT library_workspace_id_node_id_fkey TO knowledge_workspace_id_node_id_fkey;
ALTER TABLE library RENAME CONSTRAINT library_status_check TO knowledge_status_check;
ALTER TABLE library RENAME CONSTRAINT library_pkey TO knowledge_pkey;
ALTER SEQUENCE library_rowid_seq RENAME TO knowledge_rowid_seq;
ALTER TABLE library RENAME TO knowledge;
