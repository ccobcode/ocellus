package prober

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/redis/go-redis/v9"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/rule"
)

const (
	dbProbeTimeout = 25 * time.Second
	// dbCloseTimeout 限定断开握手, 远端无响应时不阻塞探针收尾.
	dbCloseTimeout = 5 * time.Second
)

var mysqlDialSeq atomic.Uint64

func extraStr(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key]; ok && v != nil {
		return strings.TrimSpace(fmt.Sprint(v))
	}
	return ""
}

func extraBool(m map[string]any, key string) bool {
	s := strings.ToLower(extraStr(m, key))
	return s == "true" || s == "1" || s == "yes" || s == "require"
}

func probeMySQL(ctx context.Context, chain *dialer.Chain, task nodeapi.ProbeTask, ps *rule.ProbeSet) (nodeapi.ProbeResult, error) {
	if ps == nil {
		ps = rule.CompileProbeSet(rule.DefaultProbeRules())
	}
	dialName := fmt.Sprintf("ocellus_mysql_%d", mysqlDialSeq.Add(1))
	addr := strings.TrimSpace(task.Resource.Address)
	isUnix := strings.HasPrefix(strings.ToLower(addr), "unix://")

	mysql.RegisterDialContext(dialName, func(ctx context.Context, target string) (net.Conn, error) {
		if isUnix {
			return chain.DialContext(ctx, "unix", addr)
		}
		return chain.DialContext(ctx, "tcp", target)
	})
	defer mysql.DeregisterDialContext(dialName)

	cfg := mysql.NewConfig()
	cfg.User = task.Resource.Username
	cfg.Passwd = task.Resource.Password
	cfg.Net = dialName
	cfg.Addr = addr
	if isUnix {
		cfg.Addr = "unix-tunnel"
	} else if _, _, err := net.SplitHostPort(cfg.Addr); err != nil {
		cfg.Addr = net.JoinHostPort(strings.Trim(cfg.Addr, "[]"), "3306")
	}
	cfg.DBName = extraStr(task.Resource.Extra, "database")
	cfg.Timeout = dialer.DefaultConnectTimeout
	cfg.ReadTimeout = 15 * time.Second
	cfg.WriteTimeout = 15 * time.Second
	if extraBool(task.Resource.Extra, "tls") {
		cfg.TLSConfig = "skip-verify"
	}

	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nodeapi.ProbeResult{}, err
	}
	db := sql.OpenDB(connector)
	defer db.Close()
	db.SetMaxOpenConns(2)

	pctx, cancel := context.WithTimeout(ctx, dbProbeTimeout)
	defer cancel()

	var version, curUser, hostName string
	var readOnly int
	var secFilePriv sql.NullString
	began := time.Now()
	err = db.QueryRowContext(pctx, `SELECT VERSION(), CURRENT_USER(), @@hostname, @@read_only, @@secure_file_priv`).
		Scan(&version, &curUser, &hostName, &readOnly, &secFilePriv)
	if err != nil {
		if isMySQLAuthError(err) {
			return nodeapi.ProbeResult{
				Valid:        false,
				InvalidError: err.Error(),
				Summary:      "MySQL authentication rejected",
			}, nil
		}
		return nodeapi.ProbeResult{}, err
	}

	res := nodeapi.ProbeResult{
		Valid: true,
		Identity: map[string]any{
			"version":          version,
			"current_user":     curUser,
			"hostname":         hostName,
			"read_only":        readOnly == 1,
			"secure_file_priv": secFilePriv.String,
		},
	}

	var grants []string
	if gRows, gerr := db.QueryContext(pctx, `SHOW GRANTS`); gerr == nil {
		for gRows.Next() {
			var g string
			if gRows.Scan(&g) == nil {
				grants = append(grants, g)
			}
		}
		gRows.Close()
		res.Identity["grants"] = grants
	}
	res.Collectors = append(res.Collectors, nodeapi.CollectorReport{
		Name:       "identity",
		Status:     "ok",
		DurationMs: time.Since(began).Milliseconds(),
		Summary:    fmt.Sprintf("user=%s, version=%s, grants=%d", curUser, version, len(grants)),
	})

	// 表名与列名复用同一 LIKE 规则下推, 检视受预算上限约束并上报截断.
	sbegan := time.Now()
	srep := nodeapi.CollectorReport{Name: "schema"}
	maxKeys := budgetOf(task)
	likes := ps.DBTableLikes()
	tablesByKey := map[string]*rule.DBTableHit{}
	var tableOrder []string
	query, args := buildMySQLSchemaQuery(likes, maxKeys)
	rows, qerr := db.QueryContext(pctx, query, args...)
	if qerr != nil {
		srep.Status = classifyDBErrStatus(qerr)
		srep.Error = qerr.Error()
	} else {
		examined := 0
		truncated := false
		for rows.Next() {
			var schema, tbl string
			var estRows sql.NullInt64
			if rows.Scan(&schema, &tbl, &estRows) != nil {
				continue
			}
			examined++
			if examined >= maxKeys {
				truncated = true
				break
			}
			if hit, ok := ps.MatchDBTable(schema, tbl, estRows.Int64, nil); ok {
				k := schema + "." + tbl
				h := hit
				tablesByKey[k] = &h
				tableOrder = append(tableOrder, k)
			}
		}
		rows.Close()
		srep.Examined = examined
		srep.Truncated = truncated
		if truncated {
			srep.Budget = "keys"
		}
		srep.Status = "ok"
	}
	if srep.Status == "ok" {
		colQuery, colArgs := buildMySQLColumnQuery(likes, maxKeys)
		crows, cerr := db.QueryContext(pctx, colQuery, colArgs...)
		if cerr == nil {
			for crows.Next() {
				var schema, tbl, col string
				if crows.Scan(&schema, &tbl, &col) != nil {
					continue
				}
				srep.Examined++
				k := schema + "." + tbl
				hit, ok := ps.MatchDBTable(schema, tbl, 0, []string{col})
				if !ok {
					continue
				}
				if ex, has := tablesByKey[k]; has {
					ex.MatchedColumns = append(ex.MatchedColumns, hit.MatchedColumns...)
				} else {
					h := hit
					tablesByKey[k] = &h
					tableOrder = append(tableOrder, k)
				}
			}
			crows.Close()
		}
		for _, k := range tableOrder {
			res.DBTables = append(res.DBTables, *tablesByKey[k])
		}
		srep.Summary = fmt.Sprintf("sensitive_tables=%d", len(res.DBTables))
	}
	srep.DurationMs = time.Since(sbegan).Milliseconds()
	res.Collectors = append(res.Collectors, srep)

	if !isUnix && cfg.Addr != "" {
		if h, pStr, serr := net.SplitHostPort(cfg.Addr); serr == nil {
			p, _ := strconv.Atoi(pStr)
			if p > 0 {
				res.Observations = append(res.Observations, nodeapi.DiscoveredEndpoint{
					IP:       onlyIP(h),
					Hostname: onlyDomain(h),
					Port:     p,
					Protocol: "mysql",
				})
			}
		}
	}
	res.Summary = fmt.Sprintf("MySQL %s (%s): %d sensitive tables", shortVer(version), curUser, len(res.DBTables))
	return res, nil
}

