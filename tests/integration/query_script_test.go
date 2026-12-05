//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegration_CRUD_DDL_DML_AndFormats(t *testing.T) {
	c := startPostgresContainer(t, false)
	bin := buildTestBinary(t)

	runCLI := func(stdin string, extraArgs ...string) (string, error) {
		args := []string{
			"-H", c.host,
			"-p", fmt.Sprintf("%d", c.port),
			"-d", pgDB,
			"-U", pgUser,
			"-W", pgPass,
			"--sslmode", "disable",
		}
		args = append(args, extraArgs...)
		cmd := exec.Command(bin, args...)
		if stdin != "" {
			cmd.Stdin = strings.NewReader(stdin)
		}
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		if err != nil {
			return stdout.String() + stderr.String(), err
		}
		return stdout.String(), nil
	}

	// 1. DDL: CREATE TABLE
	out, err := runCLI("", "-c", "CREATE TABLE users (id SERIAL PRIMARY KEY, name TEXT NOT NULL, role TEXT);")
	require.NoError(t, err, out)
	assert.Contains(t, out, "CREATE TABLE")

	// 2. DML: INSERT via stdin
	out, err = runCLI("INSERT INTO users (name, role) VALUES ('alice', 'admin'), ('bob', NULL);")
	require.NoError(t, err, out)
	assert.Contains(t, out, "INSERT")
	assert.Contains(t, out, "rows affected: 2")

	// 3. SELECT in table format
	out, err = runCLI("", "-c", "SELECT id, name, role FROM users ORDER BY id;")
	require.NoError(t, err, out)
	assert.Contains(t, out, "alice")
	assert.Contains(t, out, "admin")
	assert.Contains(t, out, "NULL")
	assert.Contains(t, out, "(2 rows")

	// 4. SELECT in CSV format
	out, err = runCLI("", "-c", "SELECT name, role FROM users ORDER BY id;", "--format", "csv")
	require.NoError(t, err, out)
	assert.Equal(t, "name,role\nalice,admin\nbob,NULL\n", out)

	// 5. Execute from SQL file (-f)
	sqlFile := filepath.Join(t.TempDir(), "update.sql")
	require.NoError(t, os.WriteFile(sqlFile, []byte("UPDATE users SET role = 'viewer' WHERE name = 'bob';"), 0o644))
	out, err = runCLI("", "-f", sqlFile)
	require.NoError(t, err, out)
	assert.Contains(t, out, "UPDATE 1")

	// 6. Interactive REPL mode (-i)
	replInput := "SELECT role FROM users WHERE name = 'bob';\n\\q\n"
	out, err = runCLI(replInput, "-i")
	require.NoError(t, err, out)
	assert.Contains(t, out, "viewer")

	// 7. Invalid SQL returns error exit code
	out, err = runCLI("", "-c", "SELECT * FROM nonexistent_table;")
	require.Error(t, err)
	assert.Contains(t, out, "nonexistent_table")

	// 8. DROP TABLE
	out, err = runCLI("", "-c", "DROP TABLE users;")
	require.NoError(t, err, out)
	assert.Contains(t, out, "DROP TABLE")
}

func TestIntegration_SQLFileMultiStatement(t *testing.T) {
	c := startPostgresContainer(t, false)
	bin := buildTestBinary(t)

	sqlFile := filepath.Join(t.TempDir(), "schema.sql")
	script := `-- schema setup with comment; containing a semicolon
CREATE TABLE items (
  id serial PRIMARY KEY,
  name text NOT NULL,
  note text
);

INSERT INTO items (name, note) VALUES ('one', 'a;b'), ('two', NULL);

CREATE OR REPLACE FUNCTION bump(v int) RETURNS int AS $$
BEGIN
  RETURN v + 1;
END;
$$ LANGUAGE plpgsql;

/* final check */
SELECT bump(41) AS answer;
`
	require.NoError(t, os.WriteFile(sqlFile, []byte(script), 0o644))

	cmd := exec.Command(bin,
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-d", pgDB,
		"-U", pgUser,
		"-W", pgPass,
		"--sslmode", "disable",
		"-f", sqlFile,
		"--format", "csv",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "output: %s", string(out))
	assert.Contains(t, string(out), "CREATE TABLE")
	assert.Contains(t, string(out), "INSERT")
	assert.Contains(t, string(out), "CREATE FUNCTION")
	assert.Contains(t, string(out), "42") // bump(41)

	// The function must have been created and the rows inserted.
	verify := exec.Command(bin,
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-d", pgDB,
		"-U", pgUser,
		"-W", pgPass,
		"--sslmode", "disable",
		"-c", "SELECT count(*) FROM items;",
		"--format", "csv",
	)
	out, err = verify.CombinedOutput()
	require.NoError(t, err, "output: %s", string(out))
	assert.Contains(t, string(out), "2")
}

