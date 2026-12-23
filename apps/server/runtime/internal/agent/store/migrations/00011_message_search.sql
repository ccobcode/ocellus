-- 会话搜索: search_text 是消息里文字片段的原文 (片段间以 U+001F 隔开), 由 parts 生成并建 trigram 索引, 检索不再逐条解析消息 JSON.
-- pg_trgm 与 Ocellus 领域共用, 装在 public; 并发建库时后到的一方视为已装好.
-- +goose Up

-- +goose StatementBegin
DO $$
BEGIN
    CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;
EXCEPTION WHEN unique_violation OR duplicate_object THEN
    NULL;
END;
$$;
-- +goose StatementEnd

-- 早期写入的消息可能含数据库无法转成文本的转义 (U+0000, 孤立代理对), 这样的消息记为不可检索, 不让迁移或写入失败.
-- +goose StatementBegin
CREATE FUNCTION message_search_text(parts json) RETURNS text
    LANGUAGE plpgsql IMMUTABLE
    AS $$
BEGIN
    RETURN (
        SELECT string_agg(p.value ->> 'text', chr(31))
        FROM json_array_elements(CASE WHEN json_typeof(parts) = 'array' THEN parts ELSE '[]' END) AS p(value)
        WHERE p.value ->> 'type' = 'text'
    );
EXCEPTION WHEN data_exception THEN
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

ALTER TABLE agent_messages ADD COLUMN search_text text GENERATED ALWAYS AS (message_search_text(parts)) STORED;
CREATE INDEX agent_messages_search_idx ON agent_messages USING gin (search_text public.gin_trgm_ops);

-- +goose Down

DROP INDEX agent_messages_search_idx;
ALTER TABLE agent_messages DROP COLUMN search_text;
DROP FUNCTION message_search_text(json);
