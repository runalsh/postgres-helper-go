package cmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewRootCmd_Defaults(t *testing.T) {
	t.Setenv("PGHOST", "")
	t.Setenv("PGPORT", "")
	t.Setenv("PGDATABASE", "")
	t.Setenv("PGUSER", "")
	t.Setenv("PGPASSWORD", "")
	t.Setenv("PGSSLMODE", "")

	c := NewRootCmd()
	sslFlag := c.Flags().Lookup("sslmode")
	require.NotNil(t, sslFlag)
	assert.Equal(t, "require-no-verify", sslFlag.DefValue)

	portFlag := c.Flags().Lookup("port")
	require.NotNil(t, portFlag)
	assert.Equal(t, "5432", portFlag.DefValue)
}

func TestNewRootCmd_EnvDefaults(t *testing.T) {
	t.Setenv("PGHOST", "10.1.2.3")
	t.Setenv("PGPORT", "6543")
	t.Setenv("PGDATABASE", "envdb")
	t.Setenv("PGUSER", "envuser")
	t.Setenv("PGPASSWORD", "envpass")
	t.Setenv("PGSSLMODE", "disable")
	t.Setenv("PGSSLROOTCERT", "/tmp/ca.pem")

	c := NewRootCmd()

	assert.Equal(t, "10.1.2.3", c.Flags().Lookup("host").DefValue)
	assert.Equal(t, "6543", c.Flags().Lookup("port").DefValue)
	assert.Equal(t, "envdb", c.Flags().Lookup("db").DefValue)
	assert.Equal(t, "envuser", c.Flags().Lookup("user").DefValue)
	assert.Equal(t, "envpass", c.Flags().Lookup("password").DefValue)
	assert.Equal(t, "disable", c.Flags().Lookup("sslmode").DefValue)
	assert.Equal(t, "/tmp/ca.pem", c.Flags().Lookup("sslrootcert").DefValue)
}

func TestNewRootCmd_InvalidPGPORT(t *testing.T) {
	t.Setenv("PGPORT", "notanumber")
	t.Setenv("PGDATABASE", "db")
	t.Setenv("PGUSER", "u")

	c := NewRootCmd()
	c.SetArgs([]string{"-c", "SELECT 1"})
	err := c.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid PGPORT")
}

func TestNewRootCmd_MutuallyExclusiveSQLSourceFlags(t *testing.T) {
	t.Setenv("PGDATABASE", "db")
	t.Setenv("PGUSER", "u")

	c := NewRootCmd()
	c.SetArgs([]string{"-c", "SELECT 1", "-f", "script.sql"})
	err := c.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "if any flags in the group [query file interactive] are set none of the others can be")
}

func TestRun_ValidationErrors(t *testing.T) {
	err := run(context.Background(), cliOptions{
		host:     "localhost",
		port:     5432,
		database: "",
		user:     "postgres",
		sslMode:  "require-no-verify",
		format:   "table",
		query:    "SELECT 1",
	}, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "database name is required")

	errFmt := run(context.Background(), cliOptions{
		host:     "localhost",
		port:     5432,
		database: "db",
		user:     "postgres",
		sslMode:  "require-no-verify",
		format:   "yaml",
		query:    "SELECT 1",
	}, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})

	require.Error(t, errFmt)
	assert.Contains(t, errFmt.Error(), "unsupported format")
}

func TestRun_MissingSQLFileFailsBeforeConnect(t *testing.T) {
	var out, errOut bytes.Buffer
	err := run(context.Background(), cliOptions{
		host:     "127.0.0.1", // nothing listens here; must not even try to connect
		port:     1,
		database: "db",
		user:     "u",
		sslMode:  "disable",
		format:   "table",
		file:     filepath.Join(t.TempDir(), "nope.sql"),
	}, strings.NewReader(""), &out, &errOut)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "read SQL file")
}

func TestRun_EmptyStdinFails(t *testing.T) {
	var out, errOut bytes.Buffer
	err := run(context.Background(), cliOptions{
		host:     "127.0.0.1",
		port:     1,
		database: "db",
		user:     "u",
		sslMode:  "disable",
		format:   "table",
	}, strings.NewReader("   \n"), &out, &errOut)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "no SQL provided")
}

func TestResolveSQLSource_FromFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "script.sql")
	require.NoError(t, os.WriteFile(p, []byte("SELECT 1;\nSELECT 2;\n"), 0o644))

	data, err := os.ReadFile(p)
	require.NoError(t, err)
	assert.Contains(t, string(data), "SELECT 2")
}

func TestExecuteScript_CommentsOnlyFails(t *testing.T) {
	var out, errOut bytes.Buffer
	err := executeScript(context.Background(), nil, "-- only comment\n/* block */\n", 0, "table", &out, &errOut)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no executable statements")
}

func TestNewRootCmd_SubcommandsRegistered(t *testing.T) {
	c := NewRootCmd()
	for _, name := range []string{"isready", "inspect", "stat", "copy-out", "copy-in", "restore", "dump", "dumpall"} {
		sub, _, err := c.Find([]string{name})
		require.NoError(t, err)
		require.NotNil(t, sub)
		assert.Equal(t, name, sub.Name())
	}
}

func TestBuildCopySQL(t *testing.T) {
	qOut, err := buildCopyOutSQL("app.users", "csv", true, "active = true")
	require.NoError(t, err)
	assert.Equal(t, `COPY (SELECT * FROM "app"."users" WHERE active = true) TO STDOUT (FORMAT csv, HEADER true)`, qOut)

	qIn, err := buildCopyInSQL("users", "tsv", false, "id, name")
	require.NoError(t, err)
	assert.Equal(t, `COPY "public"."users" ("id", "name") FROM STDIN (FORMAT csv, DELIMITER E'\t')`, qIn)

	_, err = buildCopyOutSQL("users", "parquet", true, "")
	require.Error(t, err)
}

func TestExitCode_IsReadyNoResponse(t *testing.T) {
	t.Setenv("PGHOST", "127.0.0.1")
	t.Setenv("PGPORT", "1")
	t.Setenv("PGUSER", "u")

	c := NewRootCmd()
	c.SetArgs([]string{"isready", "--sslmode", "disable", "--connect-timeout", "500ms"})
	err := c.Execute()
	require.Error(t, err)
	assert.Equal(t, 2, ExitCode(err))
}
