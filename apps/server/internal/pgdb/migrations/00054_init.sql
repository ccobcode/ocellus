-- Ocellus 领域 (public schema) 的迁移基线. 编号是压平时链上的最新版本: 已迁到这一版的库跳过它, 新库只执行它, 之后的迁移从下一个编号起.
-- 内置数据: 测绘排除项, 分对象布尔 DSL 指纹规则, 探针规则, 公网平面, 全局的探测设置与派生设置.
-- +goose Up

CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- +goose StatementBegin
CREATE FUNCTION immutable_array_to_string(arr text[], sep text) RETURNS text
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$ SELECT array_to_string(arr, sep) $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION immutable_text_sha256(t text) RETURNS text
    LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
    AS $$ SELECT encode(sha256(convert_to(t, 'UTF8')), 'hex') $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION set_host_key() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    net_key TEXT;
    addr    TEXT;
BEGIN
    addr := COALESCE(host(NEW.ip), NEW.domain);
    IF NEW.network_id = 1 THEN
        NEW.key := addr;
    ELSE
        SELECT key INTO net_key FROM networks WHERE id = NEW.network_id;
        IF net_key IS NULL THEN
            RAISE EXCEPTION 'network % not found', NEW.network_id;
        END IF;
        NEW.key := net_key || '/' || addr;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION set_updated_at() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.updated_at := now();
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE SEQUENCE asset_ids
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

CREATE TABLE certificates (
    id bigint NOT NULL,
    sha256 character varying(64) NOT NULL,
    serial character varying(40),
    subject text,
    issuer text,
    not_before timestamp with time zone,
    not_after timestamp with time zone,
    sans text[] DEFAULT '{}'::text[] NOT NULL,
    first_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    last_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT certificates_serial_check CHECK (((serial IS NULL) OR ((serial)::text ~ '^(0|[1-9a-f][0-9a-f]{0,39})$'::text))),
    CONSTRAINT certificates_sha256_check CHECK (((sha256)::text ~ '^[0-9a-f]{64}$'::text))
);

CREATE TABLE endpoints (
    id bigint DEFAULT nextval('asset_ids'::regclass) NOT NULL,
    ip inet NOT NULL,
    port integer NOT NULL,
    transport character varying(8) DEFAULT 'tcp'::character varying NOT NULL,
    security character varying(8) DEFAULT 'plain'::character varying NOT NULL,
    protocol character varying(32),
    raw_banner text,
    http_status_code integer,
    http_title text,
    http_headers text,
    http_body text,
    icon_hash bigint,
    icon_md5 character varying(32),
    icon_sha256 character varying(64),
    certificate_sha256 character varying(64),
    tls_version character varying(8),
    tls_cipher character varying(64),
    technologies text[] DEFAULT '{}'::text[] NOT NULL,
    body_sha256 character varying(64) GENERATED ALWAYS AS (immutable_text_sha256(NULLIF(http_body, ''::text))) STORED,
    headers_sha256 character varying(64) GENERATED ALWAYS AS (immutable_text_sha256(NULLIF(http_headers, ''::text))) STORED,
    banner_sha256 character varying(64) GENERATED ALWAYS AS (immutable_text_sha256(NULLIF(raw_banner, ''::text))) STORED,
    first_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    last_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    status text DEFAULT 'alive'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    host_id bigint NOT NULL,
    CONSTRAINT endpoints_certificate_sha256_check CHECK (((certificate_sha256 IS NULL) OR ((certificate_sha256)::text ~ '^[0-9a-f]{64}$'::text))),
    CONSTRAINT endpoints_http_status_code_check CHECK (((http_status_code IS NULL) OR ((http_status_code >= 100) AND (http_status_code <= 599)))),
    CONSTRAINT endpoints_icon_md5_check CHECK (((icon_md5 IS NULL) OR ((icon_md5)::text ~ '^[0-9a-f]{32}$'::text))),
    CONSTRAINT endpoints_icon_sha256_check CHECK (((icon_sha256 IS NULL) OR ((icon_sha256)::text ~ '^[0-9a-f]{64}$'::text))),
    CONSTRAINT endpoints_port_check CHECK (((port >= 1) AND (port <= 65535))),
    CONSTRAINT endpoints_protocol_check CHECK (((protocol IS NULL) OR ((protocol)::text = lower((protocol)::text)))),
    CONSTRAINT endpoints_security_check CHECK ((security IN ('plain', 'tls'))),
    CONSTRAINT endpoints_status_check CHECK ((status = ANY (ARRAY['alive'::text, 'dead'::text, 'unknown'::text]))),
    CONSTRAINT endpoints_tls_cipher_check CHECK (((tls_cipher IS NULL) OR ((tls_cipher)::text <> ''::text))),
    CONSTRAINT endpoints_tls_version_check CHECK (((tls_version IS NULL) OR (tls_version IN ('ssl2', 'ssl3', 'tls1.0', 'tls1.1', 'tls1.2', 'tls1.3')))),
    CONSTRAINT endpoints_transport_check CHECK ((transport IN ('tcp', 'udp')))
);

CREATE TABLE hosts (
    id bigint NOT NULL,
    key text NOT NULL,
    kind character varying(8) GENERATED ALWAYS AS (
CASE
    WHEN (ip IS NULL) THEN 'domain'::text
    ELSE 'ip'::text
END) STORED NOT NULL,
    ip inet,
    domain character varying(253),
    asn bigint,
    asn_name text,
    country character varying(2),
    os character varying(64),
    cdn_kind character varying(8),
    cdn text,
    scanned_at timestamp with time zone,
    probed_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    source_method text DEFAULT ''::text NOT NULL,
    source_host_id bigint,
    source_survey_id bigint,
    network_id bigint DEFAULT 1 NOT NULL,
    CONSTRAINT hosts_asn_check CHECK (((asn IS NULL) OR ((asn >= 1) AND (asn <= '4294967295'::bigint)))),
    CONSTRAINT hosts_cdn_kind_check CHECK (((cdn_kind IS NULL) OR (cdn_kind IN ('cdn', 'waf', 'cloud')))),
    CONSTRAINT hosts_check CHECK ((num_nonnulls(ip, domain) = 1)),
    CONSTRAINT hosts_check1 CHECK (((cdn_kind IS NULL) = (cdn IS NULL))),
    CONSTRAINT hosts_check2 CHECK (((ip IS NOT NULL) OR ((asn IS NULL) AND (asn_name IS NULL) AND (country IS NULL) AND (os IS NULL) AND (cdn IS NULL) AND (scanned_at IS NULL)))),
    CONSTRAINT hosts_check3 CHECK (((domain IS NOT NULL) OR (probed_at IS NULL))),
    CONSTRAINT hosts_country_check CHECK (((country IS NULL) OR ((country)::text = ''::text) OR ((country)::text ~ '^[A-Z]{2}$'::text))),
    CONSTRAINT hosts_domain_check CHECK (((domain IS NULL) OR (((domain)::text <> ''::text) AND ((domain)::text = lower((domain)::text)) AND ((domain)::text !~ '\.$'::text)))),
    CONSTRAINT hosts_ip_check CHECK (((ip IS NULL) OR (masklen(ip) =
CASE family(ip)
    WHEN 4 THEN 32
    ELSE 128
END))),
    CONSTRAINT hosts_no_self_source CHECK (((source_host_id IS NULL) OR (source_host_id <> id)))
);

CREATE TABLE networks (
    id bigint NOT NULL,
    key text NOT NULL,
    kind character varying(16) NOT NULL,
    name text NOT NULL,
    organization_id bigint,
    owner_host_id bigint,
    cidr text DEFAULT ''::text NOT NULL,
    remark text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT networks_check CHECK (((kind NOT IN ('public', 'local')) OR (organization_id IS NULL))),
    CONSTRAINT networks_check1 CHECK ((((kind)::text = 'local'::text) = (owner_host_id IS NOT NULL))),
    CONSTRAINT networks_check2 CHECK (((id <> 1) OR ((key = 'public'::text) AND ((kind)::text = 'public'::text)))),
    CONSTRAINT networks_key_check CHECK ((key <> ''::text)),
    CONSTRAINT networks_kind_check CHECK ((kind IN ('public', 'local', 'private'))),
    CONSTRAINT networks_name_check CHECK ((name <> ''::text))
);

CREATE TABLE site_ips (
    site_id bigint NOT NULL,
    ip inet NOT NULL,
    first_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    last_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    host_id bigint NOT NULL
);

CREATE TABLE sites (
    id bigint DEFAULT nextval('asset_ids'::regclass) NOT NULL,
    hostname character varying(253) NOT NULL,
    port integer NOT NULL,
    protocol character varying(32),
    security character varying(8) DEFAULT 'plain'::character varying NOT NULL,
    raw_banner text,
    http_status_code integer,
    http_title text,
    http_headers text,
    http_body text,
    icon_hash bigint,
    icon_md5 character varying(32),
    icon_sha256 character varying(64),
    certificate_sha256 character varying(64),
    tls_version character varying(8),
    tls_cipher character varying(64),
    technologies text[] DEFAULT '{}'::text[] NOT NULL,
    body_sha256 character varying(64) GENERATED ALWAYS AS (immutable_text_sha256(NULLIF(http_body, ''::text))) STORED,
    headers_sha256 character varying(64) GENERATED ALWAYS AS (immutable_text_sha256(NULLIF(http_headers, ''::text))) STORED,
    banner_sha256 character varying(64) GENERATED ALWAYS AS (immutable_text_sha256(NULLIF(raw_banner, ''::text))) STORED,
    first_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    last_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    status text DEFAULT 'alive'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    host_id bigint NOT NULL,
    CONSTRAINT sites_certificate_sha256_check CHECK (((certificate_sha256 IS NULL) OR ((certificate_sha256)::text ~ '^[0-9a-f]{64}$'::text))),
    CONSTRAINT sites_http_status_code_check CHECK (((http_status_code IS NULL) OR ((http_status_code >= 100) AND (http_status_code <= 599)))),
    CONSTRAINT sites_icon_md5_check CHECK (((icon_md5 IS NULL) OR ((icon_md5)::text ~ '^[0-9a-f]{32}$'::text))),
    CONSTRAINT sites_icon_sha256_check CHECK (((icon_sha256 IS NULL) OR ((icon_sha256)::text ~ '^[0-9a-f]{64}$'::text))),
    CONSTRAINT sites_port_check CHECK (((port >= 1) AND (port <= 65535))),
    CONSTRAINT sites_protocol_check CHECK (((protocol IS NULL) OR ((protocol)::text = lower((protocol)::text)))),
    CONSTRAINT sites_security_check CHECK ((security IN ('plain', 'tls'))),
    CONSTRAINT sites_status_check CHECK ((status = ANY (ARRAY['alive'::text, 'dead'::text, 'unknown'::text]))),
    CONSTRAINT sites_tls_cipher_check CHECK (((tls_cipher IS NULL) OR ((tls_cipher)::text <> ''::text))),
    CONSTRAINT sites_tls_version_check CHECK (((tls_version IS NULL) OR (tls_version IN ('ssl2', 'ssl3', 'tls1.0', 'tls1.1', 'tls1.2', 'tls1.3'))))
);

CREATE VIEW assets AS
 SELECT 'endpoint'::character varying(16) AS kind,
    e.id,
    h.id AS host_id,
    h.network_id,
    n.key AS network_key,
    h.key AS host,
    e.ip,
    ''::character varying(253) AS hostname,
    e.port,
    e.transport,
    e.protocol,
    e.security,
    e.status,
    e.raw_banner,
    e.banner_sha256,
    e.http_status_code,
    e.http_title,
    e.http_headers,
    e.http_body,
    e.body_sha256,
    e.headers_sha256,
    e.icon_hash,
    e.icon_md5,
    e.icon_sha256,
    e.certificate_sha256,
    c.subject AS certificate_subject,
    c.issuer AS certificate_issuer,
    c.not_before AS certificate_not_before,
    c.not_after AS certificate_not_after,
    c.sans AS certificate_sans,
    c.serial AS certificate_serial,
    e.tls_version,
    e.tls_cipher,
    e.technologies,
    (NULLIF((h.country)::text, ''::text))::character varying(2) AS country,
    h.asn,
    NULLIF(h.asn_name, ''::text) AS asn_name,
    (NULLIF((h.os)::text, ''::text))::character varying(64) AS os,
    e.first_seen_at,
    e.last_seen_at,
    e.created_at,
    e.updated_at
   FROM (((endpoints e
     JOIN hosts h ON ((h.id = e.host_id)))
     JOIN networks n ON ((n.id = h.network_id)))
     LEFT JOIN certificates c ON (((c.sha256)::text = (e.certificate_sha256)::text)))
UNION ALL
 SELECT 'site'::character varying(16) AS kind,
    w.id,
    d.id AS host_id,
    d.network_id,
    n.key AS network_key,
    d.key AS host,
    l.ip,
    w.hostname,
    w.port,
    'tcp'::character varying(8) AS transport,
    w.protocol,
    w.security,
    w.status,
    w.raw_banner,
    w.banner_sha256,
    w.http_status_code,
    w.http_title,
    w.http_headers,
    w.http_body,
    w.body_sha256,
    w.headers_sha256,
    w.icon_hash,
    w.icon_md5,
    w.icon_sha256,
    w.certificate_sha256,
    c.subject AS certificate_subject,
    c.issuer AS certificate_issuer,
    c.not_before AS certificate_not_before,
    c.not_after AS certificate_not_after,
    c.sans AS certificate_sans,
    c.serial AS certificate_serial,
    w.tls_version,
    w.tls_cipher,
    w.technologies,
    (NULLIF((h.country)::text, ''::text))::character varying(2) AS country,
    h.asn,
    NULLIF(h.asn_name, ''::text) AS asn_name,
    (NULLIF((h.os)::text, ''::text))::character varying(64) AS os,
    w.first_seen_at,
    w.last_seen_at,
    w.created_at,
    w.updated_at
   FROM (((((sites w
     JOIN hosts d ON ((d.id = w.host_id)))
     JOIN networks n ON ((n.id = d.network_id)))
     LEFT JOIN LATERAL ( SELECT i.ip,
            i.host_id
           FROM site_ips i
          WHERE (i.site_id = w.id)
          ORDER BY i.last_seen_at DESC, i.ip
         LIMIT 1) l ON (true))
     LEFT JOIN hosts h ON ((h.id = l.host_id)))
     LEFT JOIN certificates c ON (((c.sha256)::text = (w.certificate_sha256)::text)));

CREATE TABLE bridges (
    id bigint NOT NULL,
    organization_id bigint DEFAULT 0 NOT NULL,
    name text NOT NULL,
    hops jsonb DEFAULT '[]'::jsonb NOT NULL,
    is_default boolean DEFAULT false NOT NULL,
    strict boolean DEFAULT false NOT NULL,
    expose boolean DEFAULT false NOT NULL,
    auth_token text DEFAULT ''::text NOT NULL,
    generation bigint DEFAULT 1 NOT NULL,
    status text DEFAULT 'active'::text NOT NULL,
    remark text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    deleted_at timestamp with time zone,
    CONSTRAINT bridges_status_check CHECK ((status = ANY (ARRAY['active'::text, 'disabled'::text])))
);

ALTER TABLE bridges ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME bridges_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE browser_session_states (
    browser_session_id bigint CONSTRAINT browser_session_states_session_id_not_null NOT NULL,
    storage_state jsonb DEFAULT '{}'::jsonb NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT browser_session_states_storage_state_check CHECK ((jsonb_typeof(storage_state) = 'object'::text))
);

