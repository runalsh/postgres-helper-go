package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	assert.Equal(t, "localhost", cfg.Host)
	assert.Equal(t, 5432, cfg.Port)
	assert.Equal(t, SSLRequireNoVerify, cfg.SSLMode)
	assert.Equal(t, 10*time.Second, cfg.ConnectTimeout)
	assert.Equal(t, 30*time.Second, cfg.QueryTimeout)
}

func TestConfigValidate(t *testing.T) {
	valid := Config{
		Host:     "10.0.0.5",
		Port:     5432,
		Database: "appdb",
		User:     "postgres",
		Password: "secret",
		SSLMode:  SSLRequireNoVerify,
	}

	assert.NoError(t, valid.Validate())

	tests := []struct {
		name   string
		mutate func(*Config)
		errMsg string
	}{
		{
			name:   "empty host",
			mutate: func(c *Config) { c.Host = "  " },
			errMsg: "host is required",
		},
		{
			name:   "port zero",
			mutate: func(c *Config) { c.Port = 0 },
			errMsg: "invalid port",
		},
		{
			name:   "port too high",
			mutate: func(c *Config) { c.Port = 70000 },
			errMsg: "invalid port",
		},
		{
			name:   "empty database",
			mutate: func(c *Config) { c.Database = "" },
			errMsg: "database name is required",
		},
		{
			name:   "empty user",
			mutate: func(c *Config) { c.User = "" },
			errMsg: "user is required",
		},
		{
			name:   "invalid sslmode",
			mutate: func(c *Config) { c.SSLMode = "invalid" },
			errMsg: "invalid sslmode",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := valid
			tc.mutate(&c)
			err := c.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.errMsg)
		})
	}
}

func TestBuildConnString(t *testing.T) {
	cfg := Config{
		Host:           "db.example.com",
		Port:           5433,
		Database:       "prod",
		User:           "admin",
		Password:       "p@ss:word!",
		SSLMode:        SSLRequireNoVerify,
		ConnectTimeout: 5 * time.Second,
	}

	connStr, err := cfg.BuildConnString()
	require.NoError(t, err)
	assert.Contains(t, connStr, "postgres://admin:p%40ss%3Aword%21@db.example.com:5433/prod")
	assert.Contains(t, connStr, "sslmode=require")
	assert.Contains(t, connStr, "connect_timeout=5")
}

func TestBuildPgxConfig_TLS(t *testing.T) {
	cfg := Config{
		Host:     "127.0.0.1",
		Port:     5432,
		Database: "postgres",
		User:     "postgres",
		Password: "pw",
		SSLMode:  SSLRequireNoVerify,
	}

	pgxCfg, err := cfg.BuildPgxConfig()
	require.NoError(t, err)
	require.NotNil(t, pgxCfg.TLSConfig)
	assert.True(t, pgxCfg.TLSConfig.InsecureSkipVerify)

	cfg.SSLMode = SSLDisable
	pgxCfgDisabled, err := cfg.BuildPgxConfig()
	require.NoError(t, err)
	assert.Nil(t, pgxCfgDisabled.TLSConfig)
}
