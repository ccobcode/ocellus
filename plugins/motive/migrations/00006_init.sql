-- Motive 黑板库的迁移基线: 全部工作空间共用一套表, 每行带 workspace_id; 宿主在启动边车前于插件的 schema 里执行.
-- 元信息列同 Ocellus 领域与运行时的契约: 时间是 TIMESTAMPTZ, JSON 是 JSONB, 布尔是 BOOLEAN. rowid 是插入的先后 (同一时刻写下的行的次序).
-- 外键可推迟 (DEFERRABLE): 删除工作空间时在提交前统一检查 (见 Store.clearWorkspace).
-- 编号是压平时链上的最新版本: 已迁到这一版的库跳过它, 新库只执行它, 之后的迁移从下一个编号起.
-- +goose Up

-- +goose StatementBegin
CREATE FUNCTION graph_node_detail_sync() RETURNS trigger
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
CREATE FUNCTION graph_relation_touch() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    ids TEXT[];
    ws BIGINT;
BEGIN
    IF TG_OP = 'INSERT' THEN
        ids := ARRAY[NEW.source_node_id, NEW.target_node_id];
        ws := NEW.workspace_id;
    ELSIF TG_OP = 'UPDATE' THEN
        ids := ARRAY[OLD.source_node_id, OLD.target_node_id, NEW.source_node_id, NEW.target_node_id];
        ws := NEW.workspace_id;
    ELSE
        ids := ARRAY[OLD.source_node_id, OLD.target_node_id];
        ws := OLD.workspace_id;
    END IF;
    UPDATE graph_nodes
    SET version = version + 1,
        updated_at = now()
    WHERE workspace_id = ws AND node_id = ANY (ids);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE TABLE dispatch_retries (
    workspace_id bigint NOT NULL,
    dispatch_id text NOT NULL,
    attempts bigint DEFAULT 0 NOT NULL,
    failed_round bigint,
    next_retry_at timestamp with time zone,
    last_error text DEFAULT ''::text NOT NULL,
    nudges bigint DEFAULT 0 NOT NULL,
    nudged_round bigint,
    sent_round bigint,
    sent_text text DEFAULT ''::text NOT NULL,
    sent_key text,
    rowid bigint NOT NULL
);

ALTER TABLE dispatch_retries ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME dispatch_retries_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE dispatches (
    workspace_id bigint NOT NULL,
    node_id text NOT NULL,
    key text NOT NULL,
    team_id bigint DEFAULT 0 NOT NULL,
    task_id text NOT NULL,
    dispatch_seq bigint DEFAULT 1 NOT NULL,
    label text DEFAULT ''::text NOT NULL,
    goal_id text,
    role text NOT NULL,
    slot text DEFAULT ''::text NOT NULL,
    summary text NOT NULL,
    session_id bigint,
    resident_session_id bigint,
    error text DEFAULT ''::text NOT NULL,
    result text DEFAULT ''::text NOT NULL,
    end_reason text DEFAULT ''::text NOT NULL,
    notified_status text DEFAULT ''::text NOT NULL,
    run bigint DEFAULT 0 NOT NULL,
    started_at timestamp with time zone,
    ended_at timestamp with time zone,
    status text NOT NULL,
    remark text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    deleted_at timestamp with time zone,
    rowid bigint NOT NULL,
    CONSTRAINT dispatches_dispatch_seq_check CHECK ((dispatch_seq >= 1)),
    CONSTRAINT dispatches_status_check CHECK ((status = ANY (ARRAY['ready'::text, 'running'::text, 'paused'::text, 'succeeded'::text, 'failed'::text, 'abandoned'::text])))
);

ALTER TABLE dispatches ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME dispatches_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE event_cursors (
    workspace_id bigint NOT NULL,
    reader text NOT NULL,
    seq bigint NOT NULL,
    rowid bigint NOT NULL
);

ALTER TABLE event_cursors ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME event_cursors_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE event_keys (
    workspace_id bigint NOT NULL,
    key text NOT NULL,
    seq bigint NOT NULL,
    rowid bigint NOT NULL
);