CREATE TABLE browser_sessions (
    id bigint NOT NULL,
    key text DEFAULT ''::text NOT NULL,
    organization_id bigint NOT NULL,
    name text DEFAULT ''::text NOT NULL,
    origin text NOT NULL,
    cookie_names jsonb DEFAULT '[]'::jsonb NOT NULL,
    current_url text DEFAULT ''::text NOT NULL,
    active_tab_id text DEFAULT ''::text NOT NULL,
    ttl_sec integer DEFAULT 300 NOT NULL,
    last_active_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone,
    status text DEFAULT 'active'::text NOT NULL,
    remark text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    context_options jsonb DEFAULT '{}'::jsonb NOT NULL,
    lease_holder text DEFAULT ''::text NOT NULL,
    lease_expires_at timestamp with time zone,
    bridge_id bigint,
    CONSTRAINT browser_sessions_context_options_check CHECK ((jsonb_typeof(context_options) = 'object'::text)),
    CONSTRAINT browser_sessions_context_options_keys CHECK (((context_options - ARRAY['viewport'::text, 'user_agent'::text, 'locale'::text, 'timezone_id'::text]) = '{}'::jsonb)),
    CONSTRAINT browser_sessions_cookie_names_check CHECK ((jsonb_typeof(cookie_names) = 'array'::text)),
    CONSTRAINT browser_sessions_status_check CHECK ((status = ANY (ARRAY['active'::text, 'hibernated'::text, 'closed'::text]))),
    CONSTRAINT browser_sessions_ttl_sec_check CHECK (((ttl_sec >= 30) AND (ttl_sec <= 1800)))
);

ALTER TABLE browser_sessions ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME browser_sessions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

ALTER TABLE certificates ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME certificates_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE exclusions (
    id bigint NOT NULL,
    organization_id bigint DEFAULT 0 NOT NULL,
    kind text NOT NULL,
    pattern text NOT NULL,
    category text DEFAULT 'custom'::text NOT NULL,
    reason text DEFAULT ''::text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    expires_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    action text DEFAULT 'all'::text NOT NULL,
    CONSTRAINT exclusions_action_check CHECK ((action = ANY (ARRAY['all'::text, 'survey'::text, 'probe'::text]))),
    CONSTRAINT exclusions_category_check CHECK ((category = ANY (ARRAY['legal'::text, 'infrastructure'::text, 'custom'::text]))),
    CONSTRAINT exclusions_kind_check CHECK ((kind = ANY (ARRAY['cidr'::text, 'ip_range'::text, 'domain'::text])))
);

CREATE SEQUENCE exclusions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE exclusions_id_seq OWNED BY exclusions.id;

CREATE TABLE expkit_intakes (
    id bigint CONSTRAINT okexpkit_intakes_id_not_null NOT NULL,
    expkit_rule_id text CONSTRAINT okexpkit_intakes_okexpkit_rule_id_not_null NOT NULL,
    title text CONSTRAINT okexpkit_intakes_title_not_null NOT NULL,
    rationale text DEFAULT ''::text CONSTRAINT okexpkit_intakes_rationale_not_null NOT NULL,
    vulnerability text DEFAULT ''::text CONSTRAINT okexpkit_intakes_vulnerability_not_null NOT NULL,
    fingerprint_hint text DEFAULT ''::text CONSTRAINT okexpkit_intakes_fingerprint_hint_not_null NOT NULL,
    reproduction_md text DEFAULT ''::text CONSTRAINT okexpkit_intakes_reproduction_md_not_null NOT NULL,
    target_hint text DEFAULT ''::text CONSTRAINT okexpkit_intakes_target_hint_not_null NOT NULL,
    source_organization_id bigint DEFAULT 0 CONSTRAINT okexpkit_intakes_source_organization_id_not_null NOT NULL,
    source_session_id bigint DEFAULT 0 CONSTRAINT okexpkit_intakes_source_session_id_not_null NOT NULL,
    source_finding_id bigint DEFAULT 0 CONSTRAINT okexpkit_intakes_source_finding_id_not_null NOT NULL,
    source_asset_ids bigint[] DEFAULT '{}'::bigint[] CONSTRAINT okexpkit_intakes_source_asset_ids_not_null NOT NULL,
    status text DEFAULT 'pending'::text CONSTRAINT okexpkit_intakes_status_not_null NOT NULL,
    form_session_id bigint DEFAULT 0 CONSTRAINT okexpkit_intakes_form_session_id_not_null NOT NULL,
    review_note text DEFAULT ''::text CONSTRAINT okexpkit_intakes_review_note_not_null NOT NULL,
    installed_sha256 text DEFAULT ''::text CONSTRAINT okexpkit_intakes_installed_sha256_not_null NOT NULL,
    created_at timestamp with time zone DEFAULT now() CONSTRAINT okexpkit_intakes_created_at_not_null NOT NULL,
    updated_at timestamp with time zone DEFAULT now() CONSTRAINT okexpkit_intakes_updated_at_not_null NOT NULL,
    decision_note text DEFAULT ''::text CONSTRAINT okexpkit_intakes_decision_note_not_null NOT NULL,
    CONSTRAINT expkit_intakes_status_check CHECK ((status = ANY (ARRAY['pending'::text, 'authoring'::text, 'installed'::text, 'rejected'::text])))
);

CREATE SEQUENCE expkit_intakes_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE expkit_intakes_id_seq OWNED BY expkit_intakes.id;

CREATE TABLE findings (
    id bigint NOT NULL,
    key text DEFAULT ''::text NOT NULL,
    organization_id bigint NOT NULL,
    title text NOT NULL,
    severity text NOT NULL,
    category text DEFAULT 'other'::text NOT NULL,
    summary text DEFAULT ''::text NOT NULL,
    body_md text DEFAULT ''::text NOT NULL,
    boundaries text DEFAULT ''::text NOT NULL,
    derivation_reason text DEFAULT ''::text NOT NULL,
    expkit_rule_id text DEFAULT ''::text CONSTRAINT findings_okexpkit_rule_id_not_null NOT NULL,
    asset_ids bigint[] DEFAULT '{}'::bigint[] NOT NULL,
    status text DEFAULT 'confirmed'::text NOT NULL,
    remark text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    deleted_at timestamp with time zone,
    host_ids bigint[] DEFAULT '{}'::bigint[] NOT NULL,
    CONSTRAINT findings_category_check CHECK ((category = ANY (ARRAY['broken-access-control'::text, 'security-misconfiguration'::text, 'supply-chain-failures'::text, 'cryptographic-failures'::text, 'injection'::text, 'insecure-design'::text, 'authentication-failures'::text, 'integrity-failures'::text, 'logging-alerting-failures'::text, 'exceptional-conditions'::text, 'other'::text]))),
    CONSTRAINT findings_severity_check CHECK ((severity = ANY (ARRAY['critical'::text, 'high'::text, 'medium'::text, 'low'::text]))),
    CONSTRAINT findings_status_check CHECK ((status = ANY (ARRAY['draft'::text, 'confirmed'::text, 'dispatched'::text, 'retesting'::text, 'fixed'::text, 'accepted'::text, 'false_positive'::text])))
);

ALTER TABLE findings ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME findings_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE fingerprint_intakes (
    id bigint NOT NULL,
    fingerprint_key character varying(64) NOT NULL,
    name character varying(64) NOT NULL,
    category character varying(32) DEFAULT 'service'::character varying NOT NULL,
    rationale text DEFAULT ''::text NOT NULL,
    evidence_md text DEFAULT ''::text NOT NULL,
    dsl_hint text DEFAULT ''::text NOT NULL,
    source_organization_id bigint DEFAULT 0 NOT NULL,
    source_session_id bigint DEFAULT 0 NOT NULL,
    source_asset_ids bigint[] DEFAULT '{}'::bigint[] NOT NULL,
    status text DEFAULT 'pending'::text NOT NULL,
    form_session_id bigint DEFAULT 0 NOT NULL,
    review_note text DEFAULT ''::text NOT NULL,
    installed_fingerprint_id bigint DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    decision_note text DEFAULT ''::text NOT NULL,
    installed_sha256 text DEFAULT ''::text NOT NULL,
    CONSTRAINT fingerprint_intakes_category_check CHECK ((category IN ('protocol', 'server', 'framework', 'middleware', 'database', 'cms', 'service', 'devops', 'network', 'app', 'other'))),
    CONSTRAINT fingerprint_intakes_status_check CHECK ((status = ANY (ARRAY['pending'::text, 'authoring'::text, 'installed'::text, 'rejected'::text])))
);

CREATE SEQUENCE fingerprint_intakes_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE fingerprint_intakes_id_seq OWNED BY fingerprint_intakes.id;

CREATE TABLE fingerprints (
    id bigint NOT NULL,
    key text NOT NULL,
    name character varying(64) NOT NULL,
    category character varying(32) DEFAULT 'service'::character varying NOT NULL,
    rule_dsl text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    status text DEFAULT 'active'::text NOT NULL,
    remark text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT fingerprints_category_check CHECK ((category IN ('protocol', 'server', 'framework', 'middleware', 'database', 'cms', 'service', 'devops', 'network', 'app', 'other'))),
    CONSTRAINT fingerprints_status_check CHECK ((status = ANY (ARRAY['active'::text, 'disabled'::text])))
);

ALTER TABLE fingerprints ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME fingerprints_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE host_networks (
    host_id bigint NOT NULL,
    network_id bigint NOT NULL,
    local_ip inet,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT host_networks_local_ip_check CHECK (((local_ip IS NULL) OR (masklen(local_ip) =
CASE family(local_ip)
    WHEN 4 THEN 32
    ELSE 128
END)))
);

CREATE TABLE host_relations (
    id bigint NOT NULL,
    kind character varying(8) NOT NULL,
    host_id bigint NOT NULL,
    target_host_id bigint NOT NULL,
    first_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    last_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT host_relations_check CHECK ((host_id <> target_host_id)),
    CONSTRAINT host_relations_kind_check CHECK ((kind IN ('a', 'aaaa', 'cname', 'cert', 'origin')))
);

ALTER TABLE host_relations ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME host_relations_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

ALTER TABLE hosts ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME hosts_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE journal (
    id bigint NOT NULL,
    organization_id bigint DEFAULT 0 NOT NULL,
    kind text NOT NULL,
    entity_id text NOT NULL,
    op text NOT NULL,
    actor_kind text NOT NULL,
    actor_id text NOT NULL,
    actor_team_id bigint DEFAULT 0 NOT NULL,
    actor_label text DEFAULT ''::text NOT NULL,
    detail jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT journal_actor_kind_check CHECK ((actor_kind = ANY (ARRAY['user'::text, 'session'::text, 'automator'::text, 'node'::text, 'system'::text]))),
    CONSTRAINT journal_detail_check CHECK ((jsonb_typeof(detail) = 'object'::text))
);

CREATE TABLE journal_deliveries (
    id bigint NOT NULL,
    subscriber text NOT NULL,
    organization_id bigint NOT NULL,
    journal_id bigint,
    attempts integer DEFAULT 0 NOT NULL,
    next_attempt_at timestamp with time zone DEFAULT now() NOT NULL,
    last_error text DEFAULT ''::text NOT NULL
);

ALTER TABLE journal_deliveries ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME journal_deliveries_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

ALTER TABLE journal ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME journal_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

ALTER TABLE networks ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME networks_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE node_tasks (
    id bigint NOT NULL,
    key text NOT NULL,
    kind character varying(16) NOT NULL,
    payload jsonb NOT NULL,
    node_id bigint,
    lease_expires_at timestamp with time zone,
    attempts integer DEFAULT 0 NOT NULL,
    progress jsonb DEFAULT '{}'::jsonb NOT NULL,
    result jsonb DEFAULT '{}'::jsonb NOT NULL,
    error text DEFAULT ''::text NOT NULL,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    status text DEFAULT 'queued'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    network_id bigint DEFAULT 1 NOT NULL,
    target_node_id bigint,
    bridge_id bigint,
    route jsonb DEFAULT '[]'::jsonb NOT NULL,
    bridge_generation bigint,
    claimed_at timestamp with time zone,
    CONSTRAINT node_tasks_attempts_check CHECK ((attempts >= 0)),
    CONSTRAINT node_tasks_check CHECK (((status <> 'running'::text) OR (lease_expires_at IS NOT NULL))),
    CONSTRAINT node_tasks_kind_check CHECK ((kind IN ('ip', 'domain'))),
    CONSTRAINT node_tasks_payload_check CHECK ((jsonb_typeof(payload) = 'object'::text)),
    CONSTRAINT node_tasks_progress_check CHECK ((jsonb_typeof(progress) = 'object'::text)),
    CONSTRAINT node_tasks_result_check CHECK ((jsonb_typeof(result) = 'object'::text)),
    CONSTRAINT node_tasks_route_check CHECK ((jsonb_typeof(route) = 'array'::text)),
    CONSTRAINT node_tasks_status_check CHECK ((status = ANY (ARRAY['queued'::text, 'running'::text, 'succeeded'::text, 'failed'::text])))
);

ALTER TABLE node_tasks ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME node_tasks_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE nodes (
    id bigint NOT NULL,
    name text NOT NULL,
    instance_id text DEFAULT ''::text NOT NULL,
    instance_name text DEFAULT ''::text NOT NULL,
    token_hash character varying(64) NOT NULL,
    version text DEFAULT ''::text NOT NULL,
    protocol integer DEFAULT 0 NOT NULL,
    capacity integer DEFAULT 1 NOT NULL,
    last_heartbeat_at timestamp with time zone,
    status text DEFAULT 'active'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    deleted_at timestamp with time zone,
    network_id bigint DEFAULT 1 NOT NULL,
    CONSTRAINT nodes_capacity_check CHECK ((capacity >= 1)),
    CONSTRAINT nodes_name_check CHECK ((name <> ''::text)),
    CONSTRAINT nodes_protocol_check CHECK ((protocol >= 0)),
    CONSTRAINT nodes_status_check CHECK ((status = ANY (ARRAY['active'::text, 'revoked'::text]))),
    CONSTRAINT nodes_token_hash_check CHECK (((token_hash)::text ~ '^[0-9a-f]{64}$'::text))
);

ALTER TABLE nodes ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME nodes_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE organization_hosts (
    id bigint NOT NULL,
    organization_id bigint NOT NULL,
    host_id bigint NOT NULL,
    source character varying(16) NOT NULL,
    source_host_id bigint,
    created_by_kind text NOT NULL,
    created_by_id text NOT NULL,
    remark text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT organization_hosts_check CHECK ((((source)::text = 'derived'::text) = (source_host_id IS NOT NULL))),
    CONSTRAINT organization_hosts_created_by_kind_check CHECK ((created_by_kind = ANY (ARRAY['user'::text, 'session'::text, 'automator'::text, 'node'::text, 'system'::text]))),
    CONSTRAINT organization_hosts_source_check CHECK ((source IN ('registered', 'derived')))
);