func TestIntegration_MultiStatementInQueryFlag(t *testing.T) {
	c := startPostgresContainer(t, false)
	bin := buildTestBinary(t)

	cmd := exec.Command(bin,
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-d", pgDB,
		"-U", pgUser,
		"-W", pgPass,
		"--sslmode", "disable",
		"-c", "CREATE TABLE tmulti (v int); INSERT INTO tmulti VALUES (7); SELECT sum(v) AS s FROM tmulti;",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "output: %s", string(out))
	assert.Contains(t, string(out), "CREATE TABLE")
	assert.Contains(t, string(out), "INSERT")
	assert.Contains(t, string(out), "7")
}

func TestIntegration_MissingSQLFileFailsFast(t *testing.T) {
	bin := buildTestBinary(t)

	// No DB reachable here: the missing file must be reported before connecting.
	cmd := exec.Command(bin,
		"-H", "127.0.0.1",
		"-p", "1",
		"-d", pgDB,
		"-U", pgUser,
		"-W", pgPass,
		"--sslmode", "disable",
		"-f", filepath.Join(t.TempDir(), "nope.sql"),
	)
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "expected file error, got: %s", string(out))
	assert.Contains(t, string(out), "read SQL file")
}

func TestIntegration_SQLFileStopsOnError(t *testing.T) {
	c := startPostgresContainer(t, false)
	bin := buildTestBinary(t)

	sqlFile := filepath.Join(t.TempDir(), "partial_fail.sql")
	script := `
CREATE TABLE t_fail (id int);
INSERT INTO t_fail VALUES (1);
SELECT * FROM nonexistent_table_xyz;
INSERT INTO t_fail VALUES (2);
`
	require.NoError(t, os.WriteFile(sqlFile, []byte(script), 0o600))

	cmd := exec.Command(bin,
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-d", pgDB,
		"-U", pgUser,
		"-W", pgPass,
		"--sslmode", "disable",
		"-f", sqlFile,
	)
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "expected failure at statement 3, got: %s", string(out))
	assert.Contains(t, string(out), "statement 3 of 4 failed")

	// Statements 1..2 committed, statement 4 must NOT have executed.
	checkOut, err := exec.Command(bin,
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-d", pgDB,
		"-U", pgUser,
		"-W", pgPass,
		"--sslmode", "disable",
		"--format", "json",
		"-c", "SELECT count(*) AS cnt FROM t_fail;",
	).CombinedOutput()
	require.NoError(t, err, "check query failed: %s", string(checkOut))

	var parsed struct {
		Rows []map[string]any `json:"rows"`
	}
	require.NoError(t, json.Unmarshal(checkOut, &parsed))
	require.Len(t, parsed.Rows, 1)
	assert.Equal(t, float64(1), parsed.Rows[0]["cnt"])
}

func TestIntegration_SQLFileCommentsOnlyFails(t *testing.T) {
	c := startPostgresContainer(t, false)
	bin := buildTestBinary(t)

	sqlFile := filepath.Join(t.TempDir(), "comments.sql")
	require.NoError(t, os.WriteFile(sqlFile, []byte("-- comment only\n/* block */\n"), 0o600))

	cmd := exec.Command(bin,
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-d", pgDB,
		"-U", pgUser,
		"-W", pgPass,
		"--sslmode", "disable",
		"-f", sqlFile,
	)
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "expected no executable statements error, got: %s", string(out))
	assert.Contains(t, string(out), "no executable statements")
}

func TestIntegration_QueryTimeout(t *testing.T) {
	c := startPostgresContainer(t, false)
	bin := buildTestBinary(t)

	cmd := exec.Command(bin,
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-d", pgDB,
		"-U", pgUser,
		"-W", pgPass,
		"--sslmode", "disable",
		"--query-timeout", "200ms",
		"-c", "SELECT pg_sleep(5);",
	)
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "expected query timeout error, got: %s", string(out))
	assert.Contains(t, strings.ToLower(string(out)), "deadline exceeded")
}
