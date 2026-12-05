package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/runalsh/postgres-helper-go/internal/db"
	"github.com/runalsh/postgres-helper-go/internal/output"
	"github.com/runalsh/postgres-helper-go/internal/sqlsplit"
)

// Version is set at build time via -ldflags.
var Version = "dev"

type cliOptions struct {
	host           string
	port           int
	portErr        error
	database       string
	user           string
	password       string
	sslMode        string
	sslRootCert    string
	query          string
	file           string
	format         string
	connectTimeout time.Duration
	queryTimeout   time.Duration
	interactive    bool
}

// NewRootCmd creates the root cobra command for postgres-helper.
func NewRootCmd() *cobra.Command {
	port, portErr := envIntOrDefault("PGPORT", 5432)
	opts := cliOptions{
		host:           envOrDefault("PGHOST", "localhost"),
		port:           port,
		portErr:        portErr,
		database:       os.Getenv("PGDATABASE"),
		user:           os.Getenv("PGUSER"),
		password:       os.Getenv("PGPASSWORD"),
		sslMode:        envOrDefault("PGSSLMODE", string(db.SSLRequireNoVerify)),
		sslRootCert:    os.Getenv("PGSSLROOTCERT"),
		format:         "table",
		connectTimeout: 10 * time.Second,
		queryTimeout:   30 * time.Second,
	}

	rootCmd := &cobra.Command{
		Use:          "postgres-helper",
		Short:        "Static CLI utility to execute SQL commands on remote PostgreSQL servers",
		Version:      Version,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return run(cmd.Context(), opts, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}

	pflags := rootCmd.PersistentFlags()
	pflags.StringVarP(&opts.host, "host", "H", opts.host, "Remote PostgreSQL host or IP (env: PGHOST)")
	pflags.IntVarP(&opts.port, "port", "p", opts.port, "Remote PostgreSQL port (env: PGPORT)")
	pflags.StringVarP(&opts.database, "db", "d", opts.database, "Database name (env: PGDATABASE)")
	pflags.StringVarP(&opts.user, "user", "U", opts.user, "Username (env: PGUSER)")
	pflags.StringVarP(&opts.password, "password", "W", opts.password, "Password (env: PGPASSWORD)")
	pflags.StringVar(&opts.sslMode, "sslmode", opts.sslMode, "SSL mode: disable, allow, prefer, require, require-no-verify, verify-ca, verify-full")
	pflags.StringVar(&opts.sslRootCert, "sslrootcert", opts.sslRootCert, "Path to SSL root CA certificate PEM file (env: PGSSLROOTCERT)")
	pflags.StringVar(&opts.format, "format", opts.format, "Output format: table, json, csv")
	pflags.DurationVar(&opts.connectTimeout, "connect-timeout", opts.connectTimeout, "Connection timeout")
	pflags.DurationVar(&opts.queryTimeout, "query-timeout", opts.queryTimeout, "Query execution timeout")

	flags := rootCmd.Flags()
	flags.StringVarP(&opts.query, "query", "c", "", "SQL command to execute")
	flags.StringVarP(&opts.file, "file", "f", "", "Path to SQL file to execute")
	flags.BoolVarP(&opts.interactive, "interactive", "i", false, "Start interactive SQL shell (REPL)")

	rootCmd.MarkFlagsMutuallyExclusive("query", "file", "interactive")

	rootCmd.AddCommand(
		newIsReadyCmd(&opts),
		newInspectCmd(&opts),
		newStatCmd(&opts),
		newCopyOutCmd(&opts),
		newCopyInCmd(&opts),
		newRestoreCmd(&opts),
		newDumpCmd(&opts),
		newDumpAllCmd(&opts),
	)

	return rootCmd
}

func run(ctx context.Context, opts cliOptions, in io.Reader, out io.Writer, errOut io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}

	if opts.portErr != nil {
		return opts.portErr
	}

	outFmt, err := output.ParseFormat(opts.format)
	if err != nil {
		return err
	}

	// Resolve the SQL source before connecting so file errors surface fast.
	var sqlSource func() (string, error)
	switch {
	case opts.query != "":
		sqlSource = func() (string, error) { return opts.query, nil }
	case opts.file != "":
		sqlSource = func() (string, error) {
			data, err := os.ReadFile(opts.file)
			if err != nil {
				return "", fmt.Errorf("read SQL file %q: %w", opts.file, err)
			}
			return string(data), nil
		}
	case opts.interactive || isTerminal(in):
		sqlSource = nil // REPL mode
	default:
		sqlSource = func() (string, error) {
			data, err := io.ReadAll(in)
			if err != nil {
				return "", fmt.Errorf("read SQL from stdin: %w", err)
			}
			if strings.TrimSpace(string(data)) == "" {
				return "", fmt.Errorf("no SQL provided: use -c, -f, -i, or pipe SQL to stdin")
			}
			return string(data), nil
		}
	}

	cfg := db.Config{
		Host:           opts.host,
		Port:           opts.port,
		Database:       opts.database,
		User:           opts.user,
		Password:       opts.password,
		SSLMode:        db.SSLMode(opts.sslMode),
		SSLRootCert:    opts.sslRootCert,
		ConnectTimeout: opts.connectTimeout,
		QueryTimeout:   opts.queryTimeout,
	}

	if err := cfg.Validate(); err != nil {
		return err
	}

	// Resolve the SQL script before connecting so file/stdin errors surface fast.
	var script string
	if sqlSource != nil {
		if script, err = sqlSource(); err != nil {
			return err
		}
	}

	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	client, err := db.Connect(sigCtx, cfg)
	if err != nil {
		return err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = client.Close(closeCtx)
	}()

	if sqlSource == nil {
		return runREPL(sigCtx, client, opts.queryTimeout, outFmt, in, out, errOut)
	}
	return executeScript(sigCtx, client, script, opts.queryTimeout, outFmt, out, errOut)
}