ALTER TABLE event_keys ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME event_keys_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE execution_submissions (
    workspace_id bigint NOT NULL,
    submission_id text NOT NULL,
    dispatch_id text,
    session_id bigint,
    summary text DEFAULT ''::text NOT NULL,
    payload jsonb NOT NULL,
    payload_hash text NOT NULL,
    status text NOT NULL,
    remark text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    rowid bigint NOT NULL,
    CONSTRAINT execution_submissions_status_check CHECK ((status = ANY (ARRAY['succeeded'::text, 'running'::text])))
);

ALTER TABLE execution_submissions ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME execution_submissions_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE goal_consolidations (
    workspace_id bigint NOT NULL,
    goal_id text NOT NULL,
    sessions bigint DEFAULT 0 NOT NULL,
    requested_at timestamp with time zone,
    active_label text,
    started_at timestamp with time zone,
    rowid bigint NOT NULL,
    CONSTRAINT goal_consolidations_sessions_check CHECK ((sessions >= 0))
);

ALTER TABLE goal_consolidations ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME goal_consolidations_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE goal_reviews (
    workspace_id bigint NOT NULL,
    node_id text NOT NULL,
    goal_id text NOT NULL,
    dispatch_id text,
    recommendation text NOT NULL,
    reason text NOT NULL,
    suggestions jsonb DEFAULT '[]'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    remark text DEFAULT ''::text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    deleted_at timestamp with time zone,
    rowid bigint NOT NULL,
    CONSTRAINT goal_reviews_recommendation_check CHECK ((recommendation = ANY (ARRAY['continue'::text, 'abandon'::text, 'uncertain'::text])))
);

ALTER TABLE goal_reviews ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME goal_reviews_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE goals (
    workspace_id bigint NOT NULL,
    node_id text NOT NULL,
    team_id bigint DEFAULT 0 NOT NULL,
    source_team_id bigint DEFAULT 0 NOT NULL,
    parent_goal_id text,
    title text NOT NULL,
    remark text DEFAULT ''::text NOT NULL,
    status text DEFAULT 'open'::text NOT NULL,
    closed_reason text DEFAULT ''::text NOT NULL,
    closed_at timestamp with time zone,
    finished boolean DEFAULT false NOT NULL,
    finish_summary text DEFAULT ''::text NOT NULL,
    finished_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    deleted_at timestamp with time zone,
    rowid bigint NOT NULL,
    CONSTRAINT goals_status_check CHECK ((status = ANY (ARRAY['open'::text, 'met'::text, 'abandoned'::text])))
);

ALTER TABLE goals ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME goals_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE graph_nodes (
    workspace_id bigint NOT NULL,
    node_id text NOT NULL,
    node_type text NOT NULL,
    created_by_kind text NOT NULL,
    created_by_id text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    summary text DEFAULT ''::text NOT NULL,
    status text DEFAULT ''::text NOT NULL,
    detail_ref jsonb DEFAULT '{}'::jsonb NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    cold boolean DEFAULT false NOT NULL,
    key text DEFAULT ''::text NOT NULL,
    remark text DEFAULT ''::text NOT NULL,
    deleted_at timestamp with time zone,
    rowid bigint NOT NULL,
    CONSTRAINT graph_nodes_created_by_kind_check CHECK ((created_by_kind = ANY (ARRAY['session'::text, 'user'::text, 'automator'::text]))),
    CONSTRAINT graph_nodes_node_type_check CHECK ((node_type = ANY (ARRAY['goal'::text, 'knowledge'::text, 'hypothesis'::text, 'task'::text, 'finding'::text, 'log'::text, 'resource'::text, 'goal_review'::text, 'digest'::text, 'host'::text, 'asset'::text])))
);

