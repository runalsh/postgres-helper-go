package db

import (
	"crypto/tls"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// SSLMode defines supported PostgreSQL SSL connection modes.
type SSLMode string

const (
	SSLDisable         SSLMode = "disable"
	SSLAllow           SSLMode = "allow"
	SSLPrefer          SSLMode = "prefer"
	SSLRequire         SSLMode = "require"
	SSLRequireNoVerify SSLMode = "require-no-verify"
	SSLVerifyCA        SSLMode = "verify-ca"
	SSLVerifyFull      SSLMode = "verify-full"
)

// Config holds PostgreSQL connection parameters.
type Config struct {
	Host           string
	Port           int
	Database       string
	User           string
	Password       string
	SSLMode        SSLMode
	SSLRootCert    string
	ConnectTimeout time.Duration
	QueryTimeout   time.Duration
}

// DefaultConfig returns Config with sensible defaults.
// Default SSLMode is require-no-verify (require SSL with certificate verification skipped).
func DefaultConfig() Config {
	return Config{
		Host:           "localhost",
		Port:           5432,
		SSLMode:        SSLRequireNoVerify,
		ConnectTimeout: 10 * time.Second,
		QueryTimeout:   30 * time.Second,
	}
}

// Validate checks that required fields are present and valid.
func (c Config) Validate() error {
	if strings.TrimSpace(c.Host) == "" {
		return fmt.Errorf("host is required")
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("invalid port %d: must be between 1 and 65535", c.Port)
	}
	if strings.TrimSpace(c.Database) == "" {
		return fmt.Errorf("database name is required")
	}
	if strings.TrimSpace(c.User) == "" {
		return fmt.Errorf("user is required")
	}
	if !isValidSSLMode(c.SSLMode) {
		return fmt.Errorf("invalid sslmode %q: must be one of disable, allow, prefer, require, require-no-verify, verify-ca, verify-full", c.SSLMode)
	}
	return nil
}

func isValidSSLMode(mode SSLMode) bool {
	switch mode {
	case SSLDisable, SSLAllow, SSLPrefer, SSLRequire, SSLRequireNoVerify, SSLVerifyCA, SSLVerifyFull:
		return true
	default:
		return false
	}
}

// BuildConnString builds a PostgreSQL URI connection string from Config.
func (c Config) BuildConnString() (string, error) {
	if err := c.Validate(); err != nil {
		return "", err
	}

	pgxSSLMode := string(c.SSLMode)
	if c.SSLMode == SSLRequireNoVerify {
		pgxSSLMode = "require"
	}

	q := url.Values{}
	q.Set("sslmode", pgxSSLMode)
	if strings.TrimSpace(c.SSLRootCert) != "" {
		q.Set("sslrootcert", c.SSLRootCert)
	}
	if c.ConnectTimeout > 0 {
		secs := int(c.ConnectTimeout.Seconds())
		if secs < 1 {
			secs = 1
		}
		q.Set("connect_timeout", strconv.Itoa(secs))
	}

	u := &url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(c.User, c.Password),
		Host:     net.JoinHostPort(c.Host, strconv.Itoa(c.Port)),
		Path:     "/" + c.Database,
		RawQuery: q.Encode(),
	}
	return u.String(), nil
}

// BuildPgxConfig builds a pgx.ConnConfig applying custom TLS settings when needed.
func (c Config) BuildPgxConfig() (*pgx.ConnConfig, error) {
	connStr, err := c.BuildConnString()
	if err != nil {
		return nil, err
	}

	cfg, err := pgx.ParseConfig(connStr)
	if err != nil {
		return nil, fmt.Errorf("parse pgx config: %w", err)
	}

	if c.SSLMode == SSLRequireNoVerify || c.SSLMode == SSLRequire {
		cfg.TLSConfig = &tls.Config{
			InsecureSkipVerify: true, //nolint:gosec // Explicitly requested default for self-signed remote Postgres
			MinVersion:         tls.VersionTLS12,
		}
	}

	return cfg, nil
}
