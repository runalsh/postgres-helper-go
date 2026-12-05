// Package dump exports PostgreSQL schemas, data, and cluster globals as plain SQL scripts.
package dump

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/runalsh/postgres-helper-go/internal/db"
	"github.com/runalsh/postgres-helper-go/internal/inspect"
)

// Options controls single-database plain-SQL dump generation.
type Options struct {
	SchemaOnly bool
	DataOnly   bool
	Inserts    bool
	Clean      bool
	IfExists   bool
	Tables     []string
	Schemas    []string
}

// DumpAllOptions controls cluster-wide plain-SQL dump generation.
type DumpAllOptions struct {
	GlobalsOnly bool
	RolesOnly   bool
	Inserts     bool
	Clean       bool
	IfExists    bool
}

type tableInfo struct {
	OID    uint32
	Schema string
	Name   string
}

type colInfo struct {
	Name     string
	Type     string
	NotNull  bool
	Default  string
	Identity string // "", "a" (ALWAYS), "d" (BY DEFAULT)
	GenExpr  string // "s" (STORED)
}

// Database writes a consistent plain-SQL dump (REPEATABLE READ READ ONLY) to w.
func Database(ctx context.Context, client *db.Client, w io.Writer, opts Options) error {
	if opts.SchemaOnly && opts.DataOnly {
		return fmt.Errorf("--schema-only and --data-only cannot be used together")
	}

	if _, err := client.Execute(ctx, "BEGIN TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY"); err != nil {
		return fmt.Errorf("start snapshot transaction: %w", err)
	}
	defer func() {
		_, _ = client.Execute(context.Background(), "ROLLBACK")
	}()

	_, _ = fmt.Fprintf(w, "--\n-- PostgreSQL database dump (postgres-helper)\n--\n\n")
	_, _ = fmt.Fprintln(w, "SET statement_timeout = 0;")
	_, _ = fmt.Fprintln(w, "SET client_encoding = 'UTF8';")
	_, _ = fmt.Fprintln(w, "SET standard_conforming_strings = on;")
	_, _ = fmt.Fprintln(w, "SET check_function_bodies = false;")
	_, _ = fmt.Fprintln(w)

	tables, err := loadTables(ctx, client, opts.Schemas, opts.Tables)
	if err != nil {
		return err
	}

	if !opts.DataOnly {
		if opts.Clean {
			if err := writeCleanDDL(ctx, client, w, tables, opts.IfExists); err != nil {
				return err
			}
		}
		if err := writeSchemas(ctx, client, w, opts.Schemas); err != nil {
			return err
		}
		if err := writeSequencesDDL(ctx, client, w, opts.Schemas); err != nil {
			return err
		}
		for _, tbl := range tables {
			if err := writeTableDDL(ctx, client, w, tbl); err != nil {
				return err
			}
		}
	}

	if !opts.SchemaOnly {
		for _, tbl := range tables {
			if err := writeTableData(ctx, client, w, tbl, opts.Inserts); err != nil {
				return err
			}
		}
		if err := writeSequenceValues(ctx, client, w, opts.Schemas); err != nil {
			return err
		}
	}

	if !opts.DataOnly {
		if err := writeTableConstraintsAndIndexes(ctx, client, w, tables); err != nil {
			return err
		}
		if err := writeViews(ctx, client, w, opts.Schemas); err != nil {
			return err
		}
		if err := writeFunctions(ctx, client, w, opts.Schemas); err != nil {
			return err
		}
		if err := writeTriggers(ctx, client, w, tables); err != nil {
			return err
		}
	}

	_, _ = fmt.Fprintln(w, "-- Dump complete")
	return nil
}

