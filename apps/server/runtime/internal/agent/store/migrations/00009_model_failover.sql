-- 模型故障接替: 失败请求的归因约束补上 context_window (请求超出上下文窗口, 适配器归类的取值之一, 此前该类最终失败的记录写不进库),
-- 新增 provider_id 与 model 一起记录哪家供应商的哪个模型失败; 运行设置的模型优先级从根键 model_priority 移入 model.priority.
-- +goose Up
UPDATE agent_settings
SET value = (
    (value::jsonb - 'model_priority')
    || jsonb_build_object('model',
        CASE WHEN jsonb_typeof(value::jsonb -> 'model') = 'object' THEN value::jsonb -> 'model' ELSE '{}'::jsonb END
        || jsonb_build_object('priority',
            CASE WHEN jsonb_typeof(value::jsonb -> 'model_priority') = 'array' THEN value::jsonb -> 'model_priority' ELSE '[]'::jsonb END))
)::json
WHERE value::jsonb ? 'model_priority';

ALTER TABLE agent_failed_requests ADD COLUMN provider_id bigint DEFAULT 0 NOT NULL;

ALTER TABLE agent_failed_requests DROP CONSTRAINT agent_failed_requests_cause_check;
ALTER TABLE agent_failed_requests ADD CONSTRAINT agent_failed_requests_cause_check CHECK ((cause = ANY (ARRAY['auth'::text, 'billing'::text, 'rate_limit'::text, 'server'::text, 'invalid_request'::text, 'context_window'::text, 'network'::text, 'timeout'::text, 'malformed'::text, 'output_limit'::text, 'tool_input_limit'::text, 'repetition'::text, 'other'::text])));

-- +goose Down
UPDATE agent_settings
SET value = (
    jsonb_set(value::jsonb, '{model}', (value::jsonb -> 'model') - 'priority')
    || jsonb_build_object('model_priority', value::jsonb #> '{model,priority}')
)::json
WHERE jsonb_typeof(value::jsonb #> '{model,priority}') = 'array';

ALTER TABLE agent_failed_requests DROP COLUMN provider_id;

-- 表里已有 cause 为 context_window 的行时, 恢复旧约束会失败: 回滚前须先删除这些行.
ALTER TABLE agent_failed_requests DROP CONSTRAINT agent_failed_requests_cause_check;
ALTER TABLE agent_failed_requests ADD CONSTRAINT agent_failed_requests_cause_check CHECK ((cause = ANY (ARRAY['auth'::text, 'billing'::text, 'rate_limit'::text, 'server'::text, 'invalid_request'::text, 'network'::text, 'timeout'::text, 'malformed'::text, 'output_limit'::text, 'tool_input_limit'::text, 'repetition'::text, 'other'::text])));