func isMySQLAuthError(err error) bool {
	var me *mysql.MySQLError
	if errors.As(err, &me) {
		// 1045: Access denied; 1698: auth_socket access denied
		return me.Number == 1045 || me.Number == 1698
	}
	return false
}

func buildMySQLSchemaQuery(likes []string, limit int) (string, []any) {
	if limit <= 0 {
		limit = defaultMaxKeys
	}
	base := "SELECT table_schema, table_name, COALESCE(table_rows, 0) FROM information_schema.tables WHERE table_schema NOT IN ('information_schema', 'mysql', 'performance_schema', 'sys')"
	if len(likes) == 0 {
		return base + fmt.Sprintf(" LIMIT %d", limit), nil
	}
	conds := make([]string, len(likes))
	args := make([]any, len(likes))
	for i, lk := range likes {
		conds[i] = "LOWER(table_name) LIKE ?"
		args[i] = lk
	}
	return base + " AND (" + strings.Join(conds, " OR ") + fmt.Sprintf(") LIMIT %d", limit), args
}

func buildMySQLColumnQuery(likes []string, limit int) (string, []any) {
	if limit <= 0 {
		limit = defaultMaxKeys
	}
	base := "SELECT table_schema, table_name, column_name FROM information_schema.columns WHERE table_schema NOT IN ('information_schema', 'mysql', 'performance_schema', 'sys')"
	if len(likes) == 0 {
		return base + fmt.Sprintf(" LIMIT %d", limit), nil
	}
	conds := make([]string, len(likes))
	args := make([]any, len(likes))
	for i, lk := range likes {
		conds[i] = "LOWER(column_name) LIKE ?"
		args[i] = lk
	}
	return base + " AND (" + strings.Join(conds, " OR ") + fmt.Sprintf(") LIMIT %d", limit), args
}