ALTER TABLE graph_nodes ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME graph_nodes_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE hypotheses (
    workspace_id bigint NOT NULL,
    node_id text NOT NULL,
    claim text NOT NULL,
    reason text NOT NULL,
    refute_if text DEFAULT ''::text NOT NULL,
    status text NOT NULL,
    remark text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    deleted_at timestamp with time zone,
    rowid bigint NOT NULL,
    CONSTRAINT hypotheses_status_check CHECK ((status = ANY (ARRAY['valid'::text, 'invalid'::text, 'undetermined'::text])))
);

ALTER TABLE hypotheses ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME hypotheses_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE knowledge (
    workspace_id bigint NOT NULL,
    node_id text NOT NULL,
    claim text NOT NULL,
    status text NOT NULL,
    status_reason text DEFAULT ''::text NOT NULL,
    observed_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    source_reason text DEFAULT ''::text NOT NULL,
    revision bigint DEFAULT 1 NOT NULL,
    remark text DEFAULT ''::text NOT NULL,
    deleted_at timestamp with time zone,
    rowid bigint NOT NULL,
    CONSTRAINT knowledge_status_check CHECK ((status = ANY (ARRAY['valid'::text, 'invalid'::text, 'superseded'::text])))
);

ALTER TABLE knowledge ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME knowledge_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE logs (
    workspace_id bigint NOT NULL,
    node_id text NOT NULL,
    artifact_ref text,
    kind text DEFAULT 'command'::text NOT NULL,
    summary text DEFAULT ''::text NOT NULL,
    body text DEFAULT ''::text NOT NULL,
    media_type text DEFAULT 'text/plain'::text NOT NULL,
    artifact_hash text DEFAULT ''::text NOT NULL,
    observed_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    source jsonb DEFAULT '{}'::jsonb NOT NULL,
    remark text DEFAULT ''::text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    deleted_at timestamp with time zone,
    rowid bigint NOT NULL,
    CONSTRAINT logs_kind_check CHECK ((kind = ANY (ARRAY['command'::text, 'http'::text, 'file'::text, 'note'::text, 'user'::text])))
);

ALTER TABLE logs ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME logs_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE ocellus_links (
    workspace_id bigint NOT NULL,
    owner_node_id text NOT NULL,
    kind text NOT NULL,
    source_node_id text NOT NULL,
    target_node_id text NOT NULL,
    rowid bigint NOT NULL,
    CONSTRAINT ocellus_links_kind_check CHECK ((kind = ANY (ARRAY['has_asset'::text, 'asset_ref'::text, 'basis'::text, 'resolves'::text])))
);

ALTER TABLE ocellus_links ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME ocellus_links_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE planners (
    workspace_id bigint NOT NULL,
    team_id bigint DEFAULT 0 NOT NULL,
    label text NOT NULL,
    sequence bigint NOT NULL,
    session_id bigint,
    failed_round bigint,
    retries bigint DEFAULT 0 NOT NULL,
    next_retry_at timestamp with time zone,
    last_error text DEFAULT ''::text NOT NULL,
    exhausted_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    rowid bigint NOT NULL
);

ALTER TABLE planners ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME planners_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE reasoning_batches (
    workspace_id bigint NOT NULL,
    batch_id text NOT NULL,
    team_id bigint DEFAULT 0 NOT NULL,
    planner_label text NOT NULL,
    kind text NOT NULL,
    sent_rounds bigint DEFAULT 0 NOT NULL,
    status text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    completed_at timestamp with time zone,
    from_seq bigint DEFAULT 0 NOT NULL,
    to_seq bigint DEFAULT 0 NOT NULL,
    rowid bigint NOT NULL,
    CONSTRAINT reasoning_batches_kind_check CHECK ((kind = ANY (ARRAY['start'::text, 'send'::text]))),
    CONSTRAINT reasoning_batches_status_check CHECK ((status = ANY (ARRAY['open'::text, 'completed'::text])))
);

