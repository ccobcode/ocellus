-- 失败请求的归因约束补上 context_window (请求超出上下文窗口, 适配器归类的取值之一), 此前该类最终失败的记录写不进库.
-- +goose Up
ALTER TABLE agent_failed_requests DROP CONSTRAINT agent_failed_requests_cause_check;
ALTER TABLE agent_failed_requests ADD CONSTRAINT agent_failed_requests_cause_check CHECK ((cause = ANY (ARRAY['auth'::text, 'billing'::text, 'rate_limit'::text, 'server'::text, 'invalid_request'::text, 'context_window'::text, 'network'::text, 'timeout'::text, 'malformed'::text, 'output_limit'::text, 'tool_input_limit'::text, 'repetition'::text, 'other'::text])));

-- +goose Down
-- 表里已有 cause 为 context_window 的行时, 恢复旧约束会失败: 回滚前须先删除这些行.
ALTER TABLE agent_failed_requests DROP CONSTRAINT agent_failed_requests_cause_check;
ALTER TABLE agent_failed_requests ADD CONSTRAINT agent_failed_requests_cause_check CHECK ((cause = ANY (ARRAY['auth'::text, 'billing'::text, 'rate_limit'::text, 'server'::text, 'invalid_request'::text, 'network'::text, 'timeout'::text, 'malformed'::text, 'output_limit'::text, 'tool_input_limit'::text, 'repetition'::text, 'other'::text])));
