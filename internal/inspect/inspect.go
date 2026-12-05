// Package inspect provides read-only PostgreSQL introspection, health checks,
// and runtime diagnostic queries equivalent to pg_isready and psql meta-commands.
package inspect

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/runalsh/postgres-helper-go/internal/db"
)

// ListDatabases returns all databases on the PostgreSQL cluster (\l).
func ListDatabases(ctx context.Context, client *db.Client) (*db.QueryResult, error) {
	const q = `
SELECT d.datname AS name,
       pg_catalog.pg_get_userbyid(d.datdba) AS owner,
       pg_catalog.pg_encoding_to_char(d.encoding) AS encoding,
       d.datcollate AS collate,
       pg_catalog.pg_size_pretty(pg_catalog.pg_database_size(d.datname)) AS size
FROM pg_catalog.pg_database d
ORDER BY d.datname`
	return client.Execute(ctx, q)
}

// ListTables returns user tables and partitioned tables in the connected database (\dt).
func ListTables(ctx context.Context, client *db.Client) (*db.QueryResult, error) {
	const q = `
SELECT n.nspname AS schema,
       c.relname AS name,
       pg_catalog.pg_get_userbyid(c.relowner) AS owner,
       GREATEST(c.reltuples::bigint, 0) AS est_rows,
       pg_catalog.pg_size_pretty(pg_catalog.pg_total_relation_size(c.oid)) AS total_size
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p')
  AND n.nspname NOT IN ('pg_catalog', 'information_schema')
  AND n.nspname !~ '^pg_toast'
ORDER BY n.nspname, c.relname`
	return client.Execute(ctx, q)
}

// DescribeTable returns column definitions for tableName ("table" or "schema.table") (\d <table>).
func DescribeTable(ctx context.Context, client *db.Client, tableName string) (*db.QueryResult, error) {
	schema, table, err := ParseTableName(tableName)
	if err != nil {
		return nil, err
	}

	const q = `
SELECT a.attnum AS pos,
       a.attname AS column_name,
       pg_catalog.format_type(a.atttypid, a.atttypmod) AS data_type,
       NOT a.attnotnull AS nullable,
       COALESCE(pg_catalog.pg_get_expr(ad.adbin, ad.adrelid), '') AS default_value
FROM pg_catalog.pg_attribute a
JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_catalog.pg_attrdef ad ON ad.adrelid = a.attrelid AND ad.adnum = a.attnum
WHERE n.nspname = $1
  AND c.relname = $2
  AND a.attnum > 0
  AND NOT a.attisdropped
ORDER BY a.attnum`

	res, err := client.Execute(ctx, q, schema, table)
	if err != nil {
		return nil, err
	}
	if len(res.Rows) == 0 {
		return nil, fmt.Errorf("table %s.%s not found", schema, table)
	}
	return res, nil
}

// ListRoles returns non-system PostgreSQL roles (\du).
func ListRoles(ctx context.Context, client *db.Client) (*db.QueryResult, error) {
	const q = `
SELECT rolname AS role,
       rolsuper AS superuser,
       rolcreatedb AS create_db,
       rolcreaterole AS create_role,
       rolcanlogin AS can_login,
       rolreplication AS replication
FROM pg_catalog.pg_roles
WHERE rolname !~ '^pg_'
ORDER BY rolname`
	return client.Execute(ctx, q)
}

// ListIndexes returns user indexes in the connected database (\di).
func ListIndexes(ctx context.Context, client *db.Client) (*db.QueryResult, error) {
	const q = `
SELECT n.nspname AS schema,
       t.relname AS table_name,
       i.relname AS index_name,
       ix.indisprimary AS is_primary,
       ix.indisunique AS is_unique,
       pg_catalog.pg_size_pretty(pg_catalog.pg_relation_size(i.oid)) AS size
FROM pg_catalog.pg_index ix
JOIN pg_catalog.pg_class i ON i.oid = ix.indexrelid
JOIN pg_catalog.pg_class t ON t.oid = ix.indrelid
JOIN pg_catalog.pg_namespace n ON n.oid = t.relnamespace
WHERE n.nspname NOT IN ('pg_catalog', 'information_schema')
  AND n.nspname !~ '^pg_toast'
ORDER BY n.nspname, t.relname, i.relname`
	return client.Execute(ctx, q)
}

