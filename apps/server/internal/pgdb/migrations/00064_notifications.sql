-- 通知: 全局渠道 (服务凭据只存密文), 各渠道待发与已了结的消息, 各组织当前这段工作的起止.
-- +goose Up

CREATE TABLE notification_channels (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL,
    kind text NOT NULL,
    settings jsonb DEFAULT '{}'::jsonb NOT NULL,
    secret text NOT NULL,
    locale text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    events text[] NOT NULL,
    min_severity text NOT NULL,
    since timestamp with time zone DEFAULT now() NOT NULL,
    last_sent_at timestamp with time zone,
    last_error text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE notification_deliveries (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    channel_id bigint NOT NULL REFERENCES notification_channels(id) ON DELETE CASCADE,
    organization_id bigint NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    event_key text NOT NULL,
    title text NOT NULL,
    body text NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    next_attempt_at timestamp with time zone DEFAULT now() NOT NULL,
    done_at timestamp with time zone,
    error text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    UNIQUE (channel_id, event_key)
);

CREATE INDEX idx_notification_deliveries_pending ON notification_deliveries USING btree (channel_id, id) WHERE done_at IS NULL;
CREATE INDEX idx_notification_deliveries_organization ON notification_deliveries USING btree (organization_id);

CREATE TABLE notification_work (
    organization_id bigint PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
    started_at timestamp with time zone DEFAULT now() NOT NULL,
    idle_at timestamp with time zone
);

-- +goose Down

DROP TABLE notification_work;
DROP TABLE notification_deliveries;
DROP TABLE notification_channels;
