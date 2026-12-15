-- 对齐字段契约: 补 updated_at 触发器, 三张序列表改为 IDENTITY, 路径恒属组织, 删去由 enabled 派生的 status, 投递错误列名为 error, 约束名随表与列的现名.
-- +goose Up

CREATE TRIGGER trg_expkit_intakes_updated_at BEFORE UPDATE ON expkit_intakes FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_probe_settings_updated_at BEFORE UPDATE ON probe_settings FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_survey_derivation_updated_at BEFORE UPDATE ON survey_derivation FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 基线把空表的 bridges_id_seq 置为已用 1: 尚未建过网桥的库从 1 开始编号.
SELECT setval('bridges_id_seq', 1, false)
WHERE NOT EXISTS (SELECT 1 FROM bridges) AND (SELECT last_value FROM bridges_id_seq) = 1;

-- 序列默认值改为 GENERATED ALWAYS AS IDENTITY, 保留原序列位置.
-- +goose StatementBegin
DO $$
DECLARE
    t text;
    seq text;
    v bigint;
    called boolean;
BEGIN
    FOREACH t IN ARRAY ARRAY['exclusions', 'expkit_intakes', 'fingerprint_intakes'] LOOP
        CONTINUE WHEN (SELECT attidentity FROM pg_attribute WHERE attrelid = t::regclass AND attname = 'id') <> '';
        seq := pg_get_serial_sequence(t, 'id');
        EXECUTE format('SELECT last_value, is_called FROM %s', seq) INTO v, called;
        EXECUTE format('ALTER TABLE %I ALTER COLUMN id DROP DEFAULT', t);
        EXECUTE format('DROP SEQUENCE %s', seq);
        EXECUTE format('ALTER TABLE %I ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (SEQUENCE NAME %I)', t, t || '_id_seq');
        PERFORM setval(pg_get_serial_sequence(t, 'id'), v, called);
    END LOOP;
END $$;
-- +goose StatementEnd

-- 路径是组织自有记录 (随组织删除): 删去存量无组织路径后 organization_id 改为 NOT NULL.
DELETE FROM paths WHERE organization_id IS NULL;
ALTER TABLE paths DROP CONSTRAINT IF EXISTS paths_organization_id_check;
ALTER TABLE paths ALTER COLUMN organization_id SET NOT NULL;

ALTER TABLE fingerprints DROP COLUMN status;
ALTER TABLE probe_rules DROP COLUMN status;

ALTER TABLE journal_deliveries RENAME COLUMN last_error TO error;

ALTER TABLE browser_session_states RENAME CONSTRAINT browser_session_states_session_id_fkey TO browser_session_states_browser_session_id_fkey;

-- 非空约束名随表与列的现名 (<表>_<列>_not_null).
-- +goose StatementBegin
DO $$
DECLARE
    r record;
BEGIN
    FOR r IN
        SELECT c.relname AS tbl, con.conname AS old, c.relname || '_' || a.attname || '_not_null' AS new
        FROM pg_constraint con
        JOIN pg_class c ON c.oid = con.conrelid
        JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum = con.conkey[1]
        WHERE c.relnamespace = current_schema()::regnamespace AND con.contype = 'n'
          AND con.conname <> c.relname || '_' || a.attname || '_not_null'
          AND length(c.relname || '_' || a.attname || '_not_null') <= 63
    LOOP
        EXECUTE format('ALTER TABLE %I RENAME CONSTRAINT %I TO %I', r.tbl, r.old, r.new);
    END LOOP;
END $$;
-- +goose StatementEnd

-- +goose Down
-- 约束改名不还原; 删去的无组织路径不可恢复.
ALTER TABLE browser_session_states RENAME CONSTRAINT browser_session_states_browser_session_id_fkey TO browser_session_states_session_id_fkey;

ALTER TABLE journal_deliveries RENAME COLUMN error TO last_error;

ALTER TABLE probe_rules ADD COLUMN status text DEFAULT 'active'::text NOT NULL,
    ADD CONSTRAINT probe_rules_status_check CHECK ((status = ANY (ARRAY['active'::text, 'disabled'::text])));
UPDATE probe_rules SET status = CASE WHEN enabled THEN 'active' ELSE 'disabled' END;
ALTER TABLE fingerprints ADD COLUMN status text DEFAULT 'active'::text NOT NULL,
    ADD CONSTRAINT fingerprints_status_check CHECK ((status = ANY (ARRAY['active'::text, 'disabled'::text])));
UPDATE fingerprints SET status = CASE WHEN enabled THEN 'active' ELSE 'disabled' END;

ALTER TABLE paths ALTER COLUMN organization_id DROP NOT NULL;
ALTER TABLE paths ADD CONSTRAINT paths_organization_id_check CHECK ((organization_id IS NOT NULL)) NOT VALID;

-- +goose StatementBegin
DO $$
DECLARE
    t text;
    v bigint;
    called boolean;
BEGIN
    FOREACH t IN ARRAY ARRAY['exclusions', 'expkit_intakes', 'fingerprint_intakes'] LOOP
        EXECUTE format('SELECT last_value, is_called FROM %s', pg_get_serial_sequence(t, 'id')) INTO v, called;
        EXECUTE format('ALTER TABLE %I ALTER COLUMN id DROP IDENTITY', t);
        EXECUTE format('CREATE SEQUENCE %I OWNED BY %I.id', t || '_id_seq', t);
        PERFORM setval(t || '_id_seq', v, called);
        EXECUTE format('ALTER TABLE %I ALTER COLUMN id SET DEFAULT nextval(%L::regclass)', t, t || '_id_seq');
    END LOOP;
END $$;
-- +goose StatementEnd

DROP TRIGGER trg_survey_derivation_updated_at ON survey_derivation;
DROP TRIGGER trg_probe_settings_updated_at ON probe_settings;
DROP TRIGGER trg_expkit_intakes_updated_at ON expkit_intakes;
