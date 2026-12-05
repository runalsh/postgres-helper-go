//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestIntegration_CopyOut_CopyIn(t *testing.T) {
	c := startPostgresContainer(t, false)
	bin := buildTestBinary(t)
	baseArgs := []string{
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-d", pgDB,
		"-U", pgUser,
		"-W", pgPass,
		"--sslmode", "disable",
	}

	out, err := exec.Command(bin, append(append([]string{}, baseArgs...),
		"-c", "CREATE TABLE src_t (id int, name text); CREATE TABLE dst_t (id int, name text); INSERT INTO src_t VALUES (1, 'alice'), (2, 'bob'), (3, 'carol');",
	)...).CombinedOutput()
	require.NoError(t, err, "setup failed: %s", string(out))

	csvFile := filepath.Join(t.TempDir(), "export.csv")
	out, err = exec.Command(bin, append(append([]string{"copy-out"}, baseArgs...), "-t", "src_t", "--where", "id >= 2", "-f", csvFile)...).CombinedOutput()
	require.NoError(t, err, "copy-out failed: %s", string(out))
	assert.Contains(t, string(out), "COPY OUT completed (2 rows)")

	out, err = exec.Command(bin, append(append([]string{"copy-in"}, baseArgs...), "-t", "dst_t", "-f", csvFile)...).CombinedOutput()
	require.NoError(t, err, "copy-in failed: %s", string(out))
	assert.Contains(t, string(out), "COPY IN completed (2 rows)")

	out, err = exec.Command(bin, append(append([]string{}, baseArgs...), "--format", "json", "-c", "SELECT count(*) AS cnt FROM dst_t;")...).CombinedOutput()
	require.NoError(t, err, "verify failed: %s", string(out))
	var parsed struct {
		Rows []map[string]any `json:"rows"`
	}
	require.NoError(t, json.Unmarshal(out, &parsed))
	assert.Equal(t, float64(2), parsed.Rows[0]["cnt"])
}

func TestIntegration_Restore_RealPgDump(t *testing.T) {
	c := startPostgresContainer(t, false)
	bin := buildTestBinary(t)
	baseArgs := []string{
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-U", pgUser,
		"-W", pgPass,
		"--sslmode", "disable",
	}

	// Populate source DB.
	out, err := exec.Command(bin, append(append([]string{}, baseArgs...),
		"-d", pgDB,
		"-c", "CREATE TABLE widgets (id serial PRIMARY KEY, title text NOT NULL); INSERT INTO widgets(title) VALUES ('w1'), ('w2'); CREATE DATABASE restored_db;",
	)...).CombinedOutput()
	require.NoError(t, err, "setup failed: %s", string(out))

	// Generate a real pg_dump plain-SQL file (with COPY FROM stdin) from the Postgres container itself.
	dumpOut, err := exec.Command("docker", "exec", c.id, "pg_dump", "-U", pgUser, "-d", pgDB).CombinedOutput()
	require.NoError(t, err, "pg_dump inside container failed: %s", string(dumpOut))

	dumpFile := filepath.Join(t.TempDir(), "real_pg_dump.sql")
	require.NoError(t, os.WriteFile(dumpFile, dumpOut, 0o600))

	// Restore into fresh restored_db using our restore subcommand.
	out, err = exec.Command(bin, append(append([]string{"restore"}, baseArgs...), "-d", "restored_db", "--single-transaction", "-f", dumpFile)...).CombinedOutput()
	require.NoError(t, err, "restore failed: %s", string(out))
	assert.Contains(t, string(out), "Restore completed")

	// Verify restored data.
	out, err = exec.Command(bin, append(append([]string{}, baseArgs...), "-d", "restored_db", "--format", "json", "-c", "SELECT count(*) AS cnt FROM widgets;")...).CombinedOutput()
	require.NoError(t, err, "verify failed: %s", string(out))
	var parsed struct {
		Rows []map[string]any `json:"rows"`
	}
	require.NoError(t, json.Unmarshal(out, &parsed))
	assert.Equal(t, float64(2), parsed.Rows[0]["cnt"])
}

