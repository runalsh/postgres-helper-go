package cmd

import (
	"context"
	"fmt"
	"io"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/runalsh/postgres-helper-go/internal/db"
	"github.com/runalsh/postgres-helper-go/internal/inspect"
	"github.com/runalsh/postgres-helper-go/internal/output"
)

func newIsReadyCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "isready",
		Short: "Check PostgreSQL server readiness (exit 0=ready, 1=rejected, 2=no response)",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runIsReady(cmd.Context(), *opts, cmd.OutOrStdout())
		},
	}
}

func runIsReady(ctx context.Context, opts cliOptions, out io.Writer) error {
	if opts.portErr != nil {
		return &ExitCodeError{Code: 1, Err: opts.portErr}
	}
	outFmt, err := output.ParseFormat(opts.format)
	if err != nil {
		return &ExitCodeError{Code: 1, Err: err}
	}
	if strings.TrimSpace(opts.database) == "" {
		opts.database = "postgres"
	}

	cfg, err := buildDBConfig(opts)
	if err != nil {
		return &ExitCodeError{Code: 1, Err: err}
	}

	sigCtx, stop := signal.NotifyContext(ctxOrBackground(ctx), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	client, err := db.Connect(sigCtx, cfg)
	if err != nil {
		if isNetworkError(err) {
			return &ExitCodeError{Code: 2, Err: err}
		}
		return &ExitCodeError{Code: 1, Err: err}
	}
	defer closeClient(client)

	qCtx, cancel := withTimeout(sigCtx, opts.queryTimeout)
	defer cancel()

	res, err := inspect.CheckReady(qCtx, client, cfg)
	if err != nil {
		if isNetworkError(err) {
			return &ExitCodeError{Code: 2, Err: err}
		}
		return &ExitCodeError{Code: 1, Err: err}
	}
	return output.WriteResult(out, res, outFmt)
}

func newInspectCmd(opts *cliOptions) *cobra.Command {
	inspectCmd := &cobra.Command{
		Use:   "inspect",
		Short: "Inspect PostgreSQL databases, tables, columns, roles, and indexes",
	}

	inspectCmd.AddCommand(
		&cobra.Command{
			Use:   "dbs",
			Short: "List databases (\\l)",
			RunE: func(cmd *cobra.Command, args []string) error {
				return runQueryAction(cmd.Context(), *opts, true, cmd.OutOrStdout(), inspect.ListDatabases)
			},
		},
		&cobra.Command{
			Use:   "tables",
			Short: "List user tables (\\dt)",
			RunE: func(cmd *cobra.Command, args []string) error {
				return runQueryAction(cmd.Context(), *opts, false, cmd.OutOrStdout(), inspect.ListTables)
			},
		},
		&cobra.Command{
			Use:   "table <table>",
			Short: "Describe table columns (\\d <table>)",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return runQueryAction(cmd.Context(), *opts, false, cmd.OutOrStdout(), func(ctx context.Context, c *db.Client) (*db.QueryResult, error) {
					return inspect.DescribeTable(ctx, c, args[0])
				})
			},
		},
		&cobra.Command{
			Use:   "roles",
			Short: "List non-system roles (\\du)",
			RunE: func(cmd *cobra.Command, args []string) error {
				return runQueryAction(cmd.Context(), *opts, true, cmd.OutOrStdout(), inspect.ListRoles)
			},
		},
		&cobra.Command{
			Use:   "indexes",
			Short: "List user indexes (\\di)",
			RunE: func(cmd *cobra.Command, args []string) error {
				return runQueryAction(cmd.Context(), *opts, false, cmd.OutOrStdout(), inspect.ListIndexes)
			},
		},
	)

	return inspectCmd
}

func newStatCmd(opts *cliOptions) *cobra.Command {
	statCmd := &cobra.Command{
		Use:   "stat",
		Short: "Show runtime PostgreSQL diagnostics (activity, locks, sizes)",
	}

	var includeIdle bool
	activityCmd := &cobra.Command{
		Use:   "activity",
		Short: "Show active or all sessions from pg_stat_activity",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runQueryAction(cmd.Context(), *opts, true, cmd.OutOrStdout(), func(ctx context.Context, c *db.Client) (*db.QueryResult, error) {
				return inspect.StatActivity(ctx, c, includeIdle)
			})
		},
	}
	activityCmd.Flags().BoolVar(&includeIdle, "all", false, "Include idle sessions")

	locksCmd := &cobra.Command{
		Use:   "locks",
		Short: "Show blocked queries and blocking PIDs",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runQueryAction(cmd.Context(), *opts, true, cmd.OutOrStdout(), inspect.StatLocks)
		},
	}

	sizesCmd := &cobra.Command{
		Use:   "sizes",
		Short: "Show table and index sizes with live/dead tuple counts",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runQueryAction(cmd.Context(), *opts, false, cmd.OutOrStdout(), inspect.StatSizes)
		},
	}

	statCmd.AddCommand(activityCmd, locksCmd, sizesCmd)
	return statCmd
}