ALTER TABLE reasoning_batches ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME reasoning_batches_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE reasoning_queue (
    workspace_id bigint NOT NULL,
    queue_id text NOT NULL,
    team_id bigint,
    seq bigint NOT NULL,
    trigger_kind text NOT NULL,
    trigger_node_id text,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_by_kind text NOT NULL,
    created_by_id text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    rowid bigint NOT NULL,
    CONSTRAINT reasoning_queue_created_by_kind_check CHECK ((created_by_kind = ANY (ARRAY['session'::text, 'user'::text, 'automator'::text]))),
    CONSTRAINT reasoning_queue_trigger_kind_check CHECK ((trigger_kind = ANY (ARRAY['knowledge.created'::text, 'knowledge.superseded'::text, 'knowledge.refuted'::text, 'hypothesis.changed'::text, 'task.submitted'::text, 'task.completed'::text, 'dispatch.failed'::text, 'task.abandoned'::text, 'finding.created'::text, 'finding.refuted'::text, 'resource.created'::text, 'goal.created'::text, 'goal.decided'::text, 'resource.changed'::text, 'artifacts.recorded'::text, 'host.surveyed'::text, 'survey.batch'::text, 'probe.finished'::text, 'knowledge.merged'::text, 'node.removed'::text, 'events.cleared'::text])))
);

ALTER TABLE reasoning_queue ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME reasoning_queue_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE reasoning_sends (
    workspace_id bigint NOT NULL,
    send_key text NOT NULL,
    batch_id text NOT NULL,
    from_seq bigint NOT NULL,
    to_seq bigint NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    rowid bigint NOT NULL
);

ALTER TABLE reasoning_sends ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME reasoning_sends_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE relations (
    workspace_id bigint NOT NULL,
    relation_id text NOT NULL,
    source_node_id text NOT NULL,
    kind text NOT NULL,
    target_node_id text NOT NULL,
    value text,
    created_by_kind text NOT NULL,
    created_by_id text NOT NULL,
    source_submission_id text,
    source_reasoning_batch_id text,
    reason text DEFAULT ''::text NOT NULL,
    "position" bigint DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    rowid bigint NOT NULL,
    CONSTRAINT relations_created_by_kind_check CHECK ((created_by_kind = ANY (ARRAY['session'::text, 'user'::text, 'automator'::text]))),
    CONSTRAINT relations_kind_check CHECK ((kind = ANY (ARRAY['basis'::text, 'context'::text, 'blocked_by'::text, 'targets'::text, 'concludes'::text, 'verifies'::text, 'refutes'::text, 'supersedes'::text, 'produces'::text, 'reviews'::text, 'covers'::text, 'has_host'::text, 'has_asset'::text, 'resolves'::text, 'asset_ref'::text]))),
    CONSTRAINT relations_value_check CHECK ((((kind = 'concludes'::text) AND (value = 'holds'::text)) OR ((kind = 'verifies'::text) AND ((value IS NULL) OR (value = ANY (ARRAY['supports'::text, 'refutes'::text])))) OR ((kind <> ALL (ARRAY['concludes'::text, 'verifies'::text])) AND (value IS NULL))))
);

ALTER TABLE relations ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME relations_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE residents (
    workspace_id bigint NOT NULL,
    team_id bigint DEFAULT 0 NOT NULL,
    label text NOT NULL,
    role text NOT NULL,
    generation bigint NOT NULL,
    session_id bigint,
    dispatch_id text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    rowid bigint NOT NULL
);

ALTER TABLE residents ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME residents_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE short_ids (
    workspace_id bigint NOT NULL,
    kind text NOT NULL,
    seq bigint NOT NULL,
    ref text NOT NULL,
    rowid bigint NOT NULL
);

