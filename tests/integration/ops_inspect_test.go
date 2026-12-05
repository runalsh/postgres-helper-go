//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"os/exec"
	"strings"
	"testing"
)

func TestIntegration_IsReady_ExitCodes(t *testing.T) {
	c := startPostgresContainer(t, false)
	bin := buildTestBinary(t)

	// 1. Ready -> exit 0, JSON role=primary
	out, err := exec.Command(bin,
		"isready",
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-U", pgUser,
		"-W", pgPass,
		"--sslmode", "disable",
		"--format", "json",
	).CombinedOutput()
	require.NoError(t, err, "isready failed: %s", string(out))
	var parsed struct {
		Rows []map[string]any `json:"rows"`
	}
	require.NoError(t, json.Unmarshal(out, &parsed))
	require.Len(t, parsed.Rows, 1)
	assert.Equal(t, "ready", parsed.Rows[0]["status"])
	assert.Equal(t, "primary", parsed.Rows[0]["role"])

	// 2. Rejected (bad password) -> exit 1
	err = exec.Command(bin,
		"isready",
		"-H", c.host,
		"-p", fmt.Sprintf("%d", c.port),
		"-U", pgUser,
		"-W", "wrong-pw",
		"--sslmode", "disable",
	).Run()
	require.Error(t, err)
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	assert.Equal(t, 1, exitErr.ExitCode())

	// 3. No response (closed port) -> exit 2
	err = exec.Command(bin,
		"isready",
		"-H", "127.0.0.1",
		"-p", "1",
		"-U", pgUser,
		"--sslmode", "disable",
		"--connect-timeout", "1s",
	).Run()
	require.Error(t, err)
	require.ErrorAs(t, err, &exitErr)
	assert.Equal(t, 2, exitErr.ExitCode())
}

func TestIntegration_Inspect_Stat_And_REPLMetaCommands(t *testing.T) {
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

	// Create schema/table/index to inspect.
	out, err := exec.Command(bin, append(append([]string{}, baseArgs...),
		"-c", "CREATE TABLE items (id serial PRIMARY KEY, label text NOT NULL DEFAULT 'x'); CREATE INDEX idx_items_label ON items(label); INSERT INTO items(label) VALUES ('a'), ('b');",
	)...).CombinedOutput()
	require.NoError(t, err, "setup failed: %s", string(out))

	// inspect dbs
	out, err = exec.Command(bin, append([]string{"inspect", "dbs"}, baseArgs...)...).CombinedOutput()
	require.NoError(t, err, "inspect dbs failed: %s", string(out))
	assert.Contains(t, string(out), pgDB)

	// inspect tables
	out, err = exec.Command(bin, append([]string{"inspect", "tables"}, baseArgs...)...).CombinedOutput()
	require.NoError(t, err, "inspect tables failed: %s", string(out))
	assert.Contains(t, string(out), "items")

	// inspect table items
	out, err = exec.Command(bin, append([]string{"inspect", "table", "items"}, baseArgs...)...).CombinedOutput()
	require.NoError(t, err, "inspect table failed: %s", string(out))
	assert.Contains(t, string(out), "label")
	assert.Contains(t, string(out), "text")

	// inspect roles
	out, err = exec.Command(bin, append([]string{"inspect", "roles"}, baseArgs...)...).CombinedOutput()
	require.NoError(t, err, "inspect roles failed: %s", string(out))
	assert.Contains(t, string(out), pgUser)

	// inspect indexes
	out, err = exec.Command(bin, append([]string{"inspect", "indexes"}, baseArgs...)...).CombinedOutput()
	require.NoError(t, err, "inspect indexes failed: %s", string(out))
	assert.Contains(t, string(out), "idx_items_label")

	// stat activity & stat sizes
	out, err = exec.Command(bin, append([]string{"stat", "activity", "--all"}, baseArgs...)...).CombinedOutput()
	require.NoError(t, err, "stat activity failed: %s", string(out))
	out, err = exec.Command(bin, append([]string{"stat", "sizes"}, baseArgs...)...).CombinedOutput()
	require.NoError(t, err, "stat sizes failed: %s", string(out))
	assert.Contains(t, string(out), "items")

	// REPL meta-commands
	replCmd := exec.Command(bin, append(append([]string{}, baseArgs...), "-i")...)
	replCmd.Stdin = strings.NewReader("\\?\n\\timing\n\\l\n\\dt\n\\d items\n\\du\n\\di\nSELECT 42 AS answer;\n\\q\n")
	out, err = replCmd.CombinedOutput()
	require.NoError(t, err, "repl meta-commands failed: %s", string(out))
	assert.Contains(t, string(out), "Timing is on.")
	assert.Contains(t, string(out), "items")
	assert.Contains(t, string(out), "idx_items_label")
	assert.Contains(t, string(out), "42")
	assert.Contains(t, string(out), "Time:")
}
