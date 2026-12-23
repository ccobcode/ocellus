-- 资产列表与检索的取数: 视图 assets 拆成端点与站点两个分支视图, 列表按分支各取一页再合并, 排序索引与 LIMIT 在分支内生效;
-- 站点的最近 IP 改为按 (site_id, host_id) 唯一键联结, 用不到地址与地理字段的查询 (计数) 可以整段省去; http_body 补上 trigram 索引, 裸词检索不再全表扫描.
-- +goose Up

CREATE VIEW asset_endpoints AS
 SELECT 'endpoint'::character varying(16) AS kind, e.id, h.id AS host_id, h.network_id, n.key AS network_key, h.key AS host, e.ip,
    ''::character varying(253) AS hostname, e.port, e.transport, e.protocol, e.security, e.status, e.raw_banner, e.banner_sha256,
    e.http_status_code, e.http_title, e.http_headers, e.http_body, e.body_sha256, e.headers_sha256, e.icon_hash, e.icon_md5, e.icon_sha256,
    e.certificate_sha256, c.subject AS certificate_subject, c.issuer AS certificate_issuer, c.not_before AS certificate_not_before,
    c.not_after AS certificate_not_after, c.sans AS certificate_sans, c.serial AS certificate_serial, e.tls_version, e.tls_cipher, e.technologies,
    (NULLIF((h.country)::text, ''::text))::character varying(2) AS country, h.asn, NULLIF(h.asn_name, ''::text) AS asn_name,
    (NULLIF((h.os)::text, ''::text))::character varying(64) AS os, e.first_seen_at, e.last_seen_at, e.created_at, e.updated_at
   FROM endpoints e
     JOIN hosts h ON h.id = e.host_id
     JOIN networks n ON n.id = h.network_id
     LEFT JOIN certificates c ON c.sha256 = e.certificate_sha256;

CREATE VIEW asset_sites AS
 SELECT 'site'::character varying(16) AS kind, w.id, d.id AS host_id, d.network_id, n.key AS network_key, d.key AS host, l.ip,
    w.hostname, w.port, 'tcp'::character varying(8) AS transport, w.protocol, w.security, w.status, w.raw_banner, w.banner_sha256,
    w.http_status_code, w.http_title, w.http_headers, w.http_body, w.body_sha256, w.headers_sha256, w.icon_hash, w.icon_md5, w.icon_sha256,
    w.certificate_sha256, c.subject AS certificate_subject, c.issuer AS certificate_issuer, c.not_before AS certificate_not_before,
    c.not_after AS certificate_not_after, c.sans AS certificate_sans, c.serial AS certificate_serial, w.tls_version, w.tls_cipher, w.technologies,
    (NULLIF((h.country)::text, ''::text))::character varying(2) AS country, h.asn, NULLIF(h.asn_name, ''::text) AS asn_name,
    (NULLIF((h.os)::text, ''::text))::character varying(64) AS os, w.first_seen_at, w.last_seen_at, w.created_at, w.updated_at
   FROM sites w
     JOIN hosts d ON d.id = w.host_id
     JOIN networks n ON n.id = d.network_id
     LEFT JOIN site_ips l ON l.site_id = w.id AND l.host_id = (SELECT i.host_id FROM site_ips i WHERE i.site_id = w.id ORDER BY i.last_seen_at DESC, i.ip LIMIT 1)
     LEFT JOIN hosts h ON h.id = l.host_id
     LEFT JOIN certificates c ON c.sha256 = w.certificate_sha256;

CREATE OR REPLACE VIEW assets AS
 SELECT * FROM asset_endpoints
UNION ALL
 SELECT * FROM asset_sites;

CREATE INDEX idx_endpoints_body_trgm ON endpoints USING gin (http_body gin_trgm_ops);
CREATE INDEX idx_sites_body_trgm ON sites USING gin (http_body gin_trgm_ops);

-- +goose Down

DROP INDEX idx_sites_body_trgm;
DROP INDEX idx_endpoints_body_trgm;

CREATE OR REPLACE VIEW assets AS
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

DROP VIEW asset_sites;
DROP VIEW asset_endpoints;