ALTER TABLE short_ids ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME short_ids_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE tasks (
    workspace_id bigint NOT NULL,
    node_id text NOT NULL,
    team_id bigint DEFAULT 0 NOT NULL,
    source_kind text DEFAULT 'team'::text NOT NULL,
    source_session_id bigint,
    subject text NOT NULL,
    action text NOT NULL,
    reason text NOT NULL,
    criteria text DEFAULT ''::text NOT NULL,
    role text DEFAULT 'assignee'::text NOT NULL,
    spec jsonb DEFAULT '{}'::jsonb NOT NULL,
    status text NOT NULL,
    result text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    receipt jsonb,
    remark text DEFAULT ''::text NOT NULL,
    deleted_at timestamp with time zone,
    rowid bigint NOT NULL,
    CONSTRAINT tasks_source_kind_check CHECK ((source_kind = ANY (ARRAY['user'::text, 'session'::text, 'team'::text, 'automator'::text]))),
    CONSTRAINT tasks_status_check CHECK ((status = ANY (ARRAY['in_progress'::text, 'completed'::text, 'abandoned'::text])))
);

ALTER TABLE tasks ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME tasks_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE workspace_config (
    workspace_id bigint NOT NULL,
    key text NOT NULL,
    value text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    rowid bigint NOT NULL
);

ALTER TABLE workspace_config ALTER COLUMN rowid ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME workspace_config_rowid_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE workspace_versions (
    workspace_id bigint NOT NULL,
    version bigint NOT NULL
);

ALTER TABLE ONLY dispatch_retries
    ADD CONSTRAINT dispatch_retries_pkey PRIMARY KEY (workspace_id, dispatch_id);

ALTER TABLE ONLY dispatches
    ADD CONSTRAINT dispatches_pkey PRIMARY KEY (workspace_id, node_id);

ALTER TABLE ONLY dispatches
    ADD CONSTRAINT dispatches_workspace_id_key_key UNIQUE (workspace_id, key);

ALTER TABLE ONLY dispatches
    ADD CONSTRAINT dispatches_workspace_id_session_id_key UNIQUE (workspace_id, session_id);

ALTER TABLE ONLY dispatches
    ADD CONSTRAINT dispatches_workspace_id_task_id_dispatch_seq_key UNIQUE (workspace_id, task_id, dispatch_seq);

ALTER TABLE ONLY dispatches
    ADD CONSTRAINT dispatches_workspace_id_team_id_label_key UNIQUE (workspace_id, team_id, label);

ALTER TABLE ONLY event_cursors
    ADD CONSTRAINT event_cursors_pkey PRIMARY KEY (workspace_id, reader);

ALTER TABLE ONLY event_keys
    ADD CONSTRAINT event_keys_pkey PRIMARY KEY (workspace_id, key);

ALTER TABLE ONLY execution_submissions
    ADD CONSTRAINT execution_submissions_pkey PRIMARY KEY (workspace_id, submission_id);

ALTER TABLE ONLY goal_consolidations
    ADD CONSTRAINT goal_consolidations_pkey PRIMARY KEY (workspace_id, goal_id);

ALTER TABLE ONLY goal_reviews
    ADD CONSTRAINT goal_reviews_pkey PRIMARY KEY (workspace_id, node_id);

ALTER TABLE ONLY goals
    ADD CONSTRAINT goals_pkey PRIMARY KEY (workspace_id, node_id);

ALTER TABLE ONLY graph_nodes
    ADD CONSTRAINT graph_nodes_pkey PRIMARY KEY (workspace_id, node_id);

ALTER TABLE ONLY hypotheses
    ADD CONSTRAINT hypotheses_pkey PRIMARY KEY (workspace_id, node_id);

ALTER TABLE ONLY knowledge
    ADD CONSTRAINT knowledge_pkey PRIMARY KEY (workspace_id, node_id);

ALTER TABLE ONLY logs
    ADD CONSTRAINT logs_pkey PRIMARY KEY (workspace_id, node_id);

ALTER TABLE ONLY ocellus_links
    ADD CONSTRAINT ocellus_links_pkey PRIMARY KEY (workspace_id, owner_node_id, kind, source_node_id, target_node_id);

ALTER TABLE ONLY planners
    ADD CONSTRAINT planners_pkey PRIMARY KEY (workspace_id, team_id, label);

ALTER TABLE ONLY planners
    ADD CONSTRAINT planners_workspace_id_session_id_key UNIQUE (workspace_id, session_id);

