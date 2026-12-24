-- MCP 令牌: 外部 MCP 客户端凭它只读检索所属组织; 库中仅存密钥 SHA-256, 随组织删除.
-- +goose Up

CREATE TABLE mcp_tokens (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    organization_id bigint NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name text NOT NULL,
    token_hash text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE INDEX idx_mcp_tokens_organization ON mcp_tokens USING btree (organization_id, id DESC);

-- +goose Down

DROP TABLE mcp_tokens;
