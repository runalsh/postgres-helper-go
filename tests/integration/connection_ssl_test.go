//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"os"
	"os/exec"
	"testing"
)

func TestIntegration_SSLRequireNoVerify(t *testing.T) {
	c := startPostgresContainer(t, true)
	bin := buildTestBinary(t)

	// Default sslmode is require-no-verify, should connect to self-signed SSL Postgres without failing cert verification
	cmd := exec.Command(bin,
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-d", pgDB,
		"-U", pgUser,
		"-W", pgPass,
		"-c", "SELECT current_database() AS db, 1+1 AS sum;",
		"--format", "json",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "command output: %s", string(out))

	var parsed struct {
		Columns []string         `json:"columns"`
		Rows    []map[string]any `json:"rows"`
	}
	require.NoError(t, json.Unmarshal(out, &parsed))
	require.Len(t, parsed.Rows, 1)
	assert.Equal(t, pgDB, parsed.Rows[0]["db"])
	assert.Equal(t, float64(2), parsed.Rows[0]["sum"])
}

func TestIntegration_SSLVerifyFullFailsOnSelfSigned(t *testing.T) {
	c := startPostgresContainer(t, true)
	bin := buildTestBinary(t)

	cmd := exec.Command(bin,
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-d", pgDB,
		"-U", pgUser,
		"-W", pgPass,
		"--sslmode", "verify-full",
		"-c", "SELECT 1;",
	)
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "expected verify-full to fail on self-signed cert, got: %s", string(out))
}

func TestIntegration_SSLDisableAgainstNonSSL(t *testing.T) {
	c := startPostgresContainer(t, false)
	bin := buildTestBinary(t)

	cmd := exec.Command(bin,
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-d", pgDB,
		"-U", pgUser,
		"-W", pgPass,
		"--sslmode", "disable",
		"-c", "SELECT 1;",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "output: %s", string(out))
}

func TestIntegration_DefaultSSLRequireFailsAgainstNonSSLServer(t *testing.T) {
	c := startPostgresContainer(t, false)
	bin := buildTestBinary(t)

	// No --sslmode flag: default is require-no-verify, which must fail if server has no TLS.
	cmd := exec.Command(bin,
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-d", pgDB,
		"-U", pgUser,
		"-W", pgPass,
		"-c", "SELECT 1;",
	)
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "expected TLS failure against non-SSL server, got: %s", string(out))
}

func TestIntegration_BadPasswordFails(t *testing.T) {
	c := startPostgresContainer(t, false)
	bin := buildTestBinary(t)

	cmd := exec.Command(bin,
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-d", pgDB,
		"-U", pgUser,
		"-W", "wrongpassword",
		"--sslmode", "disable",
		"-c", "SELECT 1;",
	)
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "expected auth failure, got: %s", string(out))
}

func TestIntegration_ConnectionRefused(t *testing.T) {
	bin := buildTestBinary(t)

	// Port 1 is virtually never open; default 10s timeout applies.
	cmd := exec.Command(bin,
		"-H", "127.0.0.1",
		"-p", "1",
		"-d", pgDB,
		"-U", pgUser,
		"-W", pgPass,
		"--sslmode", "disable",
		"--connect-timeout", "2s",
		"-c", "SELECT 1;",
	)
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "expected connection failure, got: %s", string(out))
}

func TestIntegration_NonExistentDatabaseFails(t *testing.T) {
	c := startPostgresContainer(t, false)
	bin := buildTestBinary(t)

	cmd := exec.Command(bin,
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-d", "nonexistent_db_404",
		"-U", pgUser,
		"-W", pgPass,
		"--sslmode", "disable",
		"-c", "SELECT 1;",
	)
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "expected nonexistent database error, got: %s", string(out))
	assert.Contains(t, string(out), "does not exist")
}

func TestIntegration_EnvVarsConnection(t *testing.T) {
	c := startPostgresContainer(t, false)
	bin := buildTestBinary(t)

	cmd := exec.Command(bin, "-c", "SELECT current_database() AS db, current_user AS u;", "--format", "json")
	cmd.Env = append(os.Environ(),
		"PGHOST="+c.host,
		fmt.Sprintf("PGPORT=%d", c.port),
		"PGDATABASE="+pgDB,
		"PGUSER="+pgUser,
		"PGPASSWORD="+pgPass,
		"PGSSLMODE=disable",
	)

	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "output: %s", string(out))

	var parsed struct {
		Columns []string         `json:"columns"`
		Rows    []map[string]any `json:"rows"`
	}
	require.NoError(t, json.Unmarshal(out, &parsed))
	require.Len(t, parsed.Rows, 1)
	assert.Equal(t, pgDB, parsed.Rows[0]["db"])
	assert.Equal(t, pgUser, parsed.Rows[0]["u"])
}

func TestIntegration_FlagOverridesEnv(t *testing.T) {
	c := startPostgresContainer(t, false)
	bin := buildTestBinary(t)

	// Env points at a bogus DB name; the -d flag must win.
	cmd := exec.Command(bin,
		"-d", pgDB,
		"-c", "SELECT current_database() AS db;",
		"--format", "json",
	)
	cmd.Env = append(os.Environ(),
		"PGHOST="+c.host,
		fmt.Sprintf("PGPORT=%d", c.port),
		"PGDATABASE=bogus_db",
		"PGUSER="+pgUser,
		"PGPASSWORD="+pgPass,
		"PGSSLMODE=disable",
	)

	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "output: %s", string(out))
	assert.Contains(t, string(out), pgDB)
}