ALTER TABLE ONLY planners
    ADD CONSTRAINT planners_workspace_id_team_id_sequence_key UNIQUE (workspace_id, team_id, sequence);

ALTER TABLE ONLY reasoning_batches
    ADD CONSTRAINT reasoning_batches_pkey PRIMARY KEY (workspace_id, batch_id);

ALTER TABLE ONLY reasoning_queue
    ADD CONSTRAINT reasoning_queue_pkey PRIMARY KEY (workspace_id, queue_id);

ALTER TABLE ONLY reasoning_queue
    ADD CONSTRAINT reasoning_queue_workspace_id_seq_key UNIQUE (workspace_id, seq);

ALTER TABLE ONLY reasoning_sends
    ADD CONSTRAINT reasoning_sends_pkey PRIMARY KEY (workspace_id, send_key);

ALTER TABLE ONLY relations
    ADD CONSTRAINT relations_pkey PRIMARY KEY (workspace_id, relation_id);

ALTER TABLE ONLY residents
    ADD CONSTRAINT residents_pkey PRIMARY KEY (workspace_id, team_id, label);

ALTER TABLE ONLY residents
    ADD CONSTRAINT residents_workspace_id_team_id_role_generation_key UNIQUE (workspace_id, team_id, role, generation);

ALTER TABLE ONLY short_ids
    ADD CONSTRAINT short_ids_pkey PRIMARY KEY (workspace_id, kind, seq);

ALTER TABLE ONLY short_ids
    ADD CONSTRAINT short_ids_workspace_id_ref_key UNIQUE (workspace_id, ref);

ALTER TABLE ONLY tasks
    ADD CONSTRAINT tasks_pkey PRIMARY KEY (workspace_id, node_id);

ALTER TABLE ONLY workspace_config
    ADD CONSTRAINT workspace_config_pkey PRIMARY KEY (workspace_id, key);

ALTER TABLE ONLY workspace_versions
    ADD CONSTRAINT workspace_versions_pkey PRIMARY KEY (workspace_id);

CREATE INDEX dispatches_goal_idx ON dispatches USING btree (workspace_id, goal_id);

CREATE INDEX dispatches_task_idx ON dispatches USING btree (workspace_id, task_id, created_at);

CREATE INDEX dispatches_team_idx ON dispatches USING btree (workspace_id, team_id, status, created_at);

CREATE INDEX execution_submissions_dispatch_idx ON execution_submissions USING btree (workspace_id, dispatch_id);

CREATE INDEX goal_reviews_goal_idx ON goal_reviews USING btree (workspace_id, goal_id, created_at);

CREATE INDEX goals_parent_idx ON goals USING btree (workspace_id, parent_goal_id) WHERE (parent_goal_id IS NOT NULL);

CREATE INDEX goals_status_idx ON goals USING btree (workspace_id, status, created_at);

CREATE INDEX goals_team_idx ON goals USING btree (workspace_id, team_id, status, created_at);

CREATE INDEX graph_nodes_type_idx ON graph_nodes USING btree (workspace_id, node_type);

CREATE INDEX ocellus_links_source ON ocellus_links USING btree (workspace_id, source_node_id);

CREATE INDEX ocellus_links_target ON ocellus_links USING btree (workspace_id, target_node_id);

CREATE INDEX reasoning_batches_status_idx ON reasoning_batches USING btree (workspace_id, team_id, status, created_at);

CREATE INDEX reasoning_queue_node ON reasoning_queue USING btree (workspace_id, trigger_node_id, seq);

CREATE INDEX reasoning_queue_team_idx ON reasoning_queue USING btree (workspace_id, team_id, seq);

CREATE INDEX reasoning_sends_batch ON reasoning_sends USING btree (workspace_id, batch_id, from_seq);

CREATE INDEX relations_kind_idx ON relations USING btree (workspace_id, kind, created_at, source_node_id, target_node_id);

CREATE UNIQUE INDEX relations_once_idx ON relations USING btree (workspace_id, source_node_id, kind, target_node_id, (
CASE
    WHEN (kind = 'concludes'::text) THEN COALESCE(source_submission_id, ''::text)
    ELSE ''::text
END));