func TestIntegration_DumpAndRestore_RoundTrip(t *testing.T) {
	c := startPostgresContainer(t, false)
	bin := buildTestBinary(t)
	baseArgs := []string{
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-U", pgUser,
		"-W", pgPass,
		"--sslmode", "disable",
	}

	setupSQL := `
CREATE SCHEMA app;
CREATE TABLE app.users (
  id serial PRIMARY KEY,
  name text NOT NULL
);
CREATE TABLE app.orders (
  id serial PRIMARY KEY,
  user_id int NOT NULL REFERENCES app.users(id),
  note text
);
CREATE INDEX idx_orders_user ON app.orders(user_id);
INSERT INTO app.users(name) VALUES ('alice'), ('bob''s');
INSERT INTO app.orders(user_id, note) VALUES (1, 'first;item'), (2, NULL);
CREATE VIEW app.order_summary AS SELECT u.name, o.note FROM app.orders o JOIN app.users u ON u.id = o.user_id;
CREATE OR REPLACE FUNCTION app.bump(v int) RETURNS int AS $$
BEGIN
  RETURN v + 1;
END;
$$ LANGUAGE plpgsql;
CREATE DATABASE clone_db;
`
	out, err := exec.Command(bin, append(append([]string{}, baseArgs...), "-d", pgDB, "-c", setupSQL)...).CombinedOutput()
	require.NoError(t, err, "setup failed: %s", string(out))

	// Dump with COPY (default)
	dumpFile := filepath.Join(t.TempDir(), "dump.sql")
	out, err = exec.Command(bin, append(append([]string{"dump"}, baseArgs...), "-d", pgDB, "-f", dumpFile)...).CombinedOutput()
	require.NoError(t, err, "dump failed: %s", string(out))

	// Restore into clone_db
	out, err = exec.Command(bin, append(append([]string{"restore"}, baseArgs...), "-d", "clone_db", "--single-transaction", "-f", dumpFile)...).CombinedOutput()
	require.NoError(t, err, "restore failed: %s", string(out))

	// Verify view, function, sequence continuity in clone_db
	out, err = exec.Command(bin, append(append([]string{}, baseArgs...), "-d", "clone_db", "--format", "json",
		"-c", "SELECT count(*) AS cnt, app.bump(41) AS bumped FROM app.order_summary;",
	)...).CombinedOutput()
	require.NoError(t, err, "verify failed: %s", string(out))
	var parsed struct {
		Rows []map[string]any `json:"rows"`
	}
	require.NoError(t, json.Unmarshal(out, &parsed))
	assert.Equal(t, float64(2), parsed.Rows[0]["cnt"])
	assert.Equal(t, float64(42), parsed.Rows[0]["bumped"])

	// Sequence must advance past 2 without colliding with id=1,2
	out, err = exec.Command(bin, append(append([]string{}, baseArgs...), "-d", "clone_db",
		"-c", "INSERT INTO app.users(name) VALUES ('charlie') RETURNING id;",
	)...).CombinedOutput()
	require.NoError(t, err, "sequence insert failed: %s", string(out))
	assert.Contains(t, string(out), "3")

	// Also verify --inserts mode generates INSERT statements
	insertsDump := filepath.Join(t.TempDir(), "inserts.sql")
	out, err = exec.Command(bin, append(append([]string{"dump"}, baseArgs...), "-d", pgDB, "--inserts", "-t", "app.users", "-f", insertsDump)...).CombinedOutput()
	require.NoError(t, err, "dump --inserts failed: %s", string(out))
	raw, err := os.ReadFile(insertsDump)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `INSERT INTO "app"."users"`)
}

func TestIntegration_DumpAll(t *testing.T) {
	c := startPostgresContainer(t, false)
	bin := buildTestBinary(t)
	baseArgs := []string{
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-U", pgUser,
		"-W", pgPass,
		"--sslmode", "disable",
	}

	out, err := exec.Command(bin, append(append([]string{}, baseArgs...),
		"-d", pgDB,
		"-c", "CREATE ROLE app_ro LOGIN; CREATE DATABASE extra_db; CREATE TABLE t_global (v text); INSERT INTO t_global VALUES ('hello');",
	)...).CombinedOutput()
	require.NoError(t, err, "setup failed: %s", string(out))

	// --globals-only
	globalsFile := filepath.Join(t.TempDir(), "globals.sql")
	out, err = exec.Command(bin, append(append([]string{"dumpall"}, baseArgs...), "--globals-only", "-f", globalsFile)...).CombinedOutput()
	require.NoError(t, err, "dumpall --globals-only failed: %s", string(out))
	gBytes, err := os.ReadFile(globalsFile)
	require.NoError(t, err)
	assert.Contains(t, string(gBytes), `CREATE ROLE "app_ro"`)
	assert.Contains(t, string(gBytes), `CREATE DATABASE "extra_db"`)

	// Full cluster dump
	clusterFile := filepath.Join(t.TempDir(), "cluster.sql")
	out, err = exec.Command(bin, append(append([]string{"dumpall"}, baseArgs...), "-f", clusterFile)...).CombinedOutput()
	require.NoError(t, err, "dumpall failed: %s", string(out))
	cBytes, err := os.ReadFile(clusterFile)
	require.NoError(t, err)
	assert.Contains(t, string(cBytes), `\connect "extra_db"`)
	assert.Contains(t, string(cBytes), "t_global")
}