func probePostgreSQL(ctx context.Context, chain *dialer.Chain, task nodeapi.ProbeTask, ps *rule.ProbeSet) (nodeapi.ProbeResult, error) {
	if ps == nil {
		ps = rule.CompileProbeSet(rule.DefaultProbeRules())
	}
	addr := strings.TrimSpace(task.Resource.Address)
	isUnix := strings.HasPrefix(strings.ToLower(addr), "unix://")

	cfg, err := pgx.ParseConfig("postgres://127.0.0.1:5432/postgres")
	if err != nil {
		return nodeapi.ProbeResult{}, err
	}
	cfg.User = task.Resource.Username
	if cfg.User == "" {
		cfg.User = "postgres"
	}
	cfg.Password = task.Resource.Password
	if dbName := extraStr(task.Resource.Extra, "database"); dbName != "" {
		cfg.Database = dbName
	} else {
		cfg.Database = cfg.User
	}
	sslmode := strings.ToLower(extraStr(task.Resource.Extra, "sslmode"))
	if sslmode == "require" || sslmode == "verify-ca" || sslmode == "verify-full" {
		cfg.TLSConfig = &tls.Config{InsecureSkipVerify: true}
	} else {
		cfg.TLSConfig = nil
	}

	dialTarget := addr
	if !isUnix {
		if _, _, serr := net.SplitHostPort(dialTarget); serr != nil {
			dialTarget = net.JoinHostPort(strings.Trim(dialTarget, "[]"), "5432")
		}
	}
	cfg.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) {
		if isUnix {
			return chain.DialContext(ctx, "unix", addr)
		}
		return chain.DialContext(ctx, "tcp", dialTarget)
	}
	cfg.ConnectTimeout = dialer.DefaultConnectTimeout

	pctx, cancel := context.WithTimeout(ctx, dbProbeTimeout)
	defer cancel()

	began := time.Now()
	conn, err := pgx.ConnectConfig(pctx, cfg)
	if err != nil && cfg.Database != "postgres" && isPGMissingDBError(err) {
		cfg.Database = "postgres"
		conn, err = pgx.ConnectConfig(pctx, cfg)
	}
	if err != nil {
		if isPGAuthError(err) {
			return nodeapi.ProbeResult{
				Valid:        false,
				InvalidError: err.Error(),
				Summary:      "PostgreSQL authentication rejected",
			}, nil
		}
		return nodeapi.ProbeResult{}, err
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), dbCloseTimeout)
		defer cancel()
		_ = conn.Close(cctx)
	}()

	var version, curUser, curDB string
	var isSuper, canCreateRole, canCreateDB, canReadServerFiles bool
	err = conn.QueryRow(pctx, `
		SELECT version(), current_user, current_database(),
		       COALESCE(r.rolsuper, false), COALESCE(r.rolcreaterole, false), COALESCE(r.rolcreatedb, false),
		       pg_has_role(current_user, 'pg_read_server_files', 'USAGE')
		FROM (SELECT 1) x
		LEFT JOIN pg_roles r ON r.rolname = current_user`).
		Scan(&version, &curUser, &curDB, &isSuper, &canCreateRole, &canCreateDB, &canReadServerFiles)
	if err != nil {
		return nodeapi.ProbeResult{}, err
	}

	res := nodeapi.ProbeResult{
		Valid: true,
		Identity: map[string]any{
			"version":              version,
			"current_user":         curUser,
			"current_database":     curDB,
			"superuser":            isSuper,
			"create_role":          canCreateRole,
			"create_db":            canCreateDB,
			"pg_read_server_files": canReadServerFiles,
		},
		Collectors: []nodeapi.CollectorReport{{
			Name:       "identity",
			Status:     "ok",
			DurationMs: time.Since(began).Milliseconds(),
			Summary:    fmt.Sprintf("user=%s, superuser=%v, db=%s", curUser, isSuper, curDB),
		}},
	}

	sbegan := time.Now()
	srep := nodeapi.CollectorReport{Name: "schema"}
	maxKeys := budgetOf(task)
	likes := ps.DBTableLikes()
	tablesByKey := map[string]*rule.DBTableHit{}
	var tableOrder []string
	// likes 为空时不下推筛选 (同 MySQL), 列举受 maxKeys 约束.
	likeCond := func(col string, args []any) (string, []any) {
		if len(likes) == 0 {
			return "", args
		}
		return " AND LOWER(" + col + ") LIKE ANY($" + strconv.Itoa(len(args)+1) + ")", append(args, likes)
	}
	tableCond, tableArgs := likeCond("c.relname", []any{maxKeys})
	rows, qerr := conn.Query(pctx, `
		SELECT n.nspname, c.relname, GREATEST(c.reltuples::bigint, 0)
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'p')
		  AND n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast')`+tableCond+`
		LIMIT $1`, tableArgs...)
	if qerr != nil {
		srep.Status = classifyDBErrStatus(qerr)
		srep.Error = qerr.Error()
	} else {
		examined := 0
		truncated := false
		for rows.Next() {
			var schema, tbl string
			var est int64
			if rows.Scan(&schema, &tbl, &est) != nil {
				continue
			}
			examined++
			if examined >= maxKeys {
				truncated = true
				break
			}
			if hit, ok := ps.MatchDBTable(schema, tbl, est, nil); ok {
				k := schema + "." + tbl
				h := hit
				tablesByKey[k] = &h
				tableOrder = append(tableOrder, k)
			}
		}
		rows.Close()
		srep.Examined = examined
		srep.Truncated = truncated
		if truncated {
			srep.Budget = "keys"
		}
		srep.Status = "ok"
	}
	if srep.Status == "ok" {
		colCond, colArgs := likeCond("a.attname", []any{maxKeys})
		crows, cerr := conn.Query(pctx, `
			SELECT n.nspname, c.relname, a.attname
			FROM pg_attribute a
			JOIN pg_class c ON c.oid = a.attrelid
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE a.attnum > 0 AND NOT a.attisdropped
			  AND c.relkind IN ('r', 'p')
			  AND n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast')`+colCond+`
			LIMIT $1`, colArgs...)
		if cerr == nil {
			for crows.Next() {
				var schema, tbl, col string
				if crows.Scan(&schema, &tbl, &col) != nil {
					continue
				}
				srep.Examined++
				k := schema + "." + tbl
				hit, ok := ps.MatchDBTable(schema, tbl, 0, []string{col})
				if !ok {
					continue
				}
				if ex, has := tablesByKey[k]; has {
					ex.MatchedColumns = append(ex.MatchedColumns, hit.MatchedColumns...)
				} else {
					h := hit
					tablesByKey[k] = &h
					tableOrder = append(tableOrder, k)
				}
			}
			crows.Close()
		}
		for _, k := range tableOrder {
			res.DBTables = append(res.DBTables, *tablesByKey[k])
		}
		srep.Summary = fmt.Sprintf("sensitive_tables=%d", len(res.DBTables))
	}
	srep.DurationMs = time.Since(sbegan).Milliseconds()
	res.Collectors = append(res.Collectors, srep)

	if !isUnix && dialTarget != "" {
		if h, pStr, serr := net.SplitHostPort(dialTarget); serr == nil {
			p, _ := strconv.Atoi(pStr)
			if p > 0 {
				res.Observations = append(res.Observations, nodeapi.DiscoveredEndpoint{
					IP:       onlyIP(h),
					Hostname: onlyDomain(h),
					Port:     p,
					Protocol: "postgresql",
				})
			}
		}
	}
	res.Summary = fmt.Sprintf("PostgreSQL (%s, superuser=%v): %d sensitive tables", curUser, isSuper, len(res.DBTables))
	return res, nil
}

