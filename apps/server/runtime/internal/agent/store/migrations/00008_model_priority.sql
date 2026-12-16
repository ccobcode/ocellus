-- 默认模型改由运行设置的模型优先级首项决定 (agent_settings.value.model_priority, 模型引用 "<供应商 id>:<模型 id>"):
-- 原 is_default 标记的模型移入优先级首项, 再从各供应商的模型列表删除该标记.
-- +goose Up
-- 旧版保存供应商时缺省的 models 写成 JSON null, 先规整为空数组, 之后各语句才能逐行展开 models.
UPDATE agent_providers SET models = '[]'::json WHERE json_typeof(models) = 'null';

UPDATE agent_settings s
SET value = jsonb_set(s.value::jsonb, '{model_priority}', jsonb_build_array(d.ref))::json, updated_at = now()
FROM (
    SELECT p.id || ':' || (m ->> 'id') AS ref
    FROM agent_providers p, json_array_elements(p.models) AS m
    WHERE (m ->> 'is_default')::boolean
    ORDER BY p.id
    LIMIT 1
) d;

UPDATE agent_providers p
SET models = (
    SELECT json_agg((m::jsonb - 'is_default')::json ORDER BY i)
    FROM json_array_elements(p.models) WITH ORDINALITY AS t(m, i)
)
WHERE EXISTS (SELECT 1 FROM json_array_elements(p.models) AS m WHERE m::jsonb ? 'is_default');

-- +goose Down
UPDATE agent_providers p
SET models = (
    SELECT json_agg(
        CASE WHEN p.id || ':' || (m ->> 'id') = (SELECT value -> 'model_priority' ->> 0 FROM agent_settings)
            THEN (m::jsonb || '{"is_default": true}')::json ELSE m END
        ORDER BY i)
    FROM json_array_elements(p.models) WITH ORDINALITY AS t(m, i)
)
WHERE json_array_length(p.models) > 0;

UPDATE agent_settings SET value = (value::jsonb - 'model_priority')::json;
