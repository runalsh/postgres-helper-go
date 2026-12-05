//go:build integration

package integration

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"github.com/runalsh/postgres-helper-go/internal/db"
	"github.com/stretchr/testify/require"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