// Cluster writes a cluster-wide plain-SQL dump (roles, tablespaces, databases, and per-DB dumps).
func Cluster(ctx context.Context, cfg db.Config, w io.Writer, opts DumpAllOptions) error {
	adminCfg := cfg
	if strings.TrimSpace(adminCfg.Database) == "" {
		adminCfg.Database = "postgres"
	}

	client, err := db.Connect(ctx, adminCfg)
	if err != nil {
		return err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = client.Close(closeCtx)
	}()

	_, _ = fmt.Fprintf(w, "--\n-- PostgreSQL cluster dump (postgres-helper)\n--\n\n")
	if err := writeRoles(ctx, client, w); err != nil {
		return err
	}
	if opts.RolesOnly {
		return nil
	}

	dbs, err := listClusterDatabases(ctx, client)
	if err != nil {
		return err
	}
	if err := writeCreateDatabases(ctx, client, w, dbs, opts.Clean, opts.IfExists); err != nil {
		return err
	}
	if opts.GlobalsOnly {
		return nil
	}

	for _, dbName := range dbs {
		_, _ = fmt.Fprintf(w, "\n\\connect %s\n\n", QuoteIdent(dbName))
		dbCfg := cfg
		dbCfg.Database = dbName
		dbClient, err := db.Connect(ctx, dbCfg)
		if err != nil {
			return fmt.Errorf("connect to database %q: %w", dbName, err)
		}
		dumpErr := Database(ctx, dbClient, w, Options{
			Inserts:  opts.Inserts,
			Clean:    opts.Clean,
			IfExists: opts.IfExists,
		})
		closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = dbClient.Close(closeCtx)
		cancel()
		if dumpErr != nil {
			return fmt.Errorf("dump database %q: %w", dbName, dumpErr)
		}
	}
	return nil
}

func loadTables(ctx context.Context, client *db.Client, schemas []string, tableFilters []string) ([]tableInfo, error) {
	const q = `
SELECT c.oid::bigint, n.nspname, c.relname
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind = 'r'
  AND n.nspname NOT IN ('pg_catalog', 'information_schema')
  AND n.nspname !~ '^pg_toast'
ORDER BY n.nspname, c.relname`

	res, err := client.Execute(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}

	schemaSet := toSet(schemas)
	tableFilterList, err := normalizeTableFilters(tableFilters)
	if err != nil {
		return nil, err
	}

	var out []tableInfo
	for _, row := range res.Rows {
		oid64, _ := toInt64(row[0])
		sc, _ := row[1].(string)
		name, _ := row[2].(string)
		if len(schemaSet) > 0 && !schemaSet[sc] {
			continue
		}
		if len(tableFilterList) > 0 && !tableFilterList[sc+"."+name] {
			continue
		}
		out = append(out, tableInfo{
			OID:    uint32(oid64),
			Schema: sc,
			Name:   name,
		})
	}
	return out, nil
}

func writeCleanDDL(ctx context.Context, client *db.Client, w io.Writer, tables []tableInfo, ifExists bool) error {
	ie := ""
	if ifExists {
		ie = "IF EXISTS "
	}
	for i := len(tables) - 1; i >= 0; i-- {
		t := tables[i]
		_, _ = fmt.Fprintf(w, "DROP TABLE %s%s CASCADE;\n", ie, QuoteQualified(t.Schema, t.Name))
	}
	if len(tables) > 0 {
		_, _ = fmt.Fprintln(w)
	}
	_ = ctx
	_ = client
	return nil
}

func writeSchemas(ctx context.Context, client *db.Client, w io.Writer, filter []string) error {
	const q = `
SELECT nspname
FROM pg_catalog.pg_namespace
WHERE nspname NOT IN ('pg_catalog', 'information_schema', 'public')
  AND nspname !~ '^pg_'
ORDER BY nspname`
	res, err := client.Execute(ctx, q)
	if err != nil {
		return fmt.Errorf("list schemas: %w", err)
	}
	filterSet := toSet(filter)
	wrote := false
	for _, row := range res.Rows {
		sc, _ := row[0].(string)
		if len(filterSet) > 0 && !filterSet[sc] {
			continue
		}
		_, _ = fmt.Fprintf(w, "CREATE SCHEMA IF NOT EXISTS %s;\n", QuoteIdent(sc))
		wrote = true
	}
	if wrote {
		_, _ = fmt.Fprintln(w)
	}
	return nil
}