func isPGAuthError(err error) bool {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code == "28P01" || pe.Code == "28000"
	}
	return strings.Contains(strings.ToLower(err.Error()), "password authentication failed")
}

func isPGMissingDBError(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "3D000"
}

func probeRedis(ctx context.Context, chain *dialer.Chain, task nodeapi.ProbeTask, ps *rule.ProbeSet) (nodeapi.ProbeResult, error) {
	if ps == nil {
		ps = rule.CompileProbeSet(rule.DefaultProbeRules())
	}
	addr := strings.TrimSpace(task.Resource.Address)
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(strings.Trim(addr, "[]"), "6379")
	}
	dbIdx, _ := strconv.Atoi(extraStr(task.Resource.Extra, "db"))
	opts := &redis.Options{
		Addr:         addr,
		Username:     task.Resource.Username,
		Password:     task.Resource.Password,
		DB:           max(dbIdx, 0),
		DialTimeout:  dialer.DefaultConnectTimeout,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		PoolSize:     2,
		Dialer: func(ctx context.Context, network, address string) (net.Conn, error) {
			return chain.DialContext(ctx, network, address)
		},
	}
	if extraBool(task.Resource.Extra, "tls") {
		opts.TLSConfig = &tls.Config{InsecureSkipVerify: true}
	}

	rdb := redis.NewClient(opts)
	defer rdb.Close()

	pctx, cancel := context.WithTimeout(ctx, dbProbeTimeout)
	defer cancel()

	began := time.Now()
	if err := rdb.Ping(pctx).Err(); err != nil {
		if isRedisAuthError(err) {
			return nodeapi.ProbeResult{
				Valid:        false,
				InvalidError: err.Error(),
				Summary:      "Redis authentication rejected",
			}, nil
		}
		return nodeapi.ProbeResult{}, err
	}

	res := nodeapi.ProbeResult{
		Valid:    true,
		Identity: map[string]any{},
	}
	if who, err := rdb.Do(pctx, "ACL", "WHOAMI").Text(); err == nil {
		res.Identity["acl_whoami"] = who
	}
	var redisVersion string
	if infoSrv, err := rdb.Info(pctx, "server").Result(); err == nil {
		for _, line := range strings.Split(infoSrv, "\n") {
			if k, v, ok := strings.Cut(strings.TrimSpace(line), ":"); ok && k == "redis_version" {
				redisVersion = v
				res.Identity["version"] = v
			}
		}
	}
	if cfgMap, err := rdb.ConfigGet(pctx, "dir").Result(); err == nil {
		if d, ok := cfgMap["dir"]; ok {
			res.Identity["dir"] = d
		}
	}
	res.Collectors = append(res.Collectors, nodeapi.CollectorReport{
		Name:       "identity",
		Status:     "ok",
		DurationMs: time.Since(began).Milliseconds(),
		Summary:    fmt.Sprintf("version=%s, acl=%v", firstNonEmpty(redisVersion, "unknown"), res.Identity["acl_whoami"]),
	})

	// 按规则 glob 执行 SCAN MATCH (仅采键名前缀, 禁止 GET 键值), 受预算上限约束.
	sbegan := time.Now()
	srep := nodeapi.CollectorReport{Name: "schema", Status: "ok"}
	maxKeys := budgetOf(task)
	if ks, err := rdb.Info(pctx, "keyspace").Result(); err == nil {
		res.Identity["keyspace"] = strings.TrimSpace(ks)
	}
	globs := ps.RedisGlobs()
	if len(globs) == 0 {
		globs = []string{"*"}
	}
	var keys []string
	truncated := false