CREATE INDEX relations_source_node_idx ON relations USING btree (workspace_id, source_node_id, kind);

CREATE INDEX relations_target_node_idx ON relations USING btree (workspace_id, target_node_id, kind);

CREATE INDEX tasks_goal_idx ON tasks USING btree (workspace_id, ((spec ->> 'goalID'::text)));

CREATE INDEX tasks_status_idx ON tasks USING btree (workspace_id, status, created_at);

CREATE INDEX tasks_subject_idx ON tasks USING btree (workspace_id, subject);

CREATE INDEX tasks_team_idx ON tasks USING btree (workspace_id, team_id, status, created_at);

CREATE TRIGGER graph_goal_reviews_sync AFTER INSERT OR UPDATE ON goal_reviews FOR EACH ROW EXECUTE FUNCTION graph_node_detail_sync();

CREATE TRIGGER graph_goals_sync AFTER INSERT OR UPDATE ON goals FOR EACH ROW EXECUTE FUNCTION graph_node_detail_sync();

CREATE TRIGGER graph_hypotheses_sync AFTER INSERT OR UPDATE ON hypotheses FOR EACH ROW EXECUTE FUNCTION graph_node_detail_sync();

CREATE TRIGGER graph_knowledge_sync AFTER INSERT OR UPDATE ON knowledge FOR EACH ROW EXECUTE FUNCTION graph_node_detail_sync();

CREATE TRIGGER graph_logs_sync AFTER INSERT OR UPDATE ON logs FOR EACH ROW EXECUTE FUNCTION graph_node_detail_sync();

CREATE TRIGGER graph_relation_delete AFTER DELETE ON relations FOR EACH ROW WHEN ((old.kind <> 'covers'::text)) EXECUTE FUNCTION graph_relation_touch();

CREATE TRIGGER graph_relation_insert AFTER INSERT ON relations FOR EACH ROW WHEN ((new.kind <> 'covers'::text)) EXECUTE FUNCTION graph_relation_touch();

CREATE TRIGGER graph_relation_update AFTER UPDATE ON relations FOR EACH ROW WHEN (((new.kind <> 'covers'::text) OR (old.kind <> 'covers'::text))) EXECUTE FUNCTION graph_relation_touch();

CREATE TRIGGER graph_tasks_sync AFTER INSERT OR UPDATE ON tasks FOR EACH ROW EXECUTE FUNCTION graph_node_detail_sync();

ALTER TABLE ONLY dispatch_retries
    ADD CONSTRAINT dispatch_retries_workspace_id_dispatch_id_fkey FOREIGN KEY (workspace_id, dispatch_id) REFERENCES dispatches(workspace_id, node_id) ON DELETE CASCADE DEFERRABLE;

ALTER TABLE ONLY dispatches
    ADD CONSTRAINT dispatches_workspace_id_goal_id_fkey FOREIGN KEY (workspace_id, goal_id) REFERENCES graph_nodes(workspace_id, node_id) DEFERRABLE;

ALTER TABLE ONLY dispatches
    ADD CONSTRAINT dispatches_workspace_id_task_id_fkey FOREIGN KEY (workspace_id, task_id) REFERENCES tasks(workspace_id, node_id) DEFERRABLE;

ALTER TABLE ONLY execution_submissions
    ADD CONSTRAINT execution_submissions_workspace_id_dispatch_id_fkey FOREIGN KEY (workspace_id, dispatch_id) REFERENCES dispatches(workspace_id, node_id) DEFERRABLE;

ALTER TABLE ONLY goal_consolidations
    ADD CONSTRAINT goal_consolidations_workspace_id_goal_id_fkey FOREIGN KEY (workspace_id, goal_id) REFERENCES graph_nodes(workspace_id, node_id) ON DELETE CASCADE DEFERRABLE;