// StatActivity returns active (or all, when includeIdle is true) backend sessions.
func StatActivity(ctx context.Context, client *db.Client, includeIdle bool) (*db.QueryResult, error) {
	const q = `
SELECT pid,
       COALESCE(usename, '') AS username,
       COALESCE(datname, '') AS database,
       COALESCE(client_addr::text, 'local') AS client,
       COALESCE(state, '') AS state,
       COALESCE(wait_event_type, '') AS wait_event_type,
       COALESCE(wait_event, '') AS wait_event,
       COALESCE(ROUND(EXTRACT(EPOCH FROM (clock_timestamp() - query_start))::numeric, 2)::text, '0') AS duration_sec,
       LEFT(REGEXP_REPLACE(COALESCE(query, ''), '\s+', ' ', 'g'), 120) AS query
FROM pg_catalog.pg_stat_activity
WHERE pid <> pg_backend_pid()
  AND ($1 OR COALESCE(state, '') <> 'idle')
ORDER BY query_start ASC NULLS LAST`
	return client.Execute(ctx, q, includeIdle)
}

// StatLocks returns currently blocked queries and their blocking sessions.
func StatLocks(ctx context.Context, client *db.Client) (*db.QueryResult, error) {
	const q = `
SELECT blocked.pid AS blocked_pid,
       COALESCE(blocked.usename, '') AS blocked_user,
       blocking.pid AS blocking_pid,
       COALESCE(blocking.usename, '') AS blocking_user,
       COALESCE(ROUND(EXTRACT(EPOCH FROM (clock_timestamp() - blocked.query_start))::numeric, 2)::text, '0') AS wait_sec,
       LEFT(REGEXP_REPLACE(COALESCE(blocked.query, ''), '\s+', ' ', 'g'), 80) AS blocked_query,
       LEFT(REGEXP_REPLACE(COALESCE(blocking.query, ''), '\s+', ' ', 'g'), 80) AS blocking_query
FROM pg_catalog.pg_stat_activity blocked
JOIN pg_catalog.pg_stat_activity blocking
  ON blocking.pid = ANY(pg_catalog.pg_blocking_pids(blocked.pid))
ORDER BY blocked.query_start ASC NULLS LAST`
	return client.Execute(ctx, q)
}

// StatSizes returns user tables ordered by total relation size, including dead tuples.
func StatSizes(ctx context.Context, client *db.Client) (*db.QueryResult, error) {
	const q = `
SELECT schemaname AS schema,
       relname AS table_name,
       n_live_tup AS live_tuples,
       n_dead_tup AS dead_tuples,
       pg_catalog.pg_size_pretty(pg_catalog.pg_table_size(relid)) AS table_size,
       pg_catalog.pg_size_pretty(pg_catalog.pg_indexes_size(relid)) AS indexes_size,
       pg_catalog.pg_size_pretty(pg_catalog.pg_total_relation_size(relid)) AS total_size
FROM pg_catalog.pg_stat_user_tables
ORDER BY pg_catalog.pg_total_relation_size(relid) DESC, schemaname, relname`
	return client.Execute(ctx, q)
}

// CheckReady queries server readiness, role (primary/standby), version, and latency.
func CheckReady(ctx context.Context, client *db.Client, cfg db.Config) (*db.QueryResult, error) {
	start := time.Now()
	res, err := client.Execute(ctx, "SELECT pg_catalog.pg_is_in_recovery() AS in_recovery, pg_catalog.version() AS version")
	if err != nil {
		return nil, err
	}
	latency := time.Since(start)

	role := "primary"
	srvVersion := ""
	if len(res.Rows) > 0 && len(res.Rows[0]) >= 2 {
		if inRec, ok := res.Rows[0][0].(bool); ok && inRec {
			role = "standby"
		}
		if v, ok := res.Rows[0][1].(string); ok {
			srvVersion = v
		}
	}

	return &db.QueryResult{
		Columns:      []string{"status", "role", "host", "port", "database", "latency_ms", "version"},
		Rows:         [][]any{{"ready", role, cfg.Host, cfg.Port, cfg.Database, float64(latency.Microseconds()) / 1000.0, srvVersion}},
		RowsAffected: 1,
		CommandTag:   "READY",
		HasRows:      true,
		Duration:     latency,
	}, nil
}

// ParseTableName splits "schema.table" or "table" (defaulting schema to "public").
func ParseTableName(raw string) (schema, table string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", fmt.Errorf("table name is required")
	}
	parts := strings.Split(s, ".")
	switch len(parts) {
	case 1:
		t := trimIdentQuotes(parts[0])
		if t == "" {
			return "", "", fmt.Errorf("invalid table name %q", raw)
		}
		return "public", t, nil
	case 2:
		sc := trimIdentQuotes(parts[0])
		t := trimIdentQuotes(parts[1])
		if sc == "" || t == "" {
			return "", "", fmt.Errorf("invalid table name %q", raw)
		}
		return sc, t, nil
	default:
		return "", "", fmt.Errorf("invalid table name %q: expected <table> or <schema>.<table>", raw)
	}
}

func trimIdentQuotes(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return strings.ReplaceAll(s[1:len(s)-1], `""`, `"`)
	}
	return s
}