func executeSingle(ctx context.Context, client *db.Client, sqlText string, timeout time.Duration, fmtType output.Format, out io.Writer) error {
	qCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		qCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	res, err := client.Execute(qCtx, sqlText)
	if err != nil {
		return err
	}
	return output.WriteResult(out, res, fmtType)
}

// executeScript splits a SQL script into statements and runs them sequentially,
// stopping at the first error (statement number is reported).
func executeScript(ctx context.Context, client *db.Client, script string, timeout time.Duration, fmtType output.Format, out io.Writer, errOut io.Writer) error {
	stmts := sqlsplit.Split(script)
	if len(stmts) == 0 {
		return fmt.Errorf("SQL script contains no executable statements")
	}

	for i, stmt := range stmts {
		if err := executeSingle(ctx, client, stmt, timeout, fmtType, out); err != nil {
			_, _ = fmt.Fprintf(errOut, "statement %d of %d failed: %v\n", i+1, len(stmts), err)
			return err
		}
	}
	return nil
}

func runREPL(ctx context.Context, client *db.Client, timeout time.Duration, fmtType output.Format, in io.Reader, out io.Writer, errOut io.Writer) error {
	_, _ = fmt.Fprintln(out, "Connected to PostgreSQL. Enter SQL ending with ';' or type \\? for meta-commands, \\q / exit to quit.")
	reader := bufio.NewReader(in)
	var buf strings.Builder
	showTiming := false

	for {
		if ctx.Err() != nil {
			return nil
		}

		if buf.Len() == 0 {
			_, _ = fmt.Fprint(out, "pg> ")
		} else {
			_, _ = fmt.Fprint(out, "..> ")
		}

		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("read input: %w", err)
		}

		trimmed := strings.TrimSpace(line)
		if buf.Len() == 0 {
			handled, quit := handleREPLMetaCommand(ctx, client, timeout, fmtType, trimmed, &showTiming, out, errOut)
			if quit {
				return nil
			}
			if handled {
				if errors.Is(err, io.EOF) {
					return nil
				}
				continue
			}
		}

		if trimmed != "" {
			buf.WriteString(line)
		}

		if sqlsplit.IsComplete(buf.String()) || (errors.Is(err, io.EOF) && strings.TrimSpace(buf.String()) != "") {
			query := buf.String()
			buf.Reset()
			start := time.Now()
			if execErr := executeSingle(ctx, client, query, timeout, fmtType, out); execErr != nil {
				_, _ = fmt.Fprintf(errOut, "ERROR: %v\n", execErr)
			} else if showTiming {
				_, _ = fmt.Fprintf(out, "Time: %.3f ms\n", float64(time.Since(start).Microseconds())/1000.0)
			}
		}

		if errors.Is(err, io.EOF) {
			return nil
		}
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envIntOrDefault(key string, def int) (int, error) {
	if v := os.Getenv(key); v != "" {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return 0, fmt.Errorf("invalid %s %q: must be an integer", key, v)
		}
		return n, nil
	}
	return def, nil
}

func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}
