package db

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// QueryResult represents the outcome of executing an SQL statement.
type QueryResult struct {
	Columns      []string      `json:"columns,omitempty"`
	Rows         [][]any       `json:"rows,omitempty"`
	RowsAffected int64         `json:"rows_affected"`
	CommandTag   string        `json:"command_tag"`
	HasRows      bool          `json:"has_rows"`
	Duration     time.Duration `json:"duration_ns"`
}

// Client wraps a pgx connection to execute SQL queries against PostgreSQL.
type Client struct {
	conn *pgx.Conn
}

// Connect establishes a connection to PostgreSQL using the provided Config.
func Connect(ctx context.Context, cfg Config) (*Client, error) {
	pgxCfg, err := cfg.BuildPgxConfig()
	if err != nil {
		return nil, err
	}

	connCtx := ctx
	if cfg.ConnectTimeout > 0 {
		var cancel context.CancelFunc
		connCtx, cancel = context.WithTimeout(ctx, cfg.ConnectTimeout)
		defer cancel()
	}

	conn, err := pgx.ConnectConfig(connCtx, pgxCfg)
	if err != nil {
		return nil, fmt.Errorf("connect to postgres %s:%d/%s: %w", cfg.Host, cfg.Port, cfg.Database, err)
	}

	return &Client{conn: conn}, nil
}

// Conn returns the underlying pgx.Conn for advanced operations such as transactions and COPY.
func (c *Client) Conn() *pgx.Conn {
	if c == nil {
		return nil
	}
	return c.conn
}

// CopyTo streams data from PostgreSQL using COPY ... TO STDOUT into w.
func (c *Client) CopyTo(ctx context.Context, w io.Writer, copySQL string) (int64, error) {
	if c == nil || c.conn == nil {
		return 0, fmt.Errorf("connection is not initialized")
	}
	tag, err := c.conn.PgConn().CopyTo(ctx, w, copySQL)
	if err != nil {
		return 0, fmt.Errorf("copy to stdout: %w", err)
	}
	return tag.RowsAffected(), nil
}

// CopyFrom streams data from r into PostgreSQL using COPY ... FROM STDIN.
func (c *Client) CopyFrom(ctx context.Context, r io.Reader, copySQL string) (int64, error) {
	if c == nil || c.conn == nil {
		return 0, fmt.Errorf("connection is not initialized")
	}
	tag, err := c.conn.PgConn().CopyFrom(ctx, r, copySQL)
	if err != nil {
		return 0, fmt.Errorf("copy from stdin: %w", err)
	}
	return tag.RowsAffected(), nil
}

// Close closes the underlying PostgreSQL connection.
func (c *Client) Close(ctx context.Context) error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close(ctx)
}

// Ping verifies the connection is alive.
func (c *Client) Ping(ctx context.Context) error {
	if c == nil || c.conn == nil {
		return fmt.Errorf("connection is not initialized")
	}
	return c.conn.Ping(ctx)
}

// Execute runs an arbitrary SQL query or command and returns structured results.
func (c *Client) Execute(ctx context.Context, query string, args ...any) (*QueryResult, error) {
	if c == nil || c.conn == nil {
		return nil, fmt.Errorf("connection is not initialized")
	}
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return nil, fmt.Errorf("SQL query cannot be empty")
	}

	start := time.Now()
	rows, err := c.conn.Query(ctx, trimmed, args...)
	if err != nil {
		return nil, fmt.Errorf("execute query: %w", err)
	}
	defer rows.Close()

	fieldDescs := rows.FieldDescriptions()
	cols := make([]string, len(fieldDescs))
	for i, fd := range fieldDescs {
		cols[i] = string(fd.Name)
	}

	var resultRows [][]any
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			return nil, fmt.Errorf("read row values: %w", err)
		}
		row := make([]any, len(values))
		for i, v := range values {
			row[i] = normalizeValue(v)
		}
		resultRows = append(resultRows, row)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate rows: %w", err)
	}

	tag := rows.CommandTag()
	return &QueryResult{
		Columns:      cols,
		Rows:         resultRows,
		RowsAffected: tag.RowsAffected(),
		CommandTag:   tag.String(),
		HasRows:      len(cols) > 0,
		Duration:     time.Since(start),
	}, nil
}

func normalizeValue(v any) any {
	switch val := v.(type) {
	case nil:
		return nil
	case [16]byte:
		return fmt.Sprintf("%x-%x-%x-%x-%x", val[0:4], val[4:6], val[6:8], val[8:10], val[10:16])
	case []byte:
		return string(val)
	case time.Time:
		return val.Format(time.RFC3339Nano)
	default:
		return val
	}
}