func writeSequencesDDL(ctx context.Context, client *db.Client, w io.Writer, schemas []string) error {
	const q = `
SELECT schemaname, sequencename, start_value, min_value, max_value, increment_by, cycle, cache_size
FROM pg_catalog.pg_sequences
WHERE schemaname NOT IN ('pg_catalog', 'information_schema')
ORDER BY schemaname, sequencename`
	res, err := client.Execute(ctx, q)
	if err != nil {
		return fmt.Errorf("list sequences: %w", err)
	}
	schemaSet := toSet(schemas)
	wrote := false
	for _, row := range res.Rows {
		sc, _ := row[0].(string)
		if len(schemaSet) > 0 && !schemaSet[sc] {
			continue
		}
		name, _ := row[1].(string)
		startVal, _ := toInt64(row[2])
		minVal, _ := toInt64(row[3])
		maxVal, _ := toInt64(row[4])
		incBy, _ := toInt64(row[5])
		cycle, _ := row[6].(bool)
		cacheSize, _ := toInt64(row[7])

		cycleClause := "NO CYCLE"
		if cycle {
			cycleClause = "CYCLE"
		}
		_, _ = fmt.Fprintf(w,
			"CREATE SEQUENCE IF NOT EXISTS %s INCREMENT BY %d MINVALUE %d MAXVALUE %d START WITH %d CACHE %d %s;\n",
			QuoteQualified(sc, name), incBy, minVal, maxVal, startVal, cacheSize, cycleClause,
		)
		wrote = true
	}
	if wrote {
		_, _ = fmt.Fprintln(w)
	}
	return nil
}

func writeSequenceValues(ctx context.Context, client *db.Client, w io.Writer, schemas []string) error {
	const q = `
SELECT schemaname, sequencename, last_value
FROM pg_catalog.pg_sequences
WHERE schemaname NOT IN ('pg_catalog', 'information_schema')
  AND last_value IS NOT NULL
ORDER BY schemaname, sequencename`
	res, err := client.Execute(ctx, q)
	if err != nil {
		return fmt.Errorf("read sequence values: %w", err)
	}
	schemaSet := toSet(schemas)
	wrote := false
	for _, row := range res.Rows {
		sc, _ := row[0].(string)
		if len(schemaSet) > 0 && !schemaSet[sc] {
			continue
		}
		name, _ := row[1].(string)
		lastVal, ok := toInt64(row[2])
		if !ok {
			continue
		}
		_, _ = fmt.Fprintf(w, "SELECT pg_catalog.setval(%s, %d, true);\n", QuoteLiteral(sc+"."+name), lastVal)
		wrote = true
	}
	if wrote {
		_, _ = fmt.Fprintln(w)
	}
	return nil
}

