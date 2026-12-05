//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runalsh/postgres-helper-go/internal/db"
)

const (
	pgImage = "postgres:17-alpine"
	pgUser  = "testuser"
	pgPass  = "testsecret123"
	pgDB    = "testdb"
)

type pgContainer struct {
	id   string
	host string
	port int
}

func startPostgresContainer(t *testing.T, enableSSL bool) *pgContainer {
	t.Helper()

	containerName := fmt.Sprintf("pg-helper-test-%d", time.Now().UnixNano())
	args := []string{
		"run", "-d", "--rm",
		"--name", containerName,
		"-e", "POSTGRES_USER=" + pgUser,
		"-e", "POSTGRES_PASSWORD=" + pgPass,
		"-e", "POSTGRES_DB=" + pgDB,
		"-p", "127.0.0.1::5432",
	}

	var sslSetup string
	if enableSSL {
		certDir := t.TempDir()
		certPath, keyPath := generateSelfSignedCert(t, certDir)
		args = append(args,
			"-v", certPath+":/certs/server.crt:ro",
			"-v", keyPath+":/certs/server.key:ro",
		)
		// Copy certs to a location writable by the postgres user, then chown/chmod
		// so that the server (running as uid postgres) can read the private key.
		sslSetup = "cp /certs/server.crt /var/lib/postgresql/server.crt && " +
			"cp /certs/server.key /var/lib/postgresql/server.key && " +
			"chown postgres:postgres /var/lib/postgresql/server.crt /var/lib/postgresql/server.key && " +
			"chmod 600 /var/lib/postgresql/server.key && chmod 644 /var/lib/postgresql/server.crt && "
	}

	args = append(args, pgImage)
	if enableSSL {
		args = append(args, "sh", "-c", sslSetup+
			"exec docker-entrypoint.sh postgres -c ssl=on "+
			"-c ssl_cert_file=/var/lib/postgresql/server.crt "+
			"-c ssl_key_file=/var/lib/postgresql/server.key")
	}

	out, err := exec.Command("docker", args...).CombinedOutput()
	require.NoError(t, err, "docker run failed: %s", string(out))
	containerID := strings.TrimSpace(string(out))

	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", containerID).Run()
	})

	var portOut []byte
	for i := 0; i < 10; i++ {
		portOut, err = exec.Command("docker", "port", containerID, "5432/tcp").CombinedOutput()
		if err == nil && len(strings.TrimSpace(string(portOut))) > 0 {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	require.NoError(t, err, "docker port failed: %s", string(portOut))

	_, portStr, err := net.SplitHostPort(strings.TrimSpace(strings.Split(string(portOut), "\n")[0]))
	require.NoError(t, err)

	var port int
	_, err = fmt.Sscanf(portStr, "%d", &port)
	require.NoError(t, err)

	c := &pgContainer{
		id:   containerID,
		host: "127.0.0.1",
		port: port,
	}

	waitForPostgres(t, c, enableSSL)
	return c
}

func waitForPostgres(t *testing.T, c *pgContainer, useSSL bool) {
	t.Helper()
	sslMode := db.SSLDisable
	if useSSL {
		sslMode = db.SSLRequireNoVerify
	}

	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		client, err := db.Connect(ctx, db.Config{
			Host:           c.host,
			Port:           c.port,
			Database:       pgDB,
			User:           pgUser,
			Password:       pgPass,
			SSLMode:        sslMode,
			ConnectTimeout: 2 * time.Second,
		})
		if err == nil {
			pingErr := client.Ping(ctx)
			_ = client.Close(ctx)
			cancel()
			if pingErr == nil {
				return
			}
		} else {
			cancel()
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("postgres container %s did not become ready in time", c.id)
}

func generateSelfSignedCert(t *testing.T, dir string) (string, string) {
	t.Helper()

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}

	derBytes, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	require.NoError(t, err)

	certPath := filepath.Join(dir, "server.crt")
	keyPath := filepath.Join(dir, "server.key")

	certOut, err := os.OpenFile(certPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	require.NoError(t, err)
	require.NoError(t, pem.Encode(certOut, &pem.Block{Type: "CERTIFICATE", Bytes: derBytes}))
	require.NoError(t, certOut.Close())

	keyOut, err := os.OpenFile(keyPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	require.NoError(t, err)
	require.NoError(t, pem.Encode(keyOut, &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)}))
	require.NoError(t, keyOut.Close())

	// Make key readable by postgres UID (70 in alpine)
	require.NoError(t, os.Chmod(keyPath, 0o644))
	return certPath, keyPath
}

func buildTestBinary(t *testing.T) string {
	t.Helper()
	binPath := filepath.Join(t.TempDir(), "postgres-helper")
	cmd := exec.Command("go", "build", "-o", binPath, "../..")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "build binary failed: %s", string(out))
	return binPath
}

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