scanLoop:
	for _, g := range globs {
		var cursor uint64
		for {
			batch, next, err := rdb.Scan(pctx, cursor, g, 500).Result()
			if err != nil {
				srep.Status = classifyDBErrStatus(err)
				srep.Error = err.Error()
				break scanLoop
			}
			keys = append(keys, batch...)
			if len(keys) >= maxKeys {
				truncated = true
				break scanLoop
			}
			if next == 0 {
				break
			}
			cursor = next
		}
	}
	if srep.Status == "ok" {
		prefixCounts := map[string]int64{}
		for _, k := range keys {
			pfx := k
			for _, sep := range []string{":", ".", "/"} {
				if idx := strings.Index(pfx, sep); idx > 0 {
					pfx = pfx[:idx]
					break
				}
			}
			prefixCounts[pfx]++
		}
		dbLabel := fmt.Sprintf("db%d", max(dbIdx, 0))
		for pfx, cnt := range prefixCounts {
			if hit, ok := ps.MatchDBTable(dbLabel, pfx, cnt, nil); ok {
				res.DBTables = append(res.DBTables, hit)
			}
		}
		srep.Examined = len(keys)
		srep.Truncated = truncated
		if truncated {
			srep.Budget = "keys"
		}
		srep.Summary = fmt.Sprintf("sampled_keys=%d, sensitive_prefixes=%d", len(keys), len(res.DBTables))
	}
	srep.DurationMs = time.Since(sbegan).Milliseconds()
	res.Collectors = append(res.Collectors, srep)

	if h, pStr, serr := net.SplitHostPort(addr); serr == nil {
		p, _ := strconv.Atoi(pStr)
		if p > 0 {
			res.Observations = append(res.Observations, nodeapi.DiscoveredEndpoint{
				IP:       onlyIP(h),
				Hostname: onlyDomain(h),
				Port:     p,
				Protocol: "redis",
			})
		}
	}
	res.Summary = fmt.Sprintf("Redis %s: %d sensitive key prefixes", firstNonEmpty(redisVersion, "ok"), len(res.DBTables))
	return res, nil
}

