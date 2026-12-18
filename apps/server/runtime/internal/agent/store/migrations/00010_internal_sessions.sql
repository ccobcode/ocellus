-- 内部会话: 工作空间里的其他会话 (SessionList, SessionTrace, SendMessage) 看不到它, 它看得到全部会话; 子会话随顶层会话.
-- +goose Up
ALTER TABLE agent_sessions ADD COLUMN internal boolean DEFAULT false NOT NULL;

-- +goose Down
ALTER TABLE agent_sessions DROP COLUMN internal;