ALTER TABLE ONLY goal_reviews
    ADD CONSTRAINT goal_reviews_workspace_id_dispatch_id_fkey FOREIGN KEY (workspace_id, dispatch_id) REFERENCES dispatches(workspace_id, node_id) DEFERRABLE;

ALTER TABLE ONLY goal_reviews
    ADD CONSTRAINT goal_reviews_workspace_id_goal_id_fkey FOREIGN KEY (workspace_id, goal_id) REFERENCES graph_nodes(workspace_id, node_id) DEFERRABLE;

ALTER TABLE ONLY goal_reviews
    ADD CONSTRAINT goal_reviews_workspace_id_node_id_fkey FOREIGN KEY (workspace_id, node_id) REFERENCES graph_nodes(workspace_id, node_id) ON DELETE CASCADE DEFERRABLE;

ALTER TABLE ONLY goals
    ADD CONSTRAINT goals_workspace_id_node_id_fkey FOREIGN KEY (workspace_id, node_id) REFERENCES graph_nodes(workspace_id, node_id) ON DELETE CASCADE DEFERRABLE;

ALTER TABLE ONLY goals
    ADD CONSTRAINT goals_workspace_id_parent_goal_id_fkey FOREIGN KEY (workspace_id, parent_goal_id) REFERENCES goals(workspace_id, node_id) ON DELETE SET NULL DEFERRABLE;

ALTER TABLE ONLY hypotheses
    ADD CONSTRAINT hypotheses_workspace_id_node_id_fkey FOREIGN KEY (workspace_id, node_id) REFERENCES graph_nodes(workspace_id, node_id) ON DELETE CASCADE DEFERRABLE;

ALTER TABLE ONLY knowledge
    ADD CONSTRAINT knowledge_workspace_id_node_id_fkey FOREIGN KEY (workspace_id, node_id) REFERENCES graph_nodes(workspace_id, node_id) ON DELETE CASCADE DEFERRABLE;

ALTER TABLE ONLY logs
    ADD CONSTRAINT logs_workspace_id_node_id_fkey FOREIGN KEY (workspace_id, node_id) REFERENCES graph_nodes(workspace_id, node_id) ON DELETE CASCADE DEFERRABLE;

ALTER TABLE ONLY reasoning_sends
    ADD CONSTRAINT reasoning_sends_workspace_id_batch_id_fkey FOREIGN KEY (workspace_id, batch_id) REFERENCES reasoning_batches(workspace_id, batch_id) ON DELETE CASCADE DEFERRABLE;

ALTER TABLE ONLY relations
    ADD CONSTRAINT relations_workspace_id_source_node_id_fkey FOREIGN KEY (workspace_id, source_node_id) REFERENCES graph_nodes(workspace_id, node_id) ON DELETE CASCADE DEFERRABLE;

ALTER TABLE ONLY relations
    ADD CONSTRAINT relations_workspace_id_source_reasoning_batch_id_fkey FOREIGN KEY (workspace_id, source_reasoning_batch_id) REFERENCES reasoning_batches(workspace_id, batch_id) DEFERRABLE;

ALTER TABLE ONLY relations
    ADD CONSTRAINT relations_workspace_id_source_submission_id_fkey FOREIGN KEY (workspace_id, source_submission_id) REFERENCES execution_submissions(workspace_id, submission_id) DEFERRABLE;

ALTER TABLE ONLY tasks
    ADD CONSTRAINT tasks_workspace_id_node_id_fkey FOREIGN KEY (workspace_id, node_id) REFERENCES graph_nodes(workspace_id, node_id) ON DELETE CASCADE DEFERRABLE;

-- +goose Down
DROP TABLE dispatch_retries, dispatches, event_cursors, event_keys, execution_submissions, goal_consolidations, goal_reviews, goals, graph_nodes, hypotheses, knowledge, logs, ocellus_links, planners, reasoning_batches, reasoning_queue, reasoning_sends, relations, residents, short_ids, tasks, workspace_config, workspace_versions CASCADE;
DROP FUNCTION graph_node_detail_sync();
DROP FUNCTION graph_relation_touch();