func runQueryAction(
	ctx context.Context,
	opts cliOptions,
	defaultPostgresDB bool,
	out io.Writer,
	fn func(context.Context, *db.Client) (*db.QueryResult, error),
) error {
	if opts.portErr != nil {
		return opts.portErr
	}
	outFmt, err := output.ParseFormat(opts.format)
	if err != nil {
		return err
	}
	if defaultPostgresDB && strings.TrimSpace(opts.database) == "" {
		opts.database = "postgres"
	}

	cfg, err := buildDBConfig(opts)
	if err != nil {
		return err
	}

	sigCtx, stop := signal.NotifyContext(ctxOrBackground(ctx), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	client, err := db.Connect(sigCtx, cfg)
	if err != nil {
		return err
	}
	defer closeClient(client)

	qCtx, cancel := withTimeout(sigCtx, opts.queryTimeout)
	defer cancel()

	res, err := fn(qCtx, client)
	if err != nil {
		return err
	}
	return output.WriteResult(out, res, outFmt)
}

func buildDBConfig(opts cliOptions) (db.Config, error) {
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
	return cfg, cfg.Validate()
}

func ctxOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func withTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if d > 0 {
		return context.WithTimeout(ctx, d)
	}
	return ctx, func() {}
}

func closeClient(client *db.Client) {
	closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = client.Close(closeCtx)
}

func handleREPLMetaCommand(
	ctx context.Context,
	client *db.Client,
	timeout time.Duration,
	fmtType output.Format,
	line string,
	showTiming *bool,
	out io.Writer,
	errOut io.Writer,
) (handled bool, quit bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return false, false
	}
	if trimmed == "\\q" || strings.EqualFold(trimmed, "exit") || strings.EqualFold(trimmed, "quit") {
		return true, true
	}
	if !strings.HasPrefix(trimmed, "\\") {
		return false, false
	}

	fields := strings.Fields(trimmed)
	cmdName := fields[0]

	switch cmdName {
	case "\\?", "\\h":
		_, _ = fmt.Fprintln(out, "Meta-commands:")
		_, _ = fmt.Fprintln(out, "  \\l            List databases")
		_, _ = fmt.Fprintln(out, "  \\dt           List tables")
		_, _ = fmt.Fprintln(out, "  \\d [table]    Describe table columns (or list tables)")
		_, _ = fmt.Fprintln(out, "  \\du           List roles")
		_, _ = fmt.Fprintln(out, "  \\di           List indexes")
		_, _ = fmt.Fprintln(out, "  \\timing       Toggle query timing display")
		_, _ = fmt.Fprintln(out, "  \\q            Quit")
		return true, false
	case "\\timing":
		*showTiming = !*showTiming
		if *showTiming {
			_, _ = fmt.Fprintln(out, "Timing is on.")
		} else {
			_, _ = fmt.Fprintln(out, "Timing is off.")
		}
		return true, false
	}

	qCtx, cancel := withTimeout(ctx, timeout)
	defer cancel()

	var (
		res *db.QueryResult
		err error
	)
	start := time.Now()

	switch cmdName {
	case "\\l":
		res, err = inspect.ListDatabases(qCtx, client)
	case "\\dt":
		res, err = inspect.ListTables(qCtx, client)
	case "\\d":
		if len(fields) < 2 {
			res, err = inspect.ListTables(qCtx, client)
		} else {
			res, err = inspect.DescribeTable(qCtx, client, fields[1])
		}
	case "\\du":
		res, err = inspect.ListRoles(qCtx, client)
	case "\\di":
		res, err = inspect.ListIndexes(qCtx, client)
	default:
		_, _ = fmt.Fprintf(errOut, "Unknown meta-command %q (type \\? for help)\n", cmdName)
		return true, false
	}

	if err != nil {
		_, _ = fmt.Fprintf(errOut, "ERROR: %v\n", err)
		return true, false
	}
	if writeErr := output.WriteResult(out, res, fmtType); writeErr != nil {
		_, _ = fmt.Fprintf(errOut, "ERROR: %v\n", writeErr)
	}
	if *showTiming {
		_, _ = fmt.Fprintf(out, "Time: %.3f ms\n", float64(time.Since(start).Microseconds())/1000.0)
	}
	return true, false
}