func writeTableDDL(ctx context.Context, client *db.Client, w io.Writer, tbl tableInfo) error {
	cols, err := loadTableColumns(ctx, client, tbl.OID)
	if err != nil {
		return err
	}

	var b strings.Builder
	fmt.Fprintf(&b, "CREATE TABLE %s (\n", QuoteQualified(tbl.Schema, tbl.Name))
	for i, c := range cols {
		fmt.Fprintf(&b, "    %s %s", QuoteIdent(c.Name), c.Type)
		switch c.Identity {
		case "a":
			b.WriteString(" GENERATED ALWAYS AS IDENTITY")
		case "d":
			b.WriteString(" GENERATED BY DEFAULT AS IDENTITY")
		default:
			if c.GenExpr == "s" && c.Default != "" {
				fmt.Fprintf(&b, " GENERATED ALWAYS AS (%s) STORED", c.Default)
			} else if c.Default != "" {
				fmt.Fprintf(&b, " DEFAULT %s", c.Default)
			}
		}
		if c.NotNull && c.Identity == "" {
			b.WriteString(" NOT NULL")
		}
		if i < len(cols)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.WriteString(");\n\n")
	_, err = io.WriteString(w, b.String())
	return err
}

func loadTableColumns(ctx context.Context, client *db.Client, oid uint32) ([]colInfo, error) {
	const q = `
SELECT a.attname,
       pg_catalog.format_type(a.atttypid, a.atttypmod),
       a.attnotnull,
       COALESCE(pg_catalog.pg_get_expr(ad.adbin, ad.adrelid), ''),
       a.attidentity::text,
       a.attgenerated::text
FROM pg_catalog.pg_attribute a
LEFT JOIN pg_catalog.pg_attrdef ad ON ad.adrelid = a.attrelid AND ad.adnum = a.attnum
WHERE a.attrelid = $1
  AND a.attnum > 0
  AND NOT a.attisdropped
ORDER BY a.attnum`
	res, err := client.Execute(ctx, q, int64(oid))
	if err != nil {
		return nil, fmt.Errorf("load columns for table oid %d: %w", oid, err)
	}
	cols := make([]colInfo, 0, len(res.Rows))
	for _, r := range res.Rows {
		name, _ := r[0].(string)
		typ, _ := r[1].(string)
		nn, _ := r[2].(bool)
		def, _ := r[3].(string)
		ident, _ := r[4].(string)
		gen, _ := r[5].(string)
		cols = append(cols, colInfo{
			Name:     name,
			Type:     typ,
			NotNull:  nn,
			Default:  def,
			Identity: strings.TrimSpace(ident),
			GenExpr:  strings.TrimSpace(gen),
		})
	}
	return cols, nil
}

func writeTableData(ctx context.Context, client *db.Client, w io.Writer, tbl tableInfo, inserts bool) error {
	cols, err := loadTableColumns(ctx, client, tbl.OID)
	if err != nil {
		return err
	}
	if len(cols) == 0 {
		return nil
	}

	colNames := make([]string, 0, len(cols))
	for _, c := range cols {
		if c.GenExpr == "s" {
			continue // generated columns cannot be inserted/copied into
		}
		colNames = append(colNames, QuoteIdent(c.Name))
	}
	if len(colNames) == 0 {
		return nil
	}

	qual := QuoteQualified(tbl.Schema, tbl.Name)
	joinedCols := strings.Join(colNames, ", ")

	if !inserts {
		var buf bytes.Buffer
		copyOutSQL := fmt.Sprintf("COPY %s (%s) TO STDOUT", qual, joinedCols)
		if _, err := client.CopyTo(ctx, &buf, copyOutSQL); err != nil {
			return fmt.Errorf("copy out %s: %w", qual, err)
		}
		if buf.Len() == 0 {
			return nil
		}
		_, _ = fmt.Fprintf(w, "COPY %s (%s) FROM stdin;\n", qual, joinedCols)
		if _, err := w.Write(buf.Bytes()); err != nil {
			return err
		}
		if !bytes.HasSuffix(buf.Bytes(), []byte("\n")) {
			_, _ = fmt.Fprintln(w)
		}
		_, _ = fmt.Fprintln(w, `\.`)
		_, _ = fmt.Fprintln(w)
		return nil
	}

	selSQL := fmt.Sprintf("SELECT %s FROM %s", joinedCols, qual)
	res, err := client.Execute(ctx, selSQL)
	if err != nil {
		return fmt.Errorf("select %s: %w", qual, err)
	}
	for _, row := range res.Rows {
		vals := make([]string, len(row))
		for i, v := range row {
			vals[i] = FormatSQLLiteral(v)
		}
		_, _ = fmt.Fprintf(w, "INSERT INTO %s (%s) VALUES (%s);\n", qual, joinedCols, strings.Join(vals, ", "))
	}
	if len(res.Rows) > 0 {
		_, _ = fmt.Fprintln(w)
	}
	return nil
}

func writeTableConstraintsAndIndexes(ctx context.Context, client *db.Client, w io.Writer, tables []tableInfo) error {
	// 1. Primary keys, unique, check constraints (contype IN ('p','u','c'))
	// 2. Non-constraint indexes
	// 3. Foreign keys (contype = 'f')
	const conQ = `
SELECT conname, pg_catalog.pg_get_constraintdef(oid, true), contype::text
FROM pg_catalog.pg_constraint
WHERE conrelid = $1
  AND contype IN ('p', 'u', 'c', 'f')
ORDER BY CASE contype WHEN 'p' THEN 1 WHEN 'u' THEN 2 WHEN 'c' THEN 3 ELSE 4 END, conname`

	var fks []string
	for _, tbl := range tables {
		qual := QuoteQualified(tbl.Schema, tbl.Name)
		res, err := client.Execute(ctx, conQ, int64(tbl.OID))
		if err != nil {
			return fmt.Errorf("list constraints for %s: %w", qual, err)
		}
		for _, r := range res.Rows {
			name, _ := r[0].(string)
			def, _ := r[1].(string)
			ct, _ := r[2].(string)
			stmt := fmt.Sprintf("ALTER TABLE ONLY %s ADD CONSTRAINT %s %s;\n", qual, QuoteIdent(name), def)
			if ct == "f" {
				fks = append(fks, stmt)
			} else {
				_, _ = io.WriteString(w, stmt)
			}
		}

		const idxQ = `
SELECT pg_catalog.pg_get_indexdef(i.indexrelid)
FROM pg_catalog.pg_index i
LEFT JOIN pg_catalog.pg_constraint c ON c.conindid = i.indexrelid AND c.contype IN ('p', 'u', 'x')
WHERE i.indrelid = $1
  AND c.oid IS NULL
ORDER BY i.indexrelid`
		idxRes, err := client.Execute(ctx, idxQ, int64(tbl.OID))
		if err != nil {
			return fmt.Errorf("list indexes for %s: %w", qual, err)
		}
		for _, r := range idxRes.Rows {
			def, _ := r[0].(string)
			_, _ = fmt.Fprintf(w, "%s;\n", def)
		}
	}

	for _, fk := range fks {
		_, _ = io.WriteString(w, fk)
	}
	if len(fks) > 0 || len(tables) > 0 {
		_, _ = fmt.Fprintln(w)
	}
	return nil
}

func writeViews(ctx context.Context, client *db.Client, w io.Writer, schemas []string) error {
	const q = `
SELECT n.nspname, c.relname, pg_catalog.pg_get_viewdef(c.oid, true)
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind = 'v'
  AND n.nspname NOT IN ('pg_catalog', 'information_schema')
ORDER BY c.oid`
	res, err := client.Execute(ctx, q)
	if err != nil {
		return fmt.Errorf("list views: %w", err)
	}
	schemaSet := toSet(schemas)
	wrote := false
	for _, r := range res.Rows {
		sc, _ := r[0].(string)
		if len(schemaSet) > 0 && !schemaSet[sc] {
			continue
		}
		name, _ := r[1].(string)
		def, _ := r[2].(string)
		_, _ = fmt.Fprintf(w, "CREATE OR REPLACE VIEW %s AS\n%s;\n\n", QuoteQualified(sc, name), strings.TrimRight(def, "; \n"))
		wrote = true
	}
	if wrote {
		_, _ = fmt.Fprintln(w)
	}
	return nil
}

func writeFunctions(ctx context.Context, client *db.Client, w io.Writer, schemas []string) error {
	const q = `
SELECT n.nspname, pg_catalog.pg_get_functiondef(p.oid)
FROM pg_catalog.pg_proc p
JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
WHERE n.nspname NOT IN ('pg_catalog', 'information_schema')
  AND p.prokind IN ('f', 'p')
  AND NOT EXISTS (
    SELECT 1 FROM pg_catalog.pg_depend d
    WHERE d.objid = p.oid AND d.deptype = 'e'
  )
ORDER BY p.oid`
	res, err := client.Execute(ctx, q)
	if err != nil {
		return fmt.Errorf("list functions: %w", err)
	}
	schemaSet := toSet(schemas)
	wrote := false
	for _, r := range res.Rows {
		sc, _ := r[0].(string)
		if len(schemaSet) > 0 && !schemaSet[sc] {
			continue
		}
		def, _ := r[1].(string)
		_, _ = fmt.Fprintf(w, "%s;\n\n", strings.TrimRight(def, "; \n"))
		wrote = true
	}
	if wrote {
		_, _ = fmt.Fprintln(w)
	}
	return nil
}

func writeTriggers(ctx context.Context, client *db.Client, w io.Writer, tables []tableInfo) error {
	const q = `
SELECT pg_catalog.pg_get_triggerdef(t.oid, true)
FROM pg_catalog.pg_trigger t
WHERE t.tgrelid = $1
  AND NOT t.tgisinternal
ORDER BY t.tgname`
	wrote := false
	for _, tbl := range tables {
		res, err := client.Execute(ctx, q, int64(tbl.OID))
		if err != nil {
			return fmt.Errorf("list triggers for %s.%s: %w", tbl.Schema, tbl.Name, err)
		}
		for _, r := range res.Rows {
			def, _ := r[0].(string)
			_, _ = fmt.Fprintf(w, "%s;\n", def)
			wrote = true
		}
	}
	if wrote {
		_, _ = fmt.Fprintln(w)
	}
	return nil
}

func writeRoles(ctx context.Context, client *db.Client, w io.Writer) error {
	const q = `
SELECT rolname, rolsuper, rolinherit, rolcreaterole, rolcreatedb, rolcanlogin, rolreplication, rolbypassrls, rolconnlimit
FROM pg_catalog.pg_roles
WHERE rolname !~ '^pg_'
ORDER BY rolname`
	res, err := client.Execute(ctx, q)
	if err != nil {
		return fmt.Errorf("list roles: %w", err)
	}

	// Best-effort password hashes if caller can read pg_authid.
	passwords := map[string]string{}
	if pwRes, pwErr := client.Execute(ctx, "SELECT rolname, COALESCE(rolpassword, '') FROM pg_catalog.pg_authid WHERE rolname !~ '^pg_'"); pwErr == nil {
		for _, r := range pwRes.Rows {
			name, _ := r[0].(string)
			pw, _ := r[1].(string)
			if pw != "" {
				passwords[name] = pw
			}
		}
	}

	_, _ = fmt.Fprintln(w, "-- Roles")
	for _, r := range res.Rows {
		name, _ := r[0].(string)
		isSuper, _ := r[1].(bool)
		inherit, _ := r[2].(bool)
		createRole, _ := r[3].(bool)
		createDB, _ := r[4].(bool)
		canLogin, _ := r[5].(bool)
		repl, _ := r[6].(bool)
		bypassRLS, _ := r[7].(bool)
		connLimit, _ := toInt64(r[8])

		opts := []string{
			boolKW(isSuper, "SUPERUSER", "NOSUPERUSER"),
			boolKW(inherit, "INHERIT", "NOINHERIT"),
			boolKW(createRole, "CREATEROLE", "NOCREATEROLE"),
			boolKW(createDB, "CREATEDB", "NOCREATEDB"),
			boolKW(canLogin, "LOGIN", "NOLOGIN"),
			boolKW(repl, "REPLICATION", "NOREPLICATION"),
			boolKW(bypassRLS, "BYPASSRLS", "NOBYPASSRLS"),
		}
		if connLimit >= 0 {
			opts = append(opts, fmt.Sprintf("CONNECTION LIMIT %d", connLimit))
		}
		if pw, ok := passwords[name]; ok {
			opts = append(opts, fmt.Sprintf("PASSWORD %s", QuoteLiteral(pw)))
		}

		optStr := strings.Join(opts, " ")
		_, _ = fmt.Fprintf(w,
			"DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = %s) THEN CREATE ROLE %s %s; END IF; END $$;\n",
			QuoteLiteral(name), QuoteIdent(name), optStr,
		)
	}

	const memQ = `
SELECT r.rolname AS role_name, m.rolname AS member_name, am.admin_option
FROM pg_catalog.pg_auth_members am
JOIN pg_catalog.pg_roles r ON r.oid = am.roleid
JOIN pg_catalog.pg_roles m ON m.oid = am.member
WHERE r.rolname !~ '^pg_' AND m.rolname !~ '^pg_'
ORDER BY r.rolname, m.rolname`
	if memRes, memErr := client.Execute(ctx, memQ); memErr == nil {
		for _, r := range memRes.Rows {
			roleName, _ := r[0].(string)
			memberName, _ := r[1].(string)
			adminOpt, _ := r[2].(bool)
			clause := fmt.Sprintf("GRANT %s TO %s", QuoteIdent(roleName), QuoteIdent(memberName))
			if adminOpt {
				clause += " WITH ADMIN OPTION"
			}
			_, _ = fmt.Fprintf(w, "%s;\n", clause)
		}
	}
	_, _ = fmt.Fprintln(w)
	return nil
}

func listClusterDatabases(ctx context.Context, client *db.Client) ([]string, error) {
	const q = `
SELECT datname
FROM pg_catalog.pg_database
WHERE datistemplate = false
  AND datallowconn = true
ORDER BY CASE WHEN datname = 'postgres' THEN 0 ELSE 1 END, datname`
	res, err := client.Execute(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list databases: %w", err)
	}
	dbs := make([]string, 0, len(res.Rows))
	for _, r := range res.Rows {
		if name, ok := r[0].(string); ok {
			dbs = append(dbs, name)
		}
	}
	return dbs, nil
}

func writeCreateDatabases(ctx context.Context, client *db.Client, w io.Writer, dbs []string, clean, ifExists bool) error {
	const q = `
SELECT d.datname,
       pg_catalog.pg_get_userbyid(d.datdba),
       pg_catalog.pg_encoding_to_char(d.encoding),
       d.datcollate,
       d.datctype
FROM pg_catalog.pg_database d
WHERE d.datistemplate = false
  AND d.datname <> 'postgres'
ORDER BY d.datname`
	res, err := client.Execute(ctx, q)
	if err != nil {
		return fmt.Errorf("list database definitions: %w", err)
	}
	_ = dbs

	_, _ = fmt.Fprintln(w, "-- Databases")
	ie := ""
	if ifExists {
		ie = "IF EXISTS "
	}
	for _, r := range res.Rows {
		name, _ := r[0].(string)
		owner, _ := r[1].(string)
		enc, _ := r[2].(string)
		collate, _ := r[3].(string)
		ctype, _ := r[4].(string)
		if clean {
			_, _ = fmt.Fprintf(w, "DROP DATABASE %s%s;\n", ie, QuoteIdent(name))
		}
		_, _ = fmt.Fprintf(w,
			"CREATE DATABASE %s WITH TEMPLATE = template0 OWNER = %s ENCODING = %s LC_COLLATE = %s LC_CTYPE = %s;\n",
			QuoteIdent(name), QuoteIdent(owner), QuoteLiteral(enc), QuoteLiteral(collate), QuoteLiteral(ctype),
		)
	}
	_, _ = fmt.Fprintln(w)
	return nil
}

// QuoteIdent quotes a PostgreSQL identifier safely.
func QuoteIdent(ident string) string {
	return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
}

// QuoteQualified quotes schema.name safely.
func QuoteQualified(schema, name string) string {
	return QuoteIdent(schema) + "." + QuoteIdent(name)
}

// QuoteLiteral quotes a PostgreSQL string literal safely.
func QuoteLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// FormatSQLLiteral renders a Go value returned by db.Client into a SQL literal.
func FormatSQLLiteral(v any) string {
	switch val := v.(type) {
	case nil:
		return "NULL"
	case bool:
		if val {
			return "true"
		}
		return "false"
	case int:
		return strconv.Itoa(val)
	case int32:
		return strconv.FormatInt(int64(val), 10)
	case int64:
		return strconv.FormatInt(val, 10)
	case float32:
		return strconv.FormatFloat(float64(val), 'g', -1, 32)
	case float64:
		return strconv.FormatFloat(val, 'g', -1, 64)
	case []byte:
		return "'\\x" + hex.EncodeToString(val) + "'"
	default:
		return QuoteLiteral(fmt.Sprintf("%v", val))
	}
}

func boolKW(b bool, t, f string) string {
	if b {
		return t
	}
	return f
}

func toSet(items []string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, it := range items {
		if s := strings.TrimSpace(it); s != "" {
			m[s] = true
		}
	}
	return m
}

func normalizeTableFilters(filters []string) (map[string]bool, error) {
	m := make(map[string]bool, len(filters))
	for _, f := range filters {
		sc, t, err := inspect.ParseTableName(f)
		if err != nil {
			return nil, err
		}
		m[sc+"."+t] = true
	}
	return m, nil
}

func toInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int32:
		return int64(n), true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	default:
		return 0, false
	}
}