ALTER TABLE organization_hosts ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME organization_hosts_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE organizations (
    id bigint NOT NULL,
    key text NOT NULL,
    name text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE organizations ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME organizations_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE paths (
    id bigint NOT NULL,
    key text NOT NULL,
    organization_id bigint,
    host character varying(255) NOT NULL,
    port integer DEFAULT 0 NOT NULL,
    method character varying(16) DEFAULT 'GET'::character varying NOT NULL,
    path text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    remark text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT paths_host_check CHECK ((((host)::text <> ''::text) AND ((host)::text = lower((host)::text)) AND ((host)::text !~ '\.$'::text))),
    CONSTRAINT paths_method_check CHECK ((((method)::text = upper((method)::text)) AND ((method)::text <> ''::text))),
    CONSTRAINT paths_path_check CHECK ((path ~~ '/%'::text)),
    CONSTRAINT paths_port_check CHECK (((port >= 0) AND (port <= 65535)))
);

ALTER TABLE paths ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME paths_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE probe_rules (
    id bigint NOT NULL,
    key text NOT NULL,
    name character varying(64) NOT NULL,
    kind character varying(32) NOT NULL,
    category character varying(32) DEFAULT 'credential'::character varying NOT NULL,
    pattern text DEFAULT ''::text NOT NULL,
    spec jsonb DEFAULT '{}'::jsonb NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    status text DEFAULT 'active'::text NOT NULL,
    remark text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT probe_rules_category_check CHECK ((category IN ('credential', 'config', 'cloud', 'database', 'storage', 'proxy', 'identity', 'finance', 'other'))),
    CONSTRAINT probe_rules_kind_check CHECK ((kind IN ('file_harvest', 'file_secret', 'db_table', 'bucket_object', 'host_config'))),
    CONSTRAINT probe_rules_spec_check CHECK ((jsonb_typeof(spec) = 'object'::text)),
    CONSTRAINT probe_rules_status_check CHECK ((status = ANY (ARRAY['active'::text, 'disabled'::text])))
);

ALTER TABLE probe_rules ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME probe_rules_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE probe_settings (
    organization_id bigint NOT NULL,
    auto_probe boolean DEFAULT false NOT NULL,
    auto_kinds text[] DEFAULT '{}'::text[] NOT NULL,
    auto_survey_scope text DEFAULT 'off'::text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    max_keys integer DEFAULT 0 NOT NULL,
    CONSTRAINT probe_settings_auto_survey_scope_check CHECK ((auto_survey_scope = ANY (ARRAY['off'::text, 'public'::text, 'all'::text])))
);

CREATE TABLE probes (
    id bigint NOT NULL,
    key text DEFAULT ''::text NOT NULL,
    organization_id bigint NOT NULL,
    error text DEFAULT ''::text NOT NULL,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    status text DEFAULT 'queued'::text NOT NULL,
    remark text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    resource_id bigint CONSTRAINT probes_credential_id_not_null NOT NULL,
    resource_kind character varying(32) CONSTRAINT probes_credential_kind_not_null NOT NULL,
    created_by_id text DEFAULT ''::text NOT NULL,
    route jsonb DEFAULT '[]'::jsonb NOT NULL,
    target_node_id bigint,
    node_id bigint,
    lease_expires_at timestamp with time zone,
    attempts integer DEFAULT 0 NOT NULL,
    progress jsonb DEFAULT '{}'::jsonb NOT NULL,
    result jsonb DEFAULT '{}'::jsonb NOT NULL,
    bridge_id bigint,
    created_by_kind text DEFAULT 'user'::text NOT NULL,
    created_by_team_id bigint DEFAULT 0 NOT NULL,
    created_by_label text DEFAULT ''::text NOT NULL,
    requested_bridge_id bigint,
    bridge_generation bigint,
    cause_journal_id bigint,
    claimed_at timestamp with time zone,
    resource_fingerprint text DEFAULT ''::text CONSTRAINT probes_credential_fingerprint_not_null NOT NULL,
    target_host_id bigint,
    target_network_id bigint,
    CONSTRAINT probes_attempts_check CHECK ((attempts >= 0)),
    CONSTRAINT probes_created_by_kind_check CHECK ((created_by_kind = ANY (ARRAY['user'::text, 'session'::text, 'automator'::text, 'node'::text, 'system'::text]))),
    CONSTRAINT probes_progress_check CHECK ((jsonb_typeof(progress) = 'object'::text)),
    CONSTRAINT probes_resource_kind_check CHECK ((resource_kind IN ('ssh', 'mysql', 'postgresql', 'redis', 'mongodb', 'aws', 'alibaba-cloud', 'tencent-cloud', 's3', 'openai', 'anthropic'))),
    CONSTRAINT probes_result_check CHECK ((jsonb_typeof(result) = 'object'::text)),
    CONSTRAINT probes_route_check CHECK ((jsonb_typeof(route) = 'array'::text)),
    CONSTRAINT probes_running_lease CHECK (((status <> 'running'::text) OR (lease_expires_at IS NOT NULL))),
    CONSTRAINT probes_status_check CHECK ((status = ANY (ARRAY['queued'::text, 'running'::text, 'succeeded'::text, 'failed'::text])))
);

ALTER TABLE probes ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME probes_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE resource_routes (
    resource_id bigint NOT NULL,
    organization_id bigint NOT NULL,
    hops jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT resource_routes_hops_check CHECK (((jsonb_typeof(hops) = 'array'::text) AND ((jsonb_array_length(hops) >= 1) AND (jsonb_array_length(hops) <= 8))))
);

CREATE TABLE resources (
    id bigint CONSTRAINT credentials_id_not_null NOT NULL,
    key text DEFAULT ''::text CONSTRAINT credentials_key_not_null NOT NULL,
    organization_id bigint CONSTRAINT credentials_organization_id_not_null NOT NULL,
    kind character varying(32) CONSTRAINT credentials_kind_not_null NOT NULL,
    title text DEFAULT ''::text CONSTRAINT credentials_title_not_null NOT NULL,
    summary text DEFAULT ''::text CONSTRAINT credentials_summary_not_null NOT NULL,
    address text DEFAULT ''::text CONSTRAINT credentials_address_not_null NOT NULL,
    username text DEFAULT ''::text CONSTRAINT credentials_username_not_null NOT NULL,
    extra jsonb DEFAULT '{}'::jsonb CONSTRAINT credentials_extra_not_null NOT NULL,
    source text DEFAULT ''::text CONSTRAINT credentials_source_not_null NOT NULL,
    status text DEFAULT 'valid'::text CONSTRAINT credentials_status_not_null NOT NULL,
    remark text DEFAULT ''::text CONSTRAINT credentials_remark_not_null NOT NULL,
    created_at timestamp with time zone DEFAULT now() CONSTRAINT credentials_created_at_not_null NOT NULL,
    updated_at timestamp with time zone DEFAULT now() CONSTRAINT credentials_updated_at_not_null NOT NULL,
    deleted_at timestamp with time zone,
    host_id bigint,
    source_method text DEFAULT ''::text CONSTRAINT credentials_source_method_not_null NOT NULL,
    source_host_id bigint,
    source_resource_id bigint,
    password text DEFAULT ''::text CONSTRAINT credentials_password_not_null NOT NULL,
    secret_sha256 character varying(64) DEFAULT ''::character varying CONSTRAINT credentials_secret_sha256_not_null NOT NULL,
    network_id bigint,
    CONSTRAINT resources_extra_check CHECK ((jsonb_typeof(extra) = 'object'::text)),
    CONSTRAINT resources_kind_check CHECK ((kind IN ('ssh', 'mysql', 'postgresql', 'redis', 'mongodb', 'aws', 'alibaba-cloud', 'tencent-cloud', 's3', 'openai', 'anthropic', 'other'))),
    CONSTRAINT resources_no_self_source CHECK (((source_resource_id IS NULL) OR (source_resource_id <> id))),
    CONSTRAINT resources_status_check CHECK ((status = ANY (ARRAY['valid'::text, 'invalid'::text])))
);

ALTER TABLE resources ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME resources_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE survey_derivation (
    organization_id bigint NOT NULL,
    auto_scope text DEFAULT 'all'::text NOT NULL,
    max_depth integer DEFAULT 0 NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT survey_derivation_auto_scope_check CHECK ((auto_scope = ANY (ARRAY['off'::text, 'public'::text, 'all'::text])))
);

CREATE TABLE survey_node_tasks (
    survey_id bigint NOT NULL,
    node_task_id bigint NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE surveys (
    id bigint NOT NULL,
    organization_id bigint,
    host_id bigint NOT NULL,
    host text NOT NULL,
    port integer,
    created_by_kind text NOT NULL,
    created_by_id text NOT NULL,
    summary jsonb DEFAULT '{}'::jsonb NOT NULL,
    error text DEFAULT ''::text NOT NULL,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    status text DEFAULT 'queued'::text NOT NULL,
    remark text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    depth integer DEFAULT 0 NOT NULL,
    source_survey_id bigint,
    created_by_team_id bigint DEFAULT 0 NOT NULL,
    created_by_label text DEFAULT ''::text NOT NULL,
    CONSTRAINT surveys_created_by_kind_check CHECK ((created_by_kind = ANY (ARRAY['user'::text, 'session'::text, 'automator'::text, 'node'::text, 'system'::text]))),
    CONSTRAINT surveys_depth_check CHECK ((depth >= 0)),
    CONSTRAINT surveys_port_check CHECK (((port IS NULL) OR ((port >= 1) AND (port <= 65535)))),
    CONSTRAINT surveys_status_check CHECK ((status = ANY (ARRAY['queued'::text, 'running'::text, 'succeeded'::text, 'failed'::text]))),
    CONSTRAINT surveys_summary_check CHECK ((jsonb_typeof(summary) = 'object'::text))
);

ALTER TABLE surveys ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME surveys_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

ALTER TABLE ONLY exclusions ALTER COLUMN id SET DEFAULT nextval('exclusions_id_seq'::regclass);

ALTER TABLE ONLY expkit_intakes ALTER COLUMN id SET DEFAULT nextval('expkit_intakes_id_seq'::regclass);

ALTER TABLE ONLY fingerprint_intakes ALTER COLUMN id SET DEFAULT nextval('fingerprint_intakes_id_seq'::regclass);

ALTER TABLE ONLY bridges
    ADD CONSTRAINT bridges_pkey PRIMARY KEY (id);

ALTER TABLE ONLY browser_session_states
    ADD CONSTRAINT browser_session_states_pkey PRIMARY KEY (browser_session_id);

ALTER TABLE ONLY browser_sessions
    ADD CONSTRAINT browser_sessions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY certificates
    ADD CONSTRAINT certificates_pkey PRIMARY KEY (id);

ALTER TABLE ONLY certificates
    ADD CONSTRAINT certificates_sha256_key UNIQUE (sha256);

ALTER TABLE ONLY endpoints
    ADD CONSTRAINT endpoints_host_port_transport_key UNIQUE (host_id, port, transport);

ALTER TABLE ONLY endpoints
    ADD CONSTRAINT endpoints_pkey PRIMARY KEY (id);

ALTER TABLE ONLY exclusions
    ADD CONSTRAINT exclusions_organization_id_kind_pattern_key UNIQUE (organization_id, kind, pattern);

ALTER TABLE ONLY exclusions
    ADD CONSTRAINT exclusions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY expkit_intakes
    ADD CONSTRAINT expkit_intakes_pkey PRIMARY KEY (id);

ALTER TABLE ONLY findings
    ADD CONSTRAINT findings_pkey PRIMARY KEY (id);

ALTER TABLE ONLY fingerprint_intakes
    ADD CONSTRAINT fingerprint_intakes_pkey PRIMARY KEY (id);

ALTER TABLE ONLY fingerprints
    ADD CONSTRAINT fingerprints_key_key UNIQUE (key);

ALTER TABLE ONLY fingerprints
    ADD CONSTRAINT fingerprints_name_key UNIQUE (name);

ALTER TABLE ONLY fingerprints
    ADD CONSTRAINT fingerprints_pkey PRIMARY KEY (id);

ALTER TABLE ONLY host_networks
    ADD CONSTRAINT host_networks_pkey PRIMARY KEY (host_id, network_id);

ALTER TABLE ONLY host_relations
    ADD CONSTRAINT host_relations_host_id_kind_target_host_id_key UNIQUE (host_id, kind, target_host_id);

ALTER TABLE ONLY host_relations
    ADD CONSTRAINT host_relations_pkey PRIMARY KEY (id);

ALTER TABLE ONLY hosts
    ADD CONSTRAINT hosts_key_key UNIQUE (key);

ALTER TABLE ONLY hosts
    ADD CONSTRAINT hosts_network_domain_key UNIQUE (network_id, domain);

ALTER TABLE ONLY hosts
    ADD CONSTRAINT hosts_network_ip_key UNIQUE (network_id, ip);

ALTER TABLE ONLY hosts
    ADD CONSTRAINT hosts_pkey PRIMARY KEY (id);

ALTER TABLE ONLY journal_deliveries
    ADD CONSTRAINT journal_deliveries_pkey PRIMARY KEY (id);

ALTER TABLE ONLY journal
    ADD CONSTRAINT journal_pkey PRIMARY KEY (id);

ALTER TABLE ONLY networks
    ADD CONSTRAINT networks_key_key UNIQUE (key);

ALTER TABLE ONLY networks
    ADD CONSTRAINT networks_pkey PRIMARY KEY (id);

ALTER TABLE ONLY node_tasks
    ADD CONSTRAINT node_tasks_pkey PRIMARY KEY (id);

ALTER TABLE ONLY nodes
    ADD CONSTRAINT nodes_pkey PRIMARY KEY (id);

ALTER TABLE ONLY nodes
    ADD CONSTRAINT nodes_token_hash_key UNIQUE (token_hash);

ALTER TABLE ONLY organization_hosts
    ADD CONSTRAINT organization_hosts_organization_id_host_id_source_host_id_key UNIQUE NULLS NOT DISTINCT (organization_id, host_id, source_host_id);

ALTER TABLE ONLY organization_hosts
    ADD CONSTRAINT organization_hosts_pkey PRIMARY KEY (id);

ALTER TABLE ONLY organizations
    ADD CONSTRAINT organizations_key_key UNIQUE (key);

ALTER TABLE ONLY organizations
    ADD CONSTRAINT organizations_pkey PRIMARY KEY (id);

ALTER TABLE ONLY paths
    ADD CONSTRAINT paths_key_key UNIQUE (key);

ALTER TABLE paths
    ADD CONSTRAINT paths_organization_id_check CHECK ((organization_id IS NOT NULL)) NOT VALID;

ALTER TABLE ONLY paths
    ADD CONSTRAINT paths_pkey PRIMARY KEY (id);

ALTER TABLE ONLY probe_rules
    ADD CONSTRAINT probe_rules_key_key UNIQUE (key);

ALTER TABLE ONLY probe_rules
    ADD CONSTRAINT probe_rules_name_key UNIQUE (name);

ALTER TABLE ONLY probe_rules
    ADD CONSTRAINT probe_rules_pkey PRIMARY KEY (id);

ALTER TABLE ONLY probe_settings
    ADD CONSTRAINT probe_settings_pkey PRIMARY KEY (organization_id);

ALTER TABLE ONLY probes
    ADD CONSTRAINT probes_pkey PRIMARY KEY (id);

ALTER TABLE ONLY resource_routes
    ADD CONSTRAINT resource_routes_pkey PRIMARY KEY (resource_id);

ALTER TABLE ONLY resources
    ADD CONSTRAINT resources_pkey PRIMARY KEY (id);

ALTER TABLE ONLY site_ips
    ADD CONSTRAINT site_ips_pkey PRIMARY KEY (site_id, host_id);

ALTER TABLE ONLY sites
    ADD CONSTRAINT sites_host_port_key UNIQUE (host_id, port);

ALTER TABLE ONLY sites
    ADD CONSTRAINT sites_pkey PRIMARY KEY (id);

ALTER TABLE ONLY survey_derivation
    ADD CONSTRAINT survey_derivation_pkey PRIMARY KEY (organization_id);

ALTER TABLE ONLY survey_node_tasks
    ADD CONSTRAINT survey_node_tasks_pkey PRIMARY KEY (survey_id, node_task_id);

ALTER TABLE ONLY surveys
    ADD CONSTRAINT surveys_pkey PRIMARY KEY (id);

CREATE INDEX idx_browser_sessions_org_active ON browser_sessions USING btree (organization_id, last_active_at DESC);

CREATE INDEX idx_endpoints_banner_trgm ON endpoints USING gin (raw_banner gin_trgm_ops);

CREATE INDEX idx_endpoints_certificate ON endpoints USING btree (certificate_sha256) WHERE (certificate_sha256 IS NOT NULL);

CREATE INDEX idx_endpoints_headers_trgm ON endpoints USING gin (http_headers gin_trgm_ops);

CREATE INDEX idx_endpoints_icon_hash ON endpoints USING btree (icon_hash) WHERE (icon_hash IS NOT NULL);

CREATE INDEX idx_endpoints_ip ON endpoints USING btree (ip);

CREATE INDEX idx_endpoints_last_seen_at ON endpoints USING btree (last_seen_at DESC, id DESC);

CREATE INDEX idx_endpoints_port ON endpoints USING btree (port);

CREATE INDEX idx_endpoints_tech_trgm ON endpoints USING gin (immutable_array_to_string(technologies, ','::text) gin_trgm_ops);

CREATE INDEX idx_endpoints_title_trgm ON endpoints USING gin (http_title gin_trgm_ops);

CREATE INDEX idx_exclusions_org_enabled ON exclusions USING btree (organization_id, enabled);

CREATE INDEX idx_expkit_intakes_status_updated ON expkit_intakes USING btree (status, updated_at DESC);

CREATE INDEX idx_findings_assets ON findings USING gin (asset_ids) WHERE (deleted_at IS NULL);

CREATE INDEX idx_findings_hosts ON findings USING gin (host_ids) WHERE (deleted_at IS NULL);

CREATE INDEX idx_findings_organization_severity ON findings USING btree (organization_id, severity);

CREATE INDEX idx_fingerprint_intakes_status_updated ON fingerprint_intakes USING btree (status, updated_at DESC);

CREATE INDEX idx_host_networks_network ON host_networks USING btree (network_id);

CREATE INDEX idx_host_relations_target ON host_relations USING btree (target_host_id, kind);

CREATE INDEX idx_hosts_asn_ip ON hosts USING btree (asn, ip);

CREATE INDEX idx_hosts_key_trgm ON hosts USING gin (key gin_trgm_ops);

CREATE INDEX idx_hosts_network ON hosts USING btree (network_id, id DESC);

CREATE INDEX idx_hosts_source_host ON hosts USING btree (source_host_id) WHERE (source_host_id IS NOT NULL);

CREATE INDEX idx_hosts_source_survey ON hosts USING btree (source_survey_id) WHERE (source_survey_id IS NOT NULL);

CREATE INDEX idx_journal_created ON journal USING btree (created_at);

CREATE INDEX idx_journal_deliveries_due ON journal_deliveries USING btree (subscriber, next_attempt_at, organization_id);

CREATE INDEX idx_journal_entity ON journal USING btree (kind, entity_id, id);

CREATE INDEX idx_journal_organization ON journal USING btree (organization_id, id);

CREATE INDEX idx_networks_org ON networks USING btree (organization_id, kind);

CREATE INDEX idx_networks_owner_host ON networks USING btree (owner_host_id) WHERE (owner_host_id IS NOT NULL);

CREATE UNIQUE INDEX idx_node_tasks_active_key ON node_tasks USING btree (key) WHERE (status = ANY (ARRAY['queued'::text, 'running'::text]));

CREATE INDEX idx_node_tasks_network_status ON node_tasks USING btree (network_id, status, id);

CREATE INDEX idx_node_tasks_queued_target ON node_tasks USING btree (target_node_id) WHERE ((status = 'queued'::text) AND (target_node_id IS NOT NULL));

CREATE INDEX idx_node_tasks_status ON node_tasks USING btree (status, id);

CREATE UNIQUE INDEX idx_nodes_active_name ON nodes USING btree (name) WHERE (status = 'active'::text);

CREATE INDEX idx_organization_hosts_host ON organization_hosts USING btree (host_id);

CREATE INDEX idx_organization_hosts_source ON organization_hosts USING btree (source_host_id) WHERE (source_host_id IS NOT NULL);

CREATE INDEX idx_paths_organization_host ON paths USING btree (organization_id, host);

CREATE INDEX idx_probes_active_bridge ON probes USING btree (bridge_id) WHERE (status = ANY (ARRAY['queued'::text, 'running'::text]));

CREATE UNIQUE INDEX idx_probes_active_resource ON probes USING btree (resource_id) WHERE (status = ANY (ARRAY['queued'::text, 'running'::text]));

CREATE INDEX idx_probes_organization ON probes USING btree (organization_id, id DESC);

CREATE INDEX idx_probes_queued_target_node ON probes USING btree (target_node_id) WHERE (status = 'queued'::text);

CREATE INDEX idx_probes_resource ON probes USING btree (resource_id, id DESC);

CREATE INDEX idx_probes_status ON probes USING btree (status, created_at);

CREATE INDEX idx_resource_routes_organization ON resource_routes USING btree (organization_id);

CREATE INDEX idx_resources_host ON resources USING btree (host_id) WHERE ((host_id IS NOT NULL) AND (deleted_at IS NULL));

CREATE UNIQUE INDEX idx_resources_identity ON resources USING btree (organization_id, kind, COALESCE(network_id, (0)::bigint), address, username, secret_sha256) WHERE (deleted_at IS NULL);

CREATE INDEX idx_resources_network ON resources USING btree (network_id) WHERE ((network_id IS NOT NULL) AND (deleted_at IS NULL));

CREATE INDEX idx_resources_organization ON resources USING btree (organization_id, kind);

CREATE INDEX idx_resources_secret ON resources USING btree (organization_id, kind, secret_sha256) WHERE (deleted_at IS NULL);

CREATE INDEX idx_resources_source_host ON resources USING btree (source_host_id) WHERE ((source_host_id IS NOT NULL) AND (deleted_at IS NULL));

CREATE INDEX idx_resources_source_resource ON resources USING btree (source_resource_id) WHERE (source_resource_id IS NOT NULL);

CREATE INDEX idx_site_ips_host ON site_ips USING btree (host_id);

CREATE INDEX idx_site_ips_ip ON site_ips USING btree (ip);

CREATE INDEX idx_site_ips_latest ON site_ips USING btree (site_id, last_seen_at DESC);

CREATE INDEX idx_sites_banner_trgm ON sites USING gin (raw_banner gin_trgm_ops);

CREATE INDEX idx_sites_certificate ON sites USING btree (certificate_sha256) WHERE (certificate_sha256 IS NOT NULL);

CREATE INDEX idx_sites_headers_trgm ON sites USING gin (http_headers gin_trgm_ops);

CREATE INDEX idx_sites_hostname_trgm ON sites USING gin (hostname gin_trgm_ops);

CREATE INDEX idx_sites_icon_hash ON sites USING btree (icon_hash) WHERE (icon_hash IS NOT NULL);

CREATE INDEX idx_sites_last_seen_at ON sites USING btree (last_seen_at DESC, id DESC);

CREATE INDEX idx_sites_port ON sites USING btree (port);

CREATE INDEX idx_sites_tech_trgm ON sites USING gin (immutable_array_to_string(technologies, ','::text) gin_trgm_ops);

CREATE INDEX idx_sites_title_trgm ON sites USING gin (http_title gin_trgm_ops);

CREATE INDEX idx_survey_node_tasks_task ON survey_node_tasks USING btree (node_task_id);

CREATE INDEX idx_surveys_host ON surveys USING btree (host_id, id DESC);

CREATE INDEX idx_surveys_organization_host ON surveys USING btree (organization_id, host_id, id DESC);

CREATE INDEX idx_surveys_source ON surveys USING btree (source_survey_id) WHERE (source_survey_id IS NOT NULL);

CREATE INDEX idx_surveys_status ON surveys USING btree (status, created_at);

CREATE UNIQUE INDEX uq_bridges_org_default ON bridges USING btree (organization_id) WHERE (is_default AND (deleted_at IS NULL));

CREATE UNIQUE INDEX uq_bridges_org_name ON bridges USING btree (organization_id, lower(name)) WHERE (deleted_at IS NULL);

CREATE UNIQUE INDEX uq_browser_sessions_key_live ON browser_sessions USING btree (key) WHERE ((key <> ''::text) AND (status = ANY (ARRAY['active'::text, 'hibernated'::text])));

CREATE UNIQUE INDEX uq_expkit_intakes_authoring_expkit_rule_id ON expkit_intakes USING btree (expkit_rule_id) WHERE (status = 'authoring'::text);

CREATE UNIQUE INDEX uq_fingerprint_intakes_authoring_fingerprint_key ON fingerprint_intakes USING btree (fingerprint_key) WHERE (status = 'authoring'::text);

CREATE UNIQUE INDEX uq_journal_deliveries_entry ON journal_deliveries USING btree (journal_id, subscriber, organization_id) WHERE (journal_id IS NOT NULL);

CREATE UNIQUE INDEX uq_journal_deliveries_resync ON journal_deliveries USING btree (subscriber, organization_id) WHERE (journal_id IS NULL);

CREATE UNIQUE INDEX uq_probes_cause_journal ON probes USING btree (cause_journal_id) WHERE (cause_journal_id IS NOT NULL);

CREATE TRIGGER trg_bridges_updated_at BEFORE UPDATE ON bridges FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_browser_session_states_updated_at BEFORE UPDATE ON browser_session_states FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_browser_sessions_updated_at BEFORE UPDATE ON browser_sessions FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_certificates_updated_at BEFORE UPDATE ON certificates FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_endpoints_updated_at BEFORE UPDATE ON endpoints FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_exclusions_updated_at BEFORE UPDATE ON exclusions FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_findings_updated_at BEFORE UPDATE ON findings FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_fingerprint_intakes_updated_at BEFORE UPDATE ON fingerprint_intakes FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_fingerprints_updated_at BEFORE UPDATE ON fingerprints FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_host_networks_updated_at BEFORE UPDATE ON host_networks FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_host_relations_updated_at BEFORE UPDATE ON host_relations FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_hosts_set_key BEFORE INSERT OR UPDATE OF network_id, ip, domain ON hosts FOR EACH ROW EXECUTE FUNCTION set_host_key();

CREATE TRIGGER trg_hosts_updated_at BEFORE UPDATE ON hosts FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_networks_updated_at BEFORE UPDATE ON networks FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_node_tasks_updated_at BEFORE UPDATE ON node_tasks FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_nodes_updated_at BEFORE UPDATE ON nodes FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_organizations_updated_at BEFORE UPDATE ON organizations FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_paths_updated_at BEFORE UPDATE ON paths FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_probe_rules_updated_at BEFORE UPDATE ON probe_rules FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_probes_updated_at BEFORE UPDATE ON probes FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_resource_routes_updated_at BEFORE UPDATE ON resource_routes FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_resources_updated_at BEFORE UPDATE ON resources FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_site_ips_updated_at BEFORE UPDATE ON site_ips FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_sites_updated_at BEFORE UPDATE ON sites FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_surveys_updated_at BEFORE UPDATE ON surveys FOR EACH ROW EXECUTE FUNCTION set_updated_at();

ALTER TABLE ONLY browser_session_states
    ADD CONSTRAINT browser_session_states_session_id_fkey FOREIGN KEY (browser_session_id) REFERENCES browser_sessions(id) ON DELETE CASCADE;

ALTER TABLE ONLY browser_sessions
    ADD CONSTRAINT browser_sessions_bridge_id_fkey FOREIGN KEY (bridge_id) REFERENCES bridges(id) ON DELETE SET NULL;

ALTER TABLE ONLY browser_sessions
    ADD CONSTRAINT browser_sessions_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES organizations(id) ON DELETE CASCADE;

ALTER TABLE ONLY endpoints
    ADD CONSTRAINT endpoints_certificate_sha256_fkey FOREIGN KEY (certificate_sha256) REFERENCES certificates(sha256) ON DELETE SET NULL;

ALTER TABLE ONLY endpoints
    ADD CONSTRAINT endpoints_host_id_fkey FOREIGN KEY (host_id) REFERENCES hosts(id) ON DELETE CASCADE;

ALTER TABLE ONLY findings
    ADD CONSTRAINT findings_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES organizations(id) ON DELETE CASCADE;

ALTER TABLE ONLY host_networks
    ADD CONSTRAINT host_networks_host_id_fkey FOREIGN KEY (host_id) REFERENCES hosts(id) ON DELETE CASCADE;

ALTER TABLE ONLY host_networks
    ADD CONSTRAINT host_networks_network_id_fkey FOREIGN KEY (network_id) REFERENCES networks(id) ON DELETE CASCADE;

ALTER TABLE ONLY host_relations
    ADD CONSTRAINT host_relations_host_id_fkey FOREIGN KEY (host_id) REFERENCES hosts(id) ON DELETE CASCADE;

ALTER TABLE ONLY host_relations
    ADD CONSTRAINT host_relations_target_host_id_fkey FOREIGN KEY (target_host_id) REFERENCES hosts(id) ON DELETE CASCADE;

ALTER TABLE ONLY hosts
    ADD CONSTRAINT hosts_network_id_fkey FOREIGN KEY (network_id) REFERENCES networks(id) ON DELETE RESTRICT;

ALTER TABLE ONLY hosts
    ADD CONSTRAINT hosts_source_host_id_fkey FOREIGN KEY (source_host_id) REFERENCES hosts(id) ON DELETE SET NULL;

ALTER TABLE ONLY hosts
    ADD CONSTRAINT hosts_source_survey_id_fkey FOREIGN KEY (source_survey_id) REFERENCES surveys(id) ON DELETE SET NULL;

ALTER TABLE ONLY journal_deliveries
    ADD CONSTRAINT journal_deliveries_journal_id_fkey FOREIGN KEY (journal_id) REFERENCES journal(id);

ALTER TABLE ONLY networks
    ADD CONSTRAINT networks_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES organizations(id) ON DELETE SET NULL;

ALTER TABLE ONLY networks
    ADD CONSTRAINT networks_owner_host_id_fkey FOREIGN KEY (owner_host_id) REFERENCES hosts(id) ON DELETE RESTRICT;

ALTER TABLE ONLY node_tasks
    ADD CONSTRAINT node_tasks_bridge_id_fkey FOREIGN KEY (bridge_id) REFERENCES bridges(id) ON DELETE SET NULL;

ALTER TABLE ONLY node_tasks
    ADD CONSTRAINT node_tasks_network_id_fkey FOREIGN KEY (network_id) REFERENCES networks(id) ON DELETE CASCADE;

ALTER TABLE ONLY node_tasks
    ADD CONSTRAINT node_tasks_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE SET NULL;

ALTER TABLE ONLY node_tasks
    ADD CONSTRAINT node_tasks_target_node_id_fkey FOREIGN KEY (target_node_id) REFERENCES nodes(id) ON DELETE SET NULL;

ALTER TABLE ONLY nodes
    ADD CONSTRAINT nodes_network_id_fkey FOREIGN KEY (network_id) REFERENCES networks(id) ON DELETE RESTRICT;

ALTER TABLE ONLY organization_hosts
    ADD CONSTRAINT organization_hosts_host_id_fkey FOREIGN KEY (host_id) REFERENCES hosts(id) ON DELETE CASCADE;

ALTER TABLE ONLY organization_hosts
    ADD CONSTRAINT organization_hosts_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES organizations(id) ON DELETE CASCADE;

ALTER TABLE ONLY organization_hosts
    ADD CONSTRAINT organization_hosts_source_host_id_fkey FOREIGN KEY (source_host_id) REFERENCES hosts(id) ON DELETE CASCADE;

ALTER TABLE ONLY paths
    ADD CONSTRAINT paths_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES organizations(id) ON DELETE CASCADE;

ALTER TABLE ONLY probes
    ADD CONSTRAINT probes_bridge_id_fkey FOREIGN KEY (bridge_id) REFERENCES bridges(id) ON DELETE SET NULL;

ALTER TABLE ONLY probes
    ADD CONSTRAINT probes_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE SET NULL;

ALTER TABLE ONLY probes
    ADD CONSTRAINT probes_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES organizations(id) ON DELETE CASCADE;

ALTER TABLE ONLY probes
    ADD CONSTRAINT probes_requested_bridge_id_fkey FOREIGN KEY (requested_bridge_id) REFERENCES bridges(id) ON DELETE SET NULL;

ALTER TABLE ONLY probes
    ADD CONSTRAINT probes_resource_id_fkey FOREIGN KEY (resource_id) REFERENCES resources(id) ON DELETE CASCADE;

ALTER TABLE ONLY probes
    ADD CONSTRAINT probes_target_node_id_fkey FOREIGN KEY (target_node_id) REFERENCES nodes(id) ON DELETE SET NULL;

ALTER TABLE ONLY resource_routes
    ADD CONSTRAINT resource_routes_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES organizations(id) ON DELETE CASCADE;

ALTER TABLE ONLY resource_routes
    ADD CONSTRAINT resource_routes_resource_id_fkey FOREIGN KEY (resource_id) REFERENCES resources(id) ON DELETE CASCADE;

ALTER TABLE ONLY resources
    ADD CONSTRAINT resources_host_id_fkey FOREIGN KEY (host_id) REFERENCES hosts(id) ON DELETE SET NULL;

ALTER TABLE ONLY resources
    ADD CONSTRAINT resources_network_id_fkey FOREIGN KEY (network_id) REFERENCES networks(id) ON DELETE SET NULL;

ALTER TABLE ONLY resources
    ADD CONSTRAINT resources_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES organizations(id) ON DELETE CASCADE;

ALTER TABLE ONLY resources
    ADD CONSTRAINT resources_source_host_id_fkey FOREIGN KEY (source_host_id) REFERENCES hosts(id) ON DELETE SET NULL;

ALTER TABLE ONLY resources
    ADD CONSTRAINT resources_source_resource_id_fkey FOREIGN KEY (source_resource_id) REFERENCES resources(id) ON DELETE SET NULL;

ALTER TABLE ONLY site_ips
    ADD CONSTRAINT site_ips_host_id_fkey FOREIGN KEY (host_id) REFERENCES hosts(id) ON DELETE CASCADE;

ALTER TABLE ONLY site_ips
    ADD CONSTRAINT site_ips_site_id_fkey FOREIGN KEY (site_id) REFERENCES sites(id) ON DELETE CASCADE;

ALTER TABLE ONLY sites
    ADD CONSTRAINT sites_certificate_sha256_fkey FOREIGN KEY (certificate_sha256) REFERENCES certificates(sha256) ON DELETE SET NULL;

ALTER TABLE ONLY sites
    ADD CONSTRAINT sites_host_id_fkey FOREIGN KEY (host_id) REFERENCES hosts(id) ON DELETE CASCADE;

ALTER TABLE ONLY survey_node_tasks
    ADD CONSTRAINT survey_node_tasks_node_task_id_fkey FOREIGN KEY (node_task_id) REFERENCES node_tasks(id) ON DELETE CASCADE;

ALTER TABLE ONLY survey_node_tasks
    ADD CONSTRAINT survey_node_tasks_survey_id_fkey FOREIGN KEY (survey_id) REFERENCES surveys(id) ON DELETE CASCADE;

ALTER TABLE ONLY surveys
    ADD CONSTRAINT surveys_host_id_fkey FOREIGN KEY (host_id) REFERENCES hosts(id) ON DELETE CASCADE;

ALTER TABLE ONLY surveys
    ADD CONSTRAINT surveys_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES organizations(id) ON DELETE CASCADE;

ALTER TABLE ONLY surveys
    ADD CONSTRAINT surveys_source_survey_id_fkey FOREIGN KEY (source_survey_id) REFERENCES surveys(id) ON DELETE SET NULL;

INSERT INTO exclusions (id, organization_id, kind, pattern, category, reason, enabled, expires_at, action) VALUES
    (1, 0, 'domain', '*.gov.cn', 'legal', 'Government domains (CN)', true, NULL, 'all'),
    (2, 0, 'domain', '*.mil.cn', 'legal', 'Military domains (CN)', true, NULL, 'all'),
    (3, 0, 'domain', '*.edu.cn', 'legal', 'University and education domains (CN)', true, NULL, 'all'),
    (4, 0, 'domain', '*.ac.cn', 'legal', 'Academic research institution domains (CN)', true, NULL, 'all'),
    (5, 0, 'domain', '*.gov', 'legal', 'Government top-level domain', true, NULL, 'all'),
    (6, 0, 'domain', '*.mil', 'legal', 'Military top-level domain', true, NULL, 'all'),
    (7, 0, 'domain', '*.edu', 'legal', 'Education top-level domain', true, NULL, 'all'),
    (8, 0, 'domain', '*.hospital', 'legal', 'Hospital top-level domain', true, NULL, 'all'),
    (9, 0, 'domain', '*.nhs.uk', 'legal', 'National Health Service domains (UK)', true, NULL, 'all'),
    (10, 0, 'domain', '*.aliyuncs.com', 'infrastructure', 'Alibaba Cloud service endpoints (OSS, SLB, APIs)', true, NULL, 'survey'),
    (11, 0, 'domain', '*.myqcloud.com', 'infrastructure', 'Tencent Cloud service endpoints (COS, APIs)', true, NULL, 'survey'),
    (12, 0, 'domain', '*.tencentcloudapi.com', 'infrastructure', 'Tencent Cloud API endpoints', true, NULL, 'survey'),
    (13, 0, 'domain', '*.myhuaweicloud.com', 'infrastructure', 'Huawei Cloud service endpoints (OBS, APIs)', true, NULL, 'survey'),
    (14, 0, 'domain', '*.bcebos.com', 'infrastructure', 'Baidu AI Cloud object storage (BOS)', true, NULL, 'survey'),
    (15, 0, 'domain', '*.baidubce.com', 'infrastructure', 'Baidu AI Cloud API endpoints', true, NULL, 'survey'),
    (16, 0, 'domain', '*.volces.com', 'infrastructure', 'Volcano Engine service endpoints (TOS, APIs)', true, NULL, 'survey'),
    (17, 0, 'domain', '*.ksyuncs.com', 'infrastructure', 'Kingsoft Cloud object storage (KS3)', true, NULL, 'survey'),
    (18, 0, 'domain', '*.amazonaws.com', 'infrastructure', 'AWS service endpoints (S3, EC2, ELB, APIs)', true, NULL, 'survey'),
    (19, 0, 'domain', '*.amazonaws.com.cn', 'infrastructure', 'AWS China service endpoints', true, NULL, 'survey'),
    (20, 0, 'domain', '*.windows.net', 'infrastructure', 'Azure service endpoints (Storage, SQL)', true, NULL, 'survey'),
    (21, 0, 'domain', '*.chinacloudapi.cn', 'infrastructure', 'Azure China service endpoints', true, NULL, 'survey'),
    (22, 0, 'domain', '*.googleapis.com', 'infrastructure', 'Google Cloud API endpoints (Cloud Storage)', true, NULL, 'survey'),
    (23, 0, 'domain', '*.googleusercontent.com', 'infrastructure', 'Google Cloud hosted content and VM reverse DNS', true, NULL, 'survey'),
    (24, 0, 'domain', '*.oraclecloud.com', 'infrastructure', 'Oracle Cloud service endpoints (Object Storage, APIs)', true, NULL, 'survey'),
    (25, 0, 'domain', '*.digitaloceanspaces.com', 'infrastructure', 'DigitalOcean Spaces object storage', true, NULL, 'survey'),
    (26, 0, 'domain', '*.cloudfront.net', 'infrastructure', 'Amazon CloudFront CDN edge', true, NULL, 'survey'),
    (27, 0, 'domain', '*.azureedge.net', 'infrastructure', 'Azure CDN edge', true, NULL, 'survey'),
    (28, 0, 'domain', '*.azurefd.net', 'infrastructure', 'Azure Front Door edge', true, NULL, 'survey'),
    (29, 0, 'domain', '*.cloudflare.net', 'infrastructure', 'Cloudflare CDN edge', true, NULL, 'survey'),
    (30, 0, 'domain', '*.cloudflaressl.com', 'infrastructure', 'Cloudflare edge certificates', true, NULL, 'survey'),
    (31, 0, 'domain', '*.akamai.net', 'infrastructure', 'Akamai CDN edge', true, NULL, 'survey'),
    (32, 0, 'domain', '*.akamaiedge.net', 'infrastructure', 'Akamai CDN edge', true, NULL, 'survey'),
    (33, 0, 'domain', '*.akamaized.net', 'infrastructure', 'Akamai CDN edge', true, NULL, 'survey'),
    (34, 0, 'domain', '*.edgekey.net', 'infrastructure', 'Akamai CDN edge', true, NULL, 'survey'),
    (35, 0, 'domain', '*.edgesuite.net', 'infrastructure', 'Akamai CDN edge', true, NULL, 'survey'),
    (36, 0, 'domain', '*.fastly.net', 'infrastructure', 'Fastly CDN edge', true, NULL, 'survey'),
    (37, 0, 'domain', '*.fastlylb.net', 'infrastructure', 'Fastly CDN edge', true, NULL, 'survey'),
    (38, 0, 'domain', '*.edgecastcdn.net', 'infrastructure', 'Edgecast CDN edge', true, NULL, 'survey'),
    (39, 0, 'domain', '*.cdn.dnsv1.com', 'infrastructure', 'Tencent Cloud CDN edge', true, NULL, 'survey'),
    (40, 0, 'domain', '*.wscdns.com', 'infrastructure', 'Wangsu CDN edge', true, NULL, 'survey'),
    (41, 0, 'domain', '*.upaiyun.com', 'infrastructure', 'Upyun CDN and storage', true, NULL, 'survey'),
    (42, 0, 'cidr', '8.8.8.8/32', 'infrastructure', 'Public DNS resolver (Google)', true, NULL, 'survey'),
    (43, 0, 'cidr', '8.8.4.4/32', 'infrastructure', 'Public DNS resolver (Google)', true, NULL, 'survey'),
    (44, 0, 'cidr', '2001:4860:4860::8888/128', 'infrastructure', 'Public DNS resolver (Google)', true, NULL, 'survey'),
    (45, 0, 'cidr', '2001:4860:4860::8844/128', 'infrastructure', 'Public DNS resolver (Google)', true, NULL, 'survey'),
    (46, 0, 'cidr', '1.1.1.1/32', 'infrastructure', 'Public DNS resolver (Cloudflare)', true, NULL, 'survey'),
    (47, 0, 'cidr', '1.0.0.1/32', 'infrastructure', 'Public DNS resolver (Cloudflare)', true, NULL, 'survey'),
    (48, 0, 'cidr', '2606:4700:4700::1111/128', 'infrastructure', 'Public DNS resolver (Cloudflare)', true, NULL, 'survey'),
    (49, 0, 'cidr', '2606:4700:4700::1001/128', 'infrastructure', 'Public DNS resolver (Cloudflare)', true, NULL, 'survey'),
    (50, 0, 'cidr', '9.9.9.9/32', 'infrastructure', 'Public DNS resolver (Quad9)', true, NULL, 'survey'),
    (51, 0, 'cidr', '208.67.222.222/32', 'infrastructure', 'Public DNS resolver (OpenDNS)', true, NULL, 'survey'),
    (52, 0, 'cidr', '208.67.220.220/32', 'infrastructure', 'Public DNS resolver (OpenDNS)', true, NULL, 'survey'),
    (53, 0, 'cidr', '114.114.114.114/32', 'infrastructure', 'Public DNS resolver (114DNS)', true, NULL, 'survey'),
    (54, 0, 'cidr', '114.114.115.115/32', 'infrastructure', 'Public DNS resolver (114DNS)', true, NULL, 'survey'),
    (55, 0, 'cidr', '223.5.5.5/32', 'infrastructure', 'Public DNS resolver (AliDNS)', true, NULL, 'survey'),
    (56, 0, 'cidr', '223.6.6.6/32', 'infrastructure', 'Public DNS resolver (AliDNS)', true, NULL, 'survey'),
    (57, 0, 'cidr', '2400:3200::1/128', 'infrastructure', 'Public DNS resolver (AliDNS)', true, NULL, 'survey'),
    (58, 0, 'cidr', '2400:3200:baba::1/128', 'infrastructure', 'Public DNS resolver (AliDNS)', true, NULL, 'survey'),
    (59, 0, 'cidr', '119.29.29.29/32', 'infrastructure', 'Public DNS resolver (DNSPod)', true, NULL, 'survey'),
    (60, 0, 'cidr', '180.76.76.76/32', 'infrastructure', 'Public DNS resolver (Baidu)', true, NULL, 'survey'),
    (61, 0, 'cidr', '180.184.1.1/32', 'infrastructure', 'Public DNS resolver (Volcano Engine)', true, NULL, 'survey'),
    (62, 0, 'cidr', '180.184.2.2/32', 'infrastructure', 'Public DNS resolver (Volcano Engine)', true, NULL, 'survey'),
    (63, 0, 'domain', '*.data.microsoft.com', 'infrastructure', 'Microsoft telemetry (Windows, Office, Edge)', true, NULL, 'survey'),
    (64, 0, 'domain', '*.telemetry.microsoft.com', 'infrastructure', 'Microsoft error reporting telemetry', true, NULL, 'survey'),
    (65, 0, 'domain', '*.applicationinsights.azure.com', 'infrastructure', 'Azure Application Insights ingestion', true, NULL, 'survey'),
    (66, 0, 'domain', 'dc.services.visualstudio.com', 'infrastructure', 'Azure Application Insights ingestion (Visual Studio Code telemetry)', true, NULL, 'survey'),
    (67, 0, 'domain', '*.opinsights.azure.com', 'infrastructure', 'Azure Monitor Log Analytics ingestion', true, NULL, 'survey'),
    (68, 0, 'domain', '*.clarity.ms', 'infrastructure', 'Microsoft Clarity analytics', true, NULL, 'survey'),
    (69, 0, 'domain', 'bat.bing.com', 'infrastructure', 'Microsoft Advertising UET tracking', true, NULL, 'survey'),
    (70, 0, 'domain', 'xp.apple.com', 'infrastructure', 'Apple usage telemetry', true, NULL, 'survey'),
    (71, 0, 'domain', 'metrics.apple.com', 'infrastructure', 'Apple metrics', true, NULL, 'survey'),
    (72, 0, 'domain', 'securemetrics.apple.com', 'infrastructure', 'Apple metrics', true, NULL, 'survey'),
    (73, 0, 'domain', 'supportmetrics.apple.com', 'infrastructure', 'Apple support metrics', true, NULL, 'survey'),
    (74, 0, 'domain', 'metrics.icloud.com', 'infrastructure', 'Apple iCloud metrics', true, NULL, 'survey'),
    (75, 0, 'domain', 'metrics.mzstatic.com', 'infrastructure', 'Apple App Store metrics', true, NULL, 'survey'),
    (76, 0, 'domain', 'iadsdk.apple.com', 'infrastructure', 'Apple Search Ads attribution', true, NULL, 'survey'),
    (77, 0, 'domain', '*.google-analytics.com', 'infrastructure', 'Google Analytics collection', true, NULL, 'survey'),
    (78, 0, 'domain', '*.analytics.google.com', 'infrastructure', 'Google Analytics 4 collection', true, NULL, 'survey'),
    (79, 0, 'domain', '*.googletagmanager.com', 'infrastructure', 'Google Tag Manager', true, NULL, 'survey'),
    (80, 0, 'domain', '*.app-measurement.com', 'infrastructure', 'Firebase Analytics collection', true, NULL, 'survey'),
    (81, 0, 'domain', '*.crashlytics.com', 'infrastructure', 'Firebase Crashlytics', true, NULL, 'survey'),
    (82, 0, 'domain', '*.doubleclick.net', 'infrastructure', 'Google ads tracking (DoubleClick)', true, NULL, 'survey'),
    (83, 0, 'domain', '*.googleadservices.com', 'infrastructure', 'Google Ads conversion tracking', true, NULL, 'survey'),
    (84, 0, 'domain', '*.googlesyndication.com', 'infrastructure', 'Google AdSense tracking', true, NULL, 'survey'),
    (85, 0, 'domain', '*.telemetry.mozilla.org', 'infrastructure', 'Mozilla Firefox telemetry', true, NULL, 'survey'),
    (86, 0, 'domain', 'connect.facebook.net', 'infrastructure', 'Meta Pixel and SDK', true, NULL, 'survey'),
    (87, 0, 'domain', 'analytics.twitter.com', 'infrastructure', 'X (Twitter) analytics', true, NULL, 'survey'),
    (88, 0, 'domain', '*.ads-twitter.com', 'infrastructure', 'X (Twitter) ads tracking', true, NULL, 'survey'),
    (89, 0, 'domain', 'px.ads.linkedin.com', 'infrastructure', 'LinkedIn Insight tag', true, NULL, 'survey'),
    (90, 0, 'domain', 'snap.licdn.com', 'infrastructure', 'LinkedIn Insight tag', true, NULL, 'survey'),
    (91, 0, 'domain', 'analytics.tiktok.com', 'infrastructure', 'TikTok Pixel', true, NULL, 'survey'),
    (92, 0, 'domain', 'ct.pinterest.com', 'infrastructure', 'Pinterest conversion tracking', true, NULL, 'survey'),
    (93, 0, 'domain', 'tr.snapchat.com', 'infrastructure', 'Snap Pixel', true, NULL, 'survey'),
    (94, 0, 'domain', 'mc.yandex.ru', 'infrastructure', 'Yandex Metrica', true, NULL, 'survey'),
    (95, 0, 'domain', 'mc.yandex.com', 'infrastructure', 'Yandex Metrica', true, NULL, 'survey'),
    (96, 0, 'domain', '*.gfe.nvidia.com', 'infrastructure', 'NVIDIA GeForce Experience telemetry', true, NULL, 'survey'),
    (97, 0, 'domain', '*.cloud.unity3d.com', 'infrastructure', 'Unity analytics and performance telemetry', true, NULL, 'survey'),
    (98, 0, 'domain', 'checkpoint-api.hashicorp.com', 'infrastructure', 'HashiCorp Checkpoint telemetry', true, NULL, 'survey'),
    (99, 0, 'domain', 'telemetry.nextjs.org', 'infrastructure', 'Next.js telemetry', true, NULL, 'survey'),
    (100, 0, 'domain', '*.vercel-insights.com', 'infrastructure', 'Vercel Web Analytics', true, NULL, 'survey'),
    (101, 0, 'domain', '*.omtrdc.net', 'infrastructure', 'Adobe Analytics collection', true, NULL, 'survey'),
    (102, 0, 'domain', '*.2o7.net', 'infrastructure', 'Adobe Analytics collection (legacy)', true, NULL, 'survey'),
    (103, 0, 'domain', '*.demdex.net', 'infrastructure', 'Adobe Audience Manager', true, NULL, 'survey'),
    (104, 0, 'domain', '*.adobedc.net', 'infrastructure', 'Adobe Experience Platform Edge', true, NULL, 'survey'),
    (105, 0, 'domain', '*.everesttech.net', 'infrastructure', 'Adobe Advertising tracking', true, NULL, 'survey'),
    (106, 0, 'domain', '*.segment.io', 'infrastructure', 'Segment collection API', true, NULL, 'survey'),
    (107, 0, 'domain', 'cdn.segment.com', 'infrastructure', 'Segment SDK', true, NULL, 'survey'),
    (108, 0, 'domain', '*.mixpanel.com', 'infrastructure', 'Mixpanel collection', true, NULL, 'survey'),
    (109, 0, 'domain', '*.amplitude.com', 'infrastructure', 'Amplitude collection', true, NULL, 'survey'),
    (110, 0, 'domain', '*.heapanalytics.com', 'infrastructure', 'Heap analytics', true, NULL, 'survey'),
    (111, 0, 'domain', '*.hotjar.com', 'infrastructure', 'Hotjar analytics', true, NULL, 'survey'),
    (112, 0, 'domain', '*.hotjar.io', 'infrastructure', 'Hotjar analytics', true, NULL, 'survey'),
    (113, 0, 'domain', '*.fullstory.com', 'infrastructure', 'FullStory session capture', true, NULL, 'survey'),
    (114, 0, 'domain', '*.i.posthog.com', 'infrastructure', 'PostHog Cloud collection', true, NULL, 'survey'),
    (115, 0, 'domain', '*.pendo.io', 'infrastructure', 'Pendo analytics', true, NULL, 'survey'),
    (116, 0, 'domain', '*.optimizely.com', 'infrastructure', 'Optimizely experiment tracking', true, NULL, 'survey'),
    (117, 0, 'domain', '*.quantserve.com', 'infrastructure', 'Quantcast measurement', true, NULL, 'survey'),
    (118, 0, 'domain', '*.scorecardresearch.com', 'infrastructure', 'Comscore measurement', true, NULL, 'survey'),
    (119, 0, 'domain', '*.chartbeat.com', 'infrastructure', 'Chartbeat analytics', true, NULL, 'survey'),
    (120, 0, 'domain', '*.chartbeat.net', 'infrastructure', 'Chartbeat analytics', true, NULL, 'survey'),
    (121, 0, 'domain', '*.datadoghq.com', 'infrastructure', 'Datadog intake', true, NULL, 'survey'),
    (122, 0, 'domain', '*.datadoghq.eu', 'infrastructure', 'Datadog intake (EU)', true, NULL, 'survey'),
    (123, 0, 'domain', '*.ddog-gov.com', 'infrastructure', 'Datadog intake (US government)', true, NULL, 'survey'),
    (124, 0, 'domain', '*.browser-intake-datadoghq.com', 'infrastructure', 'Datadog browser intake', true, NULL, 'survey'),
    (125, 0, 'domain', '*.browser-intake-datadoghq.eu', 'infrastructure', 'Datadog browser intake (EU)', true, NULL, 'survey'),
    (126, 0, 'domain', '*.nr-data.net', 'infrastructure', 'New Relic data collection', true, NULL, 'survey'),
    (127, 0, 'domain', '*.newrelic.com', 'infrastructure', 'New Relic collection and agents', true, NULL, 'survey'),
    (128, 0, 'domain', '*.ingest.sentry.io', 'infrastructure', 'Sentry ingestion', true, NULL, 'survey'),
    (129, 0, 'domain', '*.ingest.us.sentry.io', 'infrastructure', 'Sentry ingestion (US)', true, NULL, 'survey'),
    (130, 0, 'domain', '*.ingest.de.sentry.io', 'infrastructure', 'Sentry ingestion (EU)', true, NULL, 'survey'),
    (131, 0, 'domain', '*.bugsnag.com', 'infrastructure', 'Bugsnag error reporting', true, NULL, 'survey'),
    (132, 0, 'domain', 'api.rollbar.com', 'infrastructure', 'Rollbar error reporting', true, NULL, 'survey'),
    (133, 0, 'domain', '*.raygun.io', 'infrastructure', 'Raygun error reporting', true, NULL, 'survey'),
    (134, 0, 'domain', 'api.honeycomb.io', 'infrastructure', 'Honeycomb ingestion', true, NULL, 'survey'),
    (135, 0, 'domain', 'api.eu1.honeycomb.io', 'infrastructure', 'Honeycomb ingestion (EU)', true, NULL, 'survey'),
    (136, 0, 'domain', '*.live.dynatrace.com', 'infrastructure', 'Dynatrace SaaS ingestion', true, NULL, 'survey'),
    (137, 0, 'domain', '*.saas.appdynamics.com', 'infrastructure', 'AppDynamics SaaS controller', true, NULL, 'survey'),
    (138, 0, 'domain', '*.eum-appdynamics.com', 'infrastructure', 'AppDynamics end-user monitoring', true, NULL, 'survey'),
    (139, 0, 'domain', '*.signalfx.com', 'infrastructure', 'Splunk Observability ingestion', true, NULL, 'survey'),
    (140, 0, 'domain', '*.sumologic.com', 'infrastructure', 'Sumo Logic collection', true, NULL, 'survey'),
    (141, 0, 'domain', '*.logrocket.io', 'infrastructure', 'LogRocket session capture', true, NULL, 'survey'),
    (142, 0, 'domain', '*.lr-ingest.io', 'infrastructure', 'LogRocket ingestion', true, NULL, 'survey'),
    (143, 0, 'domain', '*.lr-ingest.com', 'infrastructure', 'LogRocket ingestion', true, NULL, 'survey'),
    (144, 0, 'domain', '*.loggly.com', 'infrastructure', 'Loggly log collection', true, NULL, 'survey'),
    (145, 0, 'domain', '*.papertrailapp.com', 'infrastructure', 'Papertrail log collection', true, NULL, 'survey'),
    (146, 0, 'domain', '*.logz.io', 'infrastructure', 'Logz.io log collection', true, NULL, 'survey'),
    (147, 0, 'domain', '*.instana.io', 'infrastructure', 'IBM Instana ingestion', true, NULL, 'survey'),
    (148, 0, 'domain', '*.lightstep.com', 'infrastructure', 'ServiceNow Cloud Observability (Lightstep) ingestion', true, NULL, 'survey'),
    (149, 0, 'domain', '*.appsflyer.com', 'infrastructure', 'AppsFlyer attribution', true, NULL, 'survey'),
    (150, 0, 'domain', '*.appsflyersdk.com', 'infrastructure', 'AppsFlyer attribution SDK', true, NULL, 'survey'),
    (151, 0, 'domain', '*.adjust.com', 'infrastructure', 'Adjust attribution', true, NULL, 'survey'),
    (152, 0, 'domain', '*.branch.io', 'infrastructure', 'Branch attribution', true, NULL, 'survey'),
    (153, 0, 'domain', '*.kochava.com', 'infrastructure', 'Kochava attribution', true, NULL, 'survey'),
    (154, 0, 'domain', '*.singular.net', 'infrastructure', 'Singular attribution', true, NULL, 'survey'),
    (155, 0, 'domain', '*.braze.com', 'infrastructure', 'Braze SDK collection', true, NULL, 'survey'),
    (156, 0, 'domain', 'hm.baidu.com', 'infrastructure', 'Baidu Tongji analytics', true, NULL, 'survey'),
    (157, 0, 'domain', 'hmcdn.baidu.com', 'infrastructure', 'Baidu Tongji analytics', true, NULL, 'survey'),
    (158, 0, 'domain', 'hmma.baidu.com', 'infrastructure', 'Baidu Mobile Tongji SDK', true, NULL, 'survey'),
    (159, 0, 'domain', 'mtj.baidu.com', 'infrastructure', 'Baidu Mobile Tongji', true, NULL, 'survey'),
    (160, 0, 'domain', '*.cnzz.com', 'infrastructure', 'Umeng+ (CNZZ) web analytics', true, NULL, 'survey'),
    (161, 0, 'domain', '*.umeng.com', 'infrastructure', 'Umeng+ SDK analytics', true, NULL, 'survey'),
    (162, 0, 'domain', '*.umengcloud.com', 'infrastructure', 'Umeng+ SDK analytics', true, NULL, 'survey'),
    (163, 0, 'domain', '*.mmstat.com', 'infrastructure', 'Alibaba tracking log collection', true, NULL, 'survey'),
    (164, 0, 'domain', '*.beacon.qq.com', 'infrastructure', 'Tencent Beacon telemetry', true, NULL, 'survey'),
    (165, 0, 'domain', 'pingma.qq.com', 'infrastructure', 'Tencent Mobile Analytics (MTA)', true, NULL, 'survey'),
    (166, 0, 'domain', 'pingjs.qq.com', 'infrastructure', 'Tencent Mobile Analytics (MTA) web SDK', true, NULL, 'survey'),
    (167, 0, 'domain', 'tajs.qq.com', 'infrastructure', 'Tencent Analytics', true, NULL, 'survey'),
    (168, 0, 'domain', '*.bugly.qq.com', 'infrastructure', 'Tencent Bugly crash reporting', true, NULL, 'survey'),
    (169, 0, 'domain', 'aegis.qq.com', 'infrastructure', 'Tencent Cloud RUM (Aegis)', true, NULL, 'survey'),
    (170, 0, 'domain', '*.rumt-zh.com', 'infrastructure', 'Tencent Cloud RUM reporting', true, NULL, 'survey'),
    (171, 0, 'domain', '*.rumt-sg.com', 'infrastructure', 'Tencent Cloud RUM reporting (international)', true, NULL, 'survey'),
    (172, 0, 'domain', 'log.snssdk.com', 'infrastructure', 'ByteDance AppLog collection', true, NULL, 'survey'),
    (173, 0, 'domain', 'mon.snssdk.com', 'infrastructure', 'ByteDance monitoring collection', true, NULL, 'survey'),
    (174, 0, 'domain', '*.ctobsnssdk.com', 'infrastructure', 'Volcano Engine DataFinder collection', true, NULL, 'survey'),
    (175, 0, 'domain', '*.tobsnssdk.com', 'infrastructure', 'Volcano Engine DataFinder collection (international)', true, NULL, 'survey'),
    (176, 0, 'domain', '*.data.hicloud.com', 'infrastructure', 'Huawei HiAnalytics collection', true, NULL, 'survey'),
    (177, 0, 'domain', '*.dt.hicloud.com', 'infrastructure', 'Huawei HiAnalytics collection', true, NULL, 'survey'),
    (178, 0, 'domain', '*.dt.dbankcloud.cn', 'infrastructure', 'Huawei HiAnalytics collection', true, NULL, 'survey'),
    (179, 0, 'domain', '*.mistat.xiaomi.com', 'infrastructure', 'Xiaomi analytics (MiStat)', true, NULL, 'survey'),
    (180, 0, 'domain', 'tracking.miui.com', 'infrastructure', 'Xiaomi MIUI tracking', true, NULL, 'survey'),
    (181, 0, 'domain', '*.growingio.com', 'infrastructure', 'GrowingIO collection', true, NULL, 'survey'),
    (182, 0, 'domain', '*.sensorsdata.cn', 'infrastructure', 'Sensors Data SaaS collection', true, NULL, 'survey'),
    (183, 0, 'domain', '*.talkingdata.com', 'infrastructure', 'TalkingData collection', true, NULL, 'survey'),
    (184, 0, 'domain', '*.talkingdata.net', 'infrastructure', 'TalkingData collection', true, NULL, 'survey'),
    (185, 0, 'domain', '*.zhugeio.com', 'infrastructure', 'Zhuge analytics', true, NULL, 'survey'),
    (186, 0, 'domain', '*.tingyun.com', 'infrastructure', 'Tingyun APM', true, NULL, 'survey'),
    (187, 0, 'domain', '*.oneapm.com', 'infrastructure', 'OneAPM', true, NULL, 'survey'),
    (188, 0, 'domain', '*.bonree.com', 'infrastructure', 'Bonree APM', true, NULL, 'survey'),
    (189, 0, 'domain', '*.51.la', 'infrastructure', '51.LA analytics', true, NULL, 'survey'),
    (190, 0, 'domain', '*.fengkongcloud.com', 'infrastructure', 'Shumei device fingerprint collection', true, NULL, 'survey'),
    (191, 0, 'domain', '*.ufileos.com', 'infrastructure', 'UCloud object storage (UFile)', true, NULL, 'survey'),
    (192, 0, 'domain', '*.qiniucs.com', 'infrastructure', 'Qiniu Kodo object storage', true, NULL, 'survey'),
    (193, 0, 'domain', '*.qiniup.com', 'infrastructure', 'Qiniu upload endpoints', true, NULL, 'survey'),
    (194, 0, 'domain', '*.jdcloud-oss.com', 'infrastructure', 'JD Cloud object storage', true, NULL, 'survey'),
    (195, 0, 'domain', '*.jdcloud-api.com', 'infrastructure', 'JD Cloud API endpoints', true, NULL, 'survey'),
    (196, 0, 'domain', '*.ctyunapi.cn', 'infrastructure', 'China Telecom Cloud (CTyun) service endpoints', true, NULL, 'survey'),
    (197, 0, 'domain', '*.cmecloud.cn', 'infrastructure', 'China Mobile Cloud service endpoints', true, NULL, 'survey'),
    (198, 0, 'domain', '*.r2.cloudflarestorage.com', 'infrastructure', 'Cloudflare R2 object storage', true, NULL, 'survey'),
    (199, 0, 'domain', '*.backblazeb2.com', 'infrastructure', 'Backblaze B2 object storage', true, NULL, 'survey'),
    (200, 0, 'domain', '*.wasabisys.com', 'infrastructure', 'Wasabi object storage', true, NULL, 'survey'),
    (201, 0, 'domain', '*.linodeobjects.com', 'infrastructure', 'Akamai Linode object storage', true, NULL, 'survey'),
    (202, 0, 'domain', '*.vultrobjects.com', 'infrastructure', 'Vultr object storage', true, NULL, 'survey'),
    (203, 0, 'domain', '*.your-objectstorage.com', 'infrastructure', 'Hetzner object storage', true, NULL, 'survey'),
    (204, 0, 'domain', '*.cloud-object-storage.appdomain.cloud', 'infrastructure', 'IBM Cloud Object Storage', true, NULL, 'survey'),
    (205, 0, 'domain', '*.kunlunca.com', 'infrastructure', 'Alibaba Cloud CDN edge', true, NULL, 'survey'),
    (206, 0, 'domain', '*.kunlunsl.com', 'infrastructure', 'Alibaba Cloud CDN edge', true, NULL, 'survey'),
    (207, 0, 'domain', '*.alikunlun.com', 'infrastructure', 'Alibaba Cloud CDN edge', true, NULL, 'survey'),
    (208, 0, 'domain', '*.cdngslb.com', 'infrastructure', 'Alibaba Cloud CDN edge', true, NULL, 'survey'),
    (209, 0, 'domain', '*.cdntip.com', 'infrastructure', 'Tencent Cloud CDN edge', true, NULL, 'survey'),
    (210, 0, 'domain', '*.dsa.dnsv1.com', 'infrastructure', 'Tencent Cloud ECDN edge', true, NULL, 'survey'),
    (211, 0, 'domain', '*.bdydns.com', 'infrastructure', 'Baidu AI Cloud CDN edge', true, NULL, 'survey'),
    (212, 0, 'domain', '*.cdnhwc1.com', 'infrastructure', 'Huawei Cloud CDN edge', true, NULL, 'survey'),
    (213, 0, 'domain', '*.lxdns.com', 'infrastructure', 'Wangsu CDN edge', true, NULL, 'survey'),
    (214, 0, 'domain', '*.ccgslb.com', 'infrastructure', 'ChinaCache CDN edge', true, NULL, 'survey'),
    (215, 0, 'domain', '*.qiniudns.com', 'infrastructure', 'Qiniu CDN edge', true, NULL, 'survey'),
    (216, 0, 'domain', '*.ksyuncdn.com', 'infrastructure', 'Kingsoft Cloud CDN edge', true, NULL, 'survey'),
    (217, 0, 'domain', '*.b-cdn.net', 'infrastructure', 'Bunny CDN edge', true, NULL, 'survey'),
    (218, 0, 'domain', '*.kxcdn.com', 'infrastructure', 'KeyCDN edge', true, NULL, 'survey'),
    (219, 0, 'domain', '*.stackpathdns.com', 'infrastructure', 'StackPath CDN edge', true, NULL, 'survey'),
    (220, 0, 'domain', '*.llnwd.net', 'infrastructure', 'Edgio (Limelight) CDN edge', true, NULL, 'survey'),
    (221, 0, 'domain', '*.incapdns.net', 'infrastructure', 'Imperva CDN edge', true, NULL, 'survey'),
    (222, 0, 'domain', '*.cdn77.org', 'infrastructure', 'CDN77 edge', true, NULL, 'survey'),
    (223, 0, 'domain', '*.gcdn.co', 'infrastructure', 'Gcore CDN edge', true, NULL, 'survey'),
    (224, 0, 'domain', '*.gstatic.com', 'infrastructure', 'Google static content', true, NULL, 'survey'),
    (225, 0, 'domain', '*.jsdelivr.net', 'infrastructure', 'jsDelivr public CDN', true, NULL, 'survey'),
    (226, 0, 'domain', 'unpkg.com', 'infrastructure', 'unpkg public CDN', true, NULL, 'survey'),
    (227, 0, 'domain', 'cdnjs.cloudflare.com', 'infrastructure', 'cdnjs public CDN', true, NULL, 'survey'),
    (228, 0, 'domain', '*.bootcdn.net', 'infrastructure', 'BootCDN public CDN', true, NULL, 'survey'),
    (229, 0, 'domain', '*.staticfile.org', 'infrastructure', 'Staticfile public CDN', true, NULL, 'survey'),
    (230, 0, 'cidr', '149.112.112.112/32', 'infrastructure', 'Public DNS resolver (Quad9)', true, NULL, 'survey'),
    (231, 0, 'cidr', '2620:fe::fe/128', 'infrastructure', 'Public DNS resolver (Quad9)', true, NULL, 'survey'),
    (232, 0, 'cidr', '2620:fe::9/128', 'infrastructure', 'Public DNS resolver (Quad9)', true, NULL, 'survey'),
    (233, 0, 'cidr', '2620:119:35::35/128', 'infrastructure', 'Public DNS resolver (OpenDNS)', true, NULL, 'survey'),
    (234, 0, 'cidr', '2620:119:53::53/128', 'infrastructure', 'Public DNS resolver (OpenDNS)', true, NULL, 'survey'),
    (235, 0, 'cidr', '1.1.1.2/32', 'infrastructure', 'Public DNS resolver (Cloudflare for Families)', true, NULL, 'survey'),
    (236, 0, 'cidr', '1.0.0.2/32', 'infrastructure', 'Public DNS resolver (Cloudflare for Families)', true, NULL, 'survey'),
    (237, 0, 'cidr', '1.1.1.3/32', 'infrastructure', 'Public DNS resolver (Cloudflare for Families)', true, NULL, 'survey'),
    (238, 0, 'cidr', '1.0.0.3/32', 'infrastructure', 'Public DNS resolver (Cloudflare for Families)', true, NULL, 'survey'),
    (239, 0, 'cidr', '94.140.14.14/32', 'infrastructure', 'Public DNS resolver (AdGuard)', true, NULL, 'survey'),
    (240, 0, 'cidr', '94.140.15.15/32', 'infrastructure', 'Public DNS resolver (AdGuard)', true, NULL, 'survey'),
    (241, 0, 'cidr', '77.88.8.8/32', 'infrastructure', 'Public DNS resolver (Yandex)', true, NULL, 'survey'),
    (242, 0, 'cidr', '77.88.8.1/32', 'infrastructure', 'Public DNS resolver (Yandex)', true, NULL, 'survey'),
    (243, 0, 'cidr', '8.26.56.26/32', 'infrastructure', 'Public DNS resolver (Comodo)', true, NULL, 'survey'),
    (244, 0, 'cidr', '8.20.247.20/32', 'infrastructure', 'Public DNS resolver (Comodo)', true, NULL, 'survey'),
    (245, 0, 'cidr', '185.222.222.222/32', 'infrastructure', 'Public DNS resolver (DNS.SB)', true, NULL, 'survey'),
    (246, 0, 'cidr', '45.11.45.11/32', 'infrastructure', 'Public DNS resolver (DNS.SB)', true, NULL, 'survey'),
    (247, 0, 'cidr', '1.2.4.8/32', 'infrastructure', 'Public DNS resolver (CNNIC SDNS)', true, NULL, 'survey'),
    (248, 0, 'cidr', '210.2.4.8/32', 'infrastructure', 'Public DNS resolver (CNNIC SDNS)', true, NULL, 'survey'),
    (249, 0, 'cidr', '119.28.28.28/32', 'infrastructure', 'Public DNS resolver (DNSPod)', true, NULL, 'survey'),
    (250, 0, 'cidr', '2402:4e00::/128', 'infrastructure', 'Public DNS resolver (DNSPod)', true, NULL, 'survey'),
    (251, 0, 'cidr', '2400:da00::6666/128', 'infrastructure', 'Public DNS resolver (Baidu)', true, NULL, 'survey'),
    (252, 0, 'cidr', '101.226.4.6/32', 'infrastructure', 'Public DNS resolver (360)', true, NULL, 'survey'),
    (253, 0, 'cidr', '218.30.118.6/32', 'infrastructure', 'Public DNS resolver (360)', true, NULL, 'survey');

INSERT INTO fingerprints (id, key, name, category, rule_dsl, description, enabled, status, remark) OVERRIDING SYSTEM VALUE VALUES
    (1, 'nginx', 'Nginx', 'server', 'http.header="nginx" || service.banner="nginx"', 'Nginx 高性能 Web 服务器与反向代理', true, 'active', ''),
    (2, 'apache-http-server', 'Apache HTTP Server', 'server', 'http.header="apache" || service.banner="apache"', 'Apache 开源 HTTP 服务器', true, 'active', ''),
    (3, 'microsoft-iis', 'Microsoft IIS', 'server', 'http.header="microsoft-iis" || service.banner="microsoft-iis"', '微软 Internet Information Services', true, 'active', ''),
    (4, 'openresty', 'OpenResty', 'server', 'http.header="openresty" || service.banner="openresty"', '基于 Nginx 与 Lua 的 Web 平台', true, 'active', ''),
    (5, 'caddy', 'Caddy', 'server', 'http.header="caddy"', 'Caddy 自动 HTTPS Web 服务器', true, 'active', ''),
    (6, 'litespeed', 'LiteSpeed', 'server', 'http.header="litespeed"', 'LiteSpeed 高并发 Web 服务器', true, 'active', ''),
    (7, 'spring-boot', 'Spring Boot', 'framework', 'http.header="X-Application-Context" || http.body.content="Whitelabel Error Page"', 'Spring Boot 企业级微服务框架', true, 'active', ''),
    (8, 'thinkphp', 'ThinkPHP', 'framework', 'http.header="ThinkPHP" || http.body.content="十年磨一剑" || http.body.content="class=\"think-php\""', 'ThinkPHP 主流 PHP 开发框架', true, 'active', ''),
    (9, 'laravel', 'Laravel', 'framework', 'http.header="laravel_session" || (http.header="X-Powered-By" && http.body.content="laravel")', 'Laravel PHP Web 开发框架', true, 'active', ''),
    (10, 'django', 'Django', 'framework', 'http.header="csrftoken" || http.body.content="The install worked successfully! Congratulations"', 'Django Python Web 框架', true, 'active', ''),
    (11, 'flask', 'Flask', 'framework', 'http.header="Werkzeug" || (http.header="Python" && http.body.content="Flask")', 'Flask Python 微型 Web 框架', true, 'active', ''),
    (12, 'express', 'Express', 'framework', 'http.header="X-Powered-By: Express"', 'Node.js Express Web 框架', true, 'active', ''),
    (13, 'asp-net', 'ASP.NET', 'framework', 'http.header="X-AspNet-Version" || http.header="X-Powered-By: ASP.NET"', '微软 ASP.NET 应用程序框架', true, 'active', ''),
    (14, 'ruoyi', 'RuoYi', 'framework', 'http.body.title="若依" || http.body.content="ruoyi" || http.body.content="ry-ui.js"', '若依快速开发框架', true, 'active', ''),
    (15, 'apache-tomcat', 'Apache Tomcat', 'middleware', 'http.body.title="Apache Tomcat" || http.body.content="Apache Tomcat" || http.header="Apache-Coyote"', 'Tomcat 开源 Servlet 容器与应用服务器', true, 'active', ''),
    (16, 'weblogic', 'WebLogic', 'middleware', 'http.body.content="Hypertext Transfer Protocol" || http.body.title="Error 404--Not Found" || http.body.content="Welcome to Weblogic Server"', 'Oracle WebLogic 企业级中间件', true, 'active', ''),
    (17, 'jboss', 'JBoss', 'middleware', 'http.body.title="JBoss Management" || http.body.content="jboss.css" || http.header="JBoss"', 'RedHat JBoss / WildFly 应用服务器', true, 'active', ''),
    (18, 'apache-shiro', 'Apache Shiro', 'middleware', 'http.header="rememberMe=deleteMe"', 'Apache Shiro 身份认证与访问控制框架', true, 'active', ''),
    (19, 'fastjson', 'Fastjson', 'middleware', 'http.body.content="fastjson"', 'Alibaba Fastjson Java 序列化库', true, 'active', ''),
    (20, 'apache-solr', 'Apache Solr', 'middleware', 'http.body.title="Solr Admin" || http.body.content="solr-core"', 'Apache Solr 分布式搜索平台', true, 'active', ''),
    (21, 'rabbitmq', 'RabbitMQ', 'middleware', 'http.body.title="RabbitMQ Management" || host.tcp_port=15672', 'RabbitMQ AMQP 消息队列管控台', true, 'active', ''),
    (22, 'redis', 'Redis', 'database', 'host.tcp_port=6379 && service.banner="redis_version"', 'Redis 内存键值存储数据库', true, 'active', ''),
    (23, 'mysql', 'MySQL', 'database', 'host.tcp_port=3306 && service.banner="mysql_native_password"', 'MySQL 关系型数据库', true, 'active', ''),
    (24, 'postgresql', 'PostgreSQL', 'database', 'host.tcp_port=5432 && service.banner="PostgreSQL"', 'PostgreSQL 对象关系型数据库', true, 'active', ''),
    (25, 'mongodb', 'MongoDB', 'database', 'host.tcp_port=27017 || service.banner="MongoDB"', 'MongoDB 文档型 NoSQL 数据库', true, 'active', ''),
    (26, 'elasticsearch', 'Elasticsearch', 'database', 'http.body.content="You Know, for Search" || (http.body.content="cluster_name" && http.body.content="lucene_version")', 'Elasticsearch 分布式搜索引擎', true, 'active', ''),
    (27, 'memcached', 'Memcached', 'database', 'host.tcp_port=11211 && service.banner="STAT"', 'Memcached 分布式内存缓存', true, 'active', ''),
    (28, 'wordpress', 'WordPress', 'cms', 'http.body.content="wp-content" || http.body.content="wp-includes" || http.header="X-Pingback"', 'WordPress 开源内容管理系统', true, 'active', ''),
    (29, 'drupal', 'Drupal', 'cms', 'http.header="X-Drupal-Cache" || http.header="X-Generator: Drupal" || http.body.content="Drupal"', 'Drupal 开源 CMS 平台', true, 'active', ''),
    (30, 'discuz', 'Discuz!', 'cms', 'http.body.content="Discuz!" || http.body.content="comsenz"', 'Discuz! 社区论坛建站系统', true, 'active', ''),
    (31, 'kubernetes', 'Kubernetes', 'service', 'host.tcp_port=10250 || http.body.title="Kubernetes Dashboard"', 'Kubernetes 容器编排系统集群端点', true, 'active', ''),
    (32, 'docker-registry', 'Docker Registry', 'service', 'http.header="Docker-Distribution-Api-Version" || host.tcp_port=5000', 'Docker 私有镜像仓库服务', true, 'active', ''),
    (33, 'jenkins', 'Jenkins', 'service', 'http.header="X-Jenkins" || http.body.content="Jenkins-Crumb" || http.body.title="Dashboard [Jenkins]"', 'Jenkins CI/CD 持续集成调度服务', true, 'active', ''),
    (34, 'gitlab', 'GitLab', 'service', 'http.body.title="GitLab" || http.body.content="assets/gitlab"', 'GitLab 代码托管与 DevOps 平台', true, 'active', ''),
    (35, 'grafana', 'Grafana', 'service', 'http.body.title="Grafana" || http.body.content="grafana-app"', 'Grafana 可视化监控与分析套件', true, 'active', ''),
    (36, 'prometheus', 'Prometheus', 'service', 'http.body.title="Prometheus Time Series Collection" || http.body.content="Prometheus"', 'Prometheus 云原生监控与时序数据库', true, 'active', ''),
    (37, 'sonarqube', 'SonarQube', 'service', 'http.body.title="SonarQube" || http.body.content="sonarqube"', 'SonarQube 静态代码质量扫描平台', true, 'active', ''),
    (38, 'harbor', 'Harbor', 'service', 'http.body.title="Harbor" || http.body.content="harbor-portal"', 'Harbor 企业级容器镜像仓库', true, 'active', ''),
    (39, 'phpmyadmin', 'phpMyAdmin', 'service', 'http.body.title="phpMyAdmin" || (http.body.content="pma_username" && http.header="phpMyAdmin")', 'phpMyAdmin Web 端 MySQL 管理工具', true, 'active', ''),
    (40, 'swagger-ui', 'Swagger UI', 'service', 'http.body.title="Swagger UI" || http.body.content="swagger-ui"', 'Swagger / OpenAPI 交互式接口文档', true, 'active', ''),
    (41, 'openssh', 'OpenSSH', 'service', 'service.banner="OpenSSH"', 'OpenSSH 安全远程管理服务', true, 'active', '');

INSERT INTO networks (id, key, kind, name, organization_id, owner_host_id, cidr, remark) OVERRIDING SYSTEM VALUE VALUES
    (1, 'public', 'public', 'Public', NULL, NULL, '', '');

INSERT INTO probe_rules (id, key, name, kind, category, pattern, spec, description, enabled, status, remark) OVERRIDING SYSTEM VALUE VALUES
    (1, 'harvest-dotenv', 'Dotenv Files', 'file_harvest', 'config', '(^|/)\.env(\.[A-Za-z0-9_.-]+)?$', '{"max_bytes": 262144}', '应用目录与锚点目录下的 .env 及多环境变体配置文件', true, 'active', ''),
    (2, 'harvest-app-config', 'App Config Files', 'file_harvest', 'config', '(^|/)(config|application|bootstrap|database|redis|settings|conf|secrets|credentials)(-[A-Za-z0-9_]+)?\.(ya?ml|json|ini|cnf|conf|toml|properties)$', '{"max_bytes": 262144}', 'Spring, Go, Python, Node 与 PHP 常见业务数据库及云配置文件', true, 'active', ''),
    (3, 'harvest-compose', 'Compose Manifests', 'file_harvest', 'config', '(^|/)(docker-)?compose(\.[A-Za-z0-9_.-]+)?\.ya?ml$', '{"max_bytes": 262144}', 'Docker Compose 编排环境变量与服务拓扑文件', true, 'active', ''),
    (4, 'harvest-home-creds', 'Home CLI Credentials', 'file_harvest', 'cloud', '(^|/)(\.aws/credentials|\.aliyun/config\.json|\.tccli/[A-Za-z0-9_.-]+\.credential|\.kube/config|\.docker/config\.json|\.git-credentials|\.my\.cnf|\.pgpass|\.ssh/id_(rsa|ed25519|ecdsa))$', '{"max_bytes": 262144}', '家目录下的云 CLI, Kubeconfig, 数据库免密与 SSH 私钥文件', true, 'active', ''),
    (16, 'db-identity-tables', 'Identity & Auth Tables', 'db_table', 'identity', '(?i)(^|_)(users?|accounts?|admins?|members?|staff|employees?|roles?|oauth|tokens?|sessions?|sso|ldap)(_|$)', '{"likes": ["%user%", "%account%", "%admin%", "%member%", "%staff%", "%token%", "%oauth%", "%session%"]}', '用户, 管理员, 员工与认证令牌相关数据表', true, 'active', ''),
    (17, 'db-secret-tables', 'Credential & Config Tables', 'db_table', 'credential', '(?i)(^|_)(secrets?|credentials?|api_keys?|access_keys?|keys?|configs?|settings?|sys_config)(_|$)', '{"likes": ["%secret%", "%credential%", "%api_key%", "%access_key%", "%config%", "%setting%"]}', '密钥, 凭据与系统配置表', true, 'active', ''),
    (18, 'db-pii-finance-tables', 'PII & Financial Tables', 'db_table', 'finance', '(?i)(^|_)(customers?|kyc|id_cards?|passports?|phones?|mobiles?|orders?|payments?|wallets?|invoices?|billings?|salaries?)(_|$)', '{"likes": ["%customer%", "%kyc%", "%id_card%", "%phone%", "%mobile%", "%order%", "%payment%", "%wallet%", "%invoice%", "%salary%"]}', '客户实名身份, 手机号与订单支付相关数据表', true, 'active', ''),
    (21, 'host-nginx-vhost', 'Nginx Server & Upstream', 'host_config', 'proxy', '(?:\bserver_name\s+(?P<domains>[^;#{}]+);|\bproxy_pass\s+https?://(?P<upstream>[^;/\s{}]+))', '{}', 'Nginx 虚拟主机域名与反向代理上游提取', true, 'active', ''),
    (22, 'host-etc-hosts', 'Static Hosts Mapping', 'host_config', 'proxy', '(?m)^\s*(?P<ip>(?:[0-9]{1,3}\.){3}[0-9]{1,3})\s+(?P<domains>[^#\r\n]+)', '{}', '/etc/hosts 静态解析映射提取', true, 'active', ''),
    (19, 'bucket-sensitive-archive', 'Database Dump & Archive', 'bucket_object', 'database', '(?i)\.(sql|sql\.gz|dump|bak|tar\.gz|tgz|zip|7z|rar|mdb|sqlite3?)$', '{}', '存储桶内的数据库备份与打包归档文件', true, 'active', ''),
    (20, 'bucket-secret-config', 'Exposed Env & Key Objects', 'bucket_object', 'credential', '(?i)(^|/)(\.env(\.[A-Za-z0-9_.-]+)?|id_rsa|id_ed25519|kubeconfig|credentials\.json|terraform\.tfstate|\.git/config|config\.(ya?ml|json))$', '{}', '存储桶内暴露的 .env, 私钥, Kubeconfig 与 Terraform 状态文件', true, 'active', ''),
    (5, 'secret-aws-ak', 'AWS Access Key Pair', 'file_secret', 'cloud', '\b(?P<username>(?:AKIA|ASIA)[0-9A-Z]{16})\b', '{"pass_keys": ["aws_secret_access_key", "secret_access_key"], "user_keys": ["aws_access_key_id", "access_key_id"], "extra_keys": {"region": ["aws_default_region", "aws_region"], "session_token": ["aws_session_token"]}, "resource_kind": "aws"}', 'AWS AK/SK 结构化键组与 AKIA/ASIA 前缀识别', true, 'active', ''),
    (8, 'secret-s3-compat', 'S3 Object Storage Key', 'file_secret', 'storage', '', '{"addr_keys": ["s3_endpoint", "minio_endpoint", "oss_endpoint", "r2_endpoint"], "pass_keys": ["s3_secret_key", "minio_root_password", "minio_secret_key"], "user_keys": ["s3_access_key", "minio_root_user", "minio_access_key"], "extra_keys": {"bucket": ["s3_bucket", "minio_bucket"], "region": ["s3_region"]}, "resource_kind": "s3"}', 'S3 兼容存储 (MinIO / R2 / 私有对象存储) 端点与密钥组', true, 'active', ''),
    (9, 'secret-mysql', 'MySQL Connection', 'file_secret', 'database', '\bmysql://(?P<username>[^:@/\s]+):(?P<password>[^\s/]+)@(?P<address>[A-Za-z0-9._:\[\]-]+)(?:/(?P<database>[^?#\s]+))?', '{"host_keys": ["mysql_host", "db_host"], "pass_keys": ["mysql_password", "mysql_pass", "mysql_pwd", "db_password", "db_pass"], "port_keys": ["mysql_port", "db_port"], "user_keys": ["mysql_user", "mysql_username", "db_user", "db_username"], "extra_keys": {"database": ["mysql_database", "mysql_db", "db_name", "db_database"]}, "default_port": 3306, "resource_kind": "mysql"}', 'MySQL 连接串与环境变量键组', true, 'active', ''),
    (10, 'secret-postgresql', 'PostgreSQL Connection', 'file_secret', 'database', '\bpostgres(?:ql)?://(?P<username>[^:@/\s]+):(?P<password>[^\s/]+)@(?P<address>[A-Za-z0-9._:\[\]-]+)(?:/(?P<database>[^?#\s]+))?', '{"host_keys": ["postgres_host", "pg_host", "pghost"], "pass_keys": ["postgres_password", "pg_password", "pgpassword"], "port_keys": ["postgres_port", "pg_port", "pgport"], "user_keys": ["postgres_user", "pg_user", "pguser"], "extra_keys": {"sslmode": ["pgsslmode", "postgres_sslmode"], "database": ["postgres_db", "pg_database", "pgdatabase"]}, "default_port": 5432, "resource_kind": "postgresql"}', 'PostgreSQL 连接串与环境变量键组', true, 'active', ''),
    (11, 'secret-redis', 'Redis Connection', 'file_secret', 'database', '\brediss?://(?:(?P<username>[^:@/\s]*):)?(?P<password>[^\s/]+)@(?P<address>[A-Za-z0-9._:\[\]-]+)(?:/(?P<db>[0-9]+))?', '{"host_keys": ["redis_host"], "pass_keys": ["redis_password", "redis_pass", "redis_auth"], "port_keys": ["redis_port"], "user_keys": ["redis_user", "redis_username"], "extra_keys": {"db": ["redis_db"]}, "default_port": 6379, "resource_kind": "redis"}', 'Redis URI 与环境变量键组', true, 'active', ''),
    (12, 'secret-mongodb', 'MongoDB Connection', 'file_secret', 'database', '\bmongodb(?:\+srv)?://(?P<username>[^:@/\s]+):(?P<password>[^\s/]+)@(?P<address>[A-Za-z0-9._:\[\]-]+)(?:/(?P<auth_source>[^?#\s]+))?', '{"host_keys": ["mongo_host", "mongodb_host"], "pass_keys": ["mongo_password", "mongodb_password", "mongo_initdb_root_password"], "port_keys": ["mongo_port", "mongodb_port"], "user_keys": ["mongo_user", "mongodb_user", "mongo_initdb_root_username"], "default_port": 27017, "resource_kind": "mongodb"}', 'MongoDB URI 与环境变量键组', true, 'active', ''),
    (13, 'secret-openai', 'OpenAI API Key', 'file_secret', 'credential', '\b(?P<password>sk-(?:proj-|svcacct-)?[A-Za-z0-9_-]{24,})\b', '{"addr_keys": ["openai_base_url", "openai_api_base"], "pass_keys": ["openai_api_key"], "resource_kind": "openai"}', 'OpenAI API Key 与 Base URL 识别', true, 'active', ''),
    (14, 'secret-anthropic', 'Anthropic API Key', 'file_secret', 'credential', '\b(?P<password>sk-ant-[A-Za-z0-9_-]{24,})\b', '{"addr_keys": ["anthropic_base_url"], "pass_keys": ["anthropic_api_key"], "resource_kind": "anthropic"}', 'Anthropic API Key 识别', true, 'active', ''),
    (6, 'secret-aliyun-ak', 'Alibaba Cloud AccessKey', 'file_secret', 'cloud', '\b(?P<username>LTAI[0-9A-Za-z]{12,24})\b', '{"pass_keys": ["alibaba_cloud_access_key_secret", "aliyun_access_key_secret", "oss_access_key_secret", "accesskeysecret"], "user_keys": ["alibaba_cloud_access_key_id", "aliyun_access_key_id", "oss_access_key_id", "accesskeyid"], "extra_keys": {"region": ["aliyun_region", "oss_region"], "session_token": ["aliyun_sts_token", "security_token"]}, "resource_kind": "alibaba-cloud"}', '阿里云 RAM/OSS AccessKey 键组与 LTAI 前缀识别', true, 'active', ''),
    (15, 'secret-ssh-private-key', 'SSH Private Key', 'file_secret', 'credential', '(?s)(?P<password>-----BEGIN (?:OPENSSH|RSA|EC|DSA) PRIVATE KEY-----.+?-----END (?:OPENSSH|RSA|EC|DSA) PRIVATE KEY-----)', '{"resource_kind": "ssh"}', 'PEM 与 OpenSSH 私钥块识别', true, 'active', ''),
    (7, 'secret-tencent-ak', 'Tencent Cloud SecretId', 'file_secret', 'cloud', '\b(?P<username>AKID[0-9A-Za-z]{13,36})\b', '{"pass_keys": ["tencentcloud_secret_key", "qcloud_secret_key", "cos_secret_key", "secretkey"], "user_keys": ["tencentcloud_secret_id", "qcloud_secret_id", "cos_secret_id", "secretid"], "extra_keys": {"region": ["tencentcloud_region", "cos_region"], "session_token": ["tencentcloud_token"]}, "resource_kind": "tencent-cloud"}', '腾讯云 CAM/COS SecretId 键组与 AKID 前缀识别', true, 'active', '');

INSERT INTO probe_settings (organization_id, auto_probe, auto_kinds, auto_survey_scope, max_keys) VALUES
    (0, false, '{}', 'off', 0);

INSERT INTO survey_derivation (organization_id, auto_scope, max_depth) VALUES
    (0, 'all', 0);

SELECT pg_catalog.setval('bridges_id_seq', 1, true);

SELECT pg_catalog.setval('exclusions_id_seq', 253, true);

SELECT pg_catalog.setval('fingerprints_id_seq', 41, true);

SELECT pg_catalog.setval('networks_id_seq', 1, true);

SELECT pg_catalog.setval('probe_rules_id_seq', 22, true);

-- +goose Down
DROP VIEW assets;
DROP TABLE bridges, browser_session_states, browser_sessions, certificates, endpoints, exclusions, expkit_intakes, findings, fingerprint_intakes, fingerprints, host_networks, host_relations, hosts, journal, journal_deliveries, networks, node_tasks, nodes, organization_hosts, organizations, paths, probe_rules, probe_settings, probes, resource_routes, resources, site_ips, sites, survey_derivation, survey_node_tasks, surveys CASCADE;
DROP SEQUENCE asset_ids;
DROP FUNCTION immutable_array_to_string(text[], text);
DROP FUNCTION immutable_text_sha256(text);
DROP FUNCTION set_host_key();
DROP FUNCTION set_updated_at();