func isRedisAuthError(err error) bool {
	msg := strings.ToUpper(err.Error())
	return strings.Contains(msg, "WRONGPASS") || strings.Contains(msg, "NOAUTH") || strings.Contains(msg, "ERR AUTH")
}

type mongoChainDialer struct{ chain *dialer.Chain }

func (d mongoChainDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return d.chain.DialContext(ctx, network, address)
}

func probeMongoDB(ctx context.Context, chain *dialer.Chain, task nodeapi.ProbeTask, ps *rule.ProbeSet) (nodeapi.ProbeResult, error) {
	if ps == nil {
		ps = rule.CompileProbeSet(rule.DefaultProbeRules())
	}
	addr := strings.TrimSpace(task.Resource.Address)
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(strings.Trim(addr, "[]"), "27017")
	}

	clientOpts := options.Client().
		SetHosts([]string{addr}).
		SetDirect(true).
		SetDialer(mongoChainDialer{chain: chain}).
		SetConnectTimeout(dialer.DefaultConnectTimeout).
		SetServerSelectionTimeout(dialer.DefaultConnectTimeout)

	if task.Resource.Username != "" || task.Resource.Password != "" {
		authSource := extraStr(task.Resource.Extra, "auth_source")
		if authSource == "" {
			authSource = "admin"
		}
		clientOpts.SetAuth(options.Credential{
			Username:   task.Resource.Username,
			Password:   task.Resource.Password,
			AuthSource: authSource,
		})
	}
	if extraBool(task.Resource.Extra, "tls") {
		clientOpts.SetTLSConfig(&tls.Config{InsecureSkipVerify: true})
	}

	cli, err := mongo.Connect(clientOpts)
	if err != nil {
		return nodeapi.ProbeResult{}, err
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), dbCloseTimeout)
		defer cancel()
		_ = cli.Disconnect(cctx)
	}()

	pctx, cancel := context.WithTimeout(ctx, dbProbeTimeout)
	defer cancel()

	began := time.Now()
	var buildInfo bson.M
	err = cli.Database("admin").RunCommand(pctx, bson.D{{Key: "buildInfo", Value: 1}}).Decode(&buildInfo)
	if err != nil {
		if isMongoAuthError(err) {
			return nodeapi.ProbeResult{
				Valid:        false,
				InvalidError: err.Error(),
				Summary:      "MongoDB authentication rejected",
			}, nil
		}
		return nodeapi.ProbeResult{}, err
	}

	version := fmt.Sprint(buildInfo["version"])
	res := nodeapi.ProbeResult{
		Valid: true,
		Identity: map[string]any{
			"version": version,
		},
	}
	var connStatus bson.M
	if cli.Database("admin").RunCommand(pctx, bson.D{{Key: "connectionStatus", Value: 1}}).Decode(&connStatus) == nil {
		if authInfo, ok := connStatus["authInfo"]; ok {
			res.Identity["auth_info"] = authInfo
		}
	}
	res.Collectors = append(res.Collectors, nodeapi.CollectorReport{
		Name:       "identity",
		Status:     "ok",
		DurationMs: time.Since(began).Milliseconds(),
		Summary:    "version=" + version,
	})

	sbegan := time.Now()
	srep := nodeapi.CollectorReport{Name: "schema"}
	dbs, derr := cli.ListDatabaseNames(pctx, bson.D{})
	if derr != nil {
		if isMongoAuthError(derr) && task.Resource.Username == "" && task.Resource.Password == "" {
			// 未授权连接可读 buildInfo 但 listDatabases 被拒时判定为需鉴权 (无效资源).
			return nodeapi.ProbeResult{
				Valid:        false,
				InvalidError: derr.Error(),
				Summary:      "MongoDB requires authentication",
			}, nil
		}
		srep.Status = classifyDBErrStatus(derr)
		srep.Error = derr.Error()
	} else {
		for _, dbName := range dbs {
			if dbName == "admin" || dbName == "local" || dbName == "config" {
				continue
			}
			colls, cerr := cli.Database(dbName).ListCollectionNames(pctx, bson.D{})
			if cerr != nil {
				continue
			}
			for _, coll := range colls {
				est, _ := cli.Database(dbName).Collection(coll).EstimatedDocumentCount(pctx)
				if hit, ok := ps.MatchDBTable(dbName, coll, est, nil); ok {
					res.DBTables = append(res.DBTables, hit)
				}
			}
		}
		srep.Status = "ok"
		srep.Summary = fmt.Sprintf("databases=%d, sensitive_collections=%d", len(dbs), len(res.DBTables))
	}
	srep.DurationMs = time.Since(sbegan).Milliseconds()
	res.Collectors = append(res.Collectors, srep)

	if h, pStr, serr := net.SplitHostPort(addr); serr == nil {
		p, _ := strconv.Atoi(pStr)
		if p > 0 {
			res.Observations = append(res.Observations, nodeapi.DiscoveredEndpoint{
				IP:       onlyIP(h),
				Hostname: onlyDomain(h),
				Port:     p,
				Protocol: "mongodb",
			})
		}
	}
	res.Summary = fmt.Sprintf("MongoDB %s: %d sensitive collections", shortVer(version), len(res.DBTables))
	return res, nil
}

func isMongoAuthError(err error) bool {
	var ce mongo.CommandError
	if errors.As(err, &ce) {
		return ce.Code == 18 || ce.Code == 13
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "authentication failed") || strings.Contains(msg, "auth error")
}

func classifyDBErrStatus(err error) string {
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "denied") || strings.Contains(msg, "permission") || strings.Contains(msg, "unauthorized") || strings.Contains(msg, "noperm") {
		return "denied"
	}
	return "failed"
}

func shortVer(v string) string {
	s := strings.Fields(strings.TrimSpace(v))
	if len(s) == 0 {
		return ""
	}
	if len(s[0]) > 64 {
		return s[0][:64]
	}
	return s[0]
}

func onlyIP(h string) string {
	h = strings.Trim(h, "[]")
	if net.ParseIP(h) != nil {
		return h
	}
	return ""
}

func onlyDomain(h string) string {
	h = strings.Trim(h, "[]")
	if net.ParseIP(h) == nil {
		return h
	}
	return ""
}
