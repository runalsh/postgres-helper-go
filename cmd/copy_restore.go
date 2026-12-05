package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/runalsh/postgres-helper-go/internal/db"
	"github.com/runalsh/postgres-helper-go/internal/inspect"
	"github.com/runalsh/postgres-helper-go/internal/sqlsplit"
)

func newCopyOutCmd(opts *cliOptions) *cobra.Command {
	var (
		table      string
		filePath   string
		copyFormat string
		header     bool
		where      string
	)

	cmd := &cobra.Command{
		Use:   "copy-out",
		Short: "Stream a table or filtered query to CSV/TSV/text via COPY TO STDOUT",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCopyOut(cmd.Context(), *opts, table, filePath, copyFormat, header, where, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}

	flags := cmd.Flags()
	flags.StringVarP(&table, "table", "t", "", "Table name (table or schema.table)")
	flags.StringVarP(&filePath, "file", "f", "", "Output file path (defaults to stdout)")
	flags.StringVar(&copyFormat, "copy-format", "csv", "COPY format: csv, text, tsv")
	flags.BoolVar(&header, "header", true, "Include header row (csv format)")
	flags.StringVar(&where, "where", "", "Optional WHERE predicate (without WHERE keyword)")
	_ = cmd.MarkFlagRequired("table")

	return cmd
}

func newCopyInCmd(opts *cliOptions) *cobra.Command {
	var (
		table      string
		filePath   string
		copyFormat string
		header     bool
		columns    string
	)

	cmd := &cobra.Command{
		Use:   "copy-in",
		Short: "Stream CSV/TSV/text data into a table via COPY FROM STDIN",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCopyIn(cmd.Context(), *opts, table, filePath, copyFormat, header, columns, cmd.InOrStdin(), cmd.ErrOrStderr())
		},
	}

	flags := cmd.Flags()
	flags.StringVarP(&table, "table", "t", "", "Target table name (table or schema.table)")
	flags.StringVarP(&filePath, "file", "f", "", "Input file path (defaults to stdin)")
	flags.StringVar(&copyFormat, "copy-format", "csv", "COPY format: csv, text, tsv")
	flags.BoolVar(&header, "header", true, "Input contains header row (csv format)")
	flags.StringVar(&columns, "columns", "", "Comma-separated target column list")
	_ = cmd.MarkFlagRequired("table")

	return cmd
}

func newRestoreCmd(opts *cliOptions) *cobra.Command {
	var (
		filePath          string
		singleTransaction bool
		stopOnError       bool
	)

	cmd := &cobra.Command{
		Use:   "restore",
		Short: "Restore a plain-SQL dump file or stdin (supports COPY FROM stdin and \\connect)",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRestore(cmd.Context(), *opts, filePath, singleTransaction, stopOnError, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}

	flags := cmd.Flags()
	flags.StringVarP(&filePath, "file", "f", "", "Path to plain-SQL dump file (defaults to stdin)")
	flags.BoolVarP(&singleTransaction, "single-transaction", "1", false, "Execute the entire restore in a single transaction")
	flags.BoolVar(&stopOnError, "stop-on-error", true, "Stop immediately on the first SQL error")

	return cmd
}

func runCopyOut(
	ctx context.Context,
	opts cliOptions,
	table, filePath, copyFormat string,
	header bool,
	where string,
	out io.Writer,
	errOut io.Writer,
) error {
	if opts.portErr != nil {
		return opts.portErr
	}
	copySQL, err := buildCopyOutSQL(table, copyFormat, header, where)
	if err != nil {
		return err
	}

	cfg, err := buildDBConfig(opts)
	if err != nil {
		return err
	}

	dst := out
	if strings.TrimSpace(filePath) != "" {
		f, createErr := os.Create(filePath)
		if createErr != nil {
			return fmt.Errorf("create output file %q: %w", filePath, createErr)
		}
		defer func() { _ = f.Close() }()
		dst = f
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

	rows, err := client.CopyTo(qCtx, dst, copySQL)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(errOut, "COPY OUT completed (%d rows)\n", rows)
	return nil
}

func runCopyIn(
	ctx context.Context,
	opts cliOptions,
	table, filePath, copyFormat string,
	header bool,
	columns string,
	in io.Reader,
	errOut io.Writer,
) error {
	if opts.portErr != nil {
		return opts.portErr
	}
	copySQL, err := buildCopyInSQL(table, copyFormat, header, columns)
	if err != nil {
		return err
	}

	cfg, err := buildDBConfig(opts)
	if err != nil {
		return err
	}

	src := in
	if strings.TrimSpace(filePath) != "" {
		f, openErr := os.Open(filePath)
		if openErr != nil {
			return fmt.Errorf("open input file %q: %w", filePath, openErr)
		}
		defer func() { _ = f.Close() }()
		src = f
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

	rows, err := client.CopyFrom(qCtx, src, copySQL)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(errOut, "COPY IN completed (%d rows)\n", rows)
	return nil
}

func runRestore(
	ctx context.Context,
	opts cliOptions,
	filePath string,
	singleTransaction bool,
	stopOnError bool,
	in io.Reader,
	out io.Writer,
	errOut io.Writer,
) error {
	if opts.portErr != nil {
		return opts.portErr
	}

	var script string
	if strings.TrimSpace(filePath) != "" {
		data, err := os.ReadFile(filePath)
		if err != nil {
			return fmt.Errorf("read dump file %q: %w", filePath, err)
		}
		script = string(data)
	} else {
		data, err := io.ReadAll(in)
		if err != nil {
			return fmt.Errorf("read dump from stdin: %w", err)
		}
		script = string(data)
	}

	stmts := sqlsplit.SplitScript(script)
	if len(stmts) == 0 {
		return fmt.Errorf("dump contains no executable statements")
	}

	if strings.TrimSpace(opts.database) == "" {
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
	defer func() { closeClient(client) }()

	if singleTransaction {
		if _, err := client.Execute(sigCtx, "BEGIN"); err != nil {
			return fmt.Errorf("begin transaction: %w", err)
		}
	}

	var (
		executed int
		copyRows int64
		hadError bool
	)

	for i, stmt := range stmts {
		if strings.HasPrefix(stmt.SQL, `\`) {
			handled, newClient, metaErr := handleRestoreMeta(sigCtx, client, &cfg, singleTransaction, stmt.SQL)
			if metaErr != nil {
				_, _ = fmt.Fprintf(errOut, "statement %d of %d (%s) failed: %v\n", i+1, len(stmts), stmt.SQL, metaErr)
				if stopOnError {
					rollbackIfNeeded(client, singleTransaction)
					return metaErr
				}
				hadError = true
				continue
			}
			if newClient != nil {
				client = newClient
			}
			if handled {
				continue
			}
		}

		qCtx, cancel := withTimeout(sigCtx, opts.queryTimeout)
		var execErr error
		if stmt.HasCopy {
			var n int64
			n, execErr = client.CopyFrom(qCtx, strings.NewReader(stmt.CopyData), stmt.SQL)
			copyRows += n
		} else {
			_, execErr = client.Execute(qCtx, stmt.SQL)
		}
		cancel()

		if execErr != nil {
			_, _ = fmt.Fprintf(errOut, "statement %d of %d failed: %v\n", i+1, len(stmts), execErr)
			if stopOnError {
				rollbackIfNeeded(client, singleTransaction)
				return execErr
			}
			hadError = true
			continue
		}
		executed++
	}

	if singleTransaction {
		if hadError {
			rollbackIfNeeded(client, true)
			return fmt.Errorf("restore failed and rolled back")
		}
		if _, err := client.Execute(sigCtx, "COMMIT"); err != nil {
			return fmt.Errorf("commit transaction: %w", err)
		}
	}

	_, _ = fmt.Fprintf(out, "Restore completed (%d statements, %d COPY rows)\n", executed, copyRows)
	if hadError {
		return fmt.Errorf("restore completed with errors")
	}
	return nil
}

func rollbackIfNeeded(client *db.Client, active bool) {
	if !active || client == nil {
		return
	}
	_, _ = client.Execute(context.Background(), "ROLLBACK")
}

func handleRestoreMeta(ctx context.Context, client *db.Client, cfg *db.Config, singleTx bool, line string) (bool, *db.Client, error) {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return true, nil, nil
	}
	switch fields[0] {
	case `\restrict`, `\unrestrict`:
		return true, nil, nil
	case `\connect`, `\c`:
		if len(fields) < 2 {
			return true, nil, fmt.Errorf("\\connect missing database name")
		}
		if singleTx {
			return true, nil, fmt.Errorf("\\connect is not supported with --single-transaction")
		}
		targetDB := strings.Trim(fields[1], `"`)
		closeClient(client)
		cfg.Database = targetDB
		nextClient, err := db.Connect(ctx, *cfg)
		if err != nil {
			return true, nil, err
		}
		return true, nextClient, nil
	default:
		// Ignore unknown psql meta-directives (e.g. \encoding) rather than failing on SQL.
		return true, nil, nil
	}
}

func buildCopyOutSQL(table, copyFormat string, header bool, where string) (string, error) {
	qualified, err := quoteQualifiedTable(table)
	if err != nil {
		return "", err
	}
	fmtClause, err := copyFormatClause(copyFormat, header)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(where) != "" {
		return fmt.Sprintf("COPY (SELECT * FROM %s WHERE %s) TO STDOUT %s", qualified, where, fmtClause), nil
	}
	return fmt.Sprintf("COPY %s TO STDOUT %s", qualified, fmtClause), nil
}

func buildCopyInSQL(table, copyFormat string, header bool, columns string) (string, error) {
	qualified, err := quoteQualifiedTable(table)
	if err != nil {
		return "", err
	}
	fmtClause, err := copyFormatClause(copyFormat, header)
	if err != nil {
		return "", err
	}
	colList := ""
	if strings.TrimSpace(columns) != "" {
		parts := strings.Split(columns, ",")
		quoted := make([]string, 0, len(parts))
		for _, p := range parts {
			col := strings.TrimSpace(p)
			if col == "" {
				return "", fmt.Errorf("empty column name in %q", columns)
			}
			quoted = append(quoted, quoteIdent(col))
		}
		colList = " (" + strings.Join(quoted, ", ") + ")"
	}
	return fmt.Sprintf("COPY %s%s FROM STDIN %s", qualified, colList, fmtClause), nil
}

func copyFormatClause(copyFormat string, header bool) (string, error) {
	switch strings.ToLower(strings.TrimSpace(copyFormat)) {
	case "csv", "":
		if header {
			return "(FORMAT csv, HEADER true)", nil
		}
		return "(FORMAT csv)", nil
	case "tsv":
		if header {
			return "(FORMAT csv, DELIMITER E'\\t', HEADER true)", nil
		}
		return "(FORMAT csv, DELIMITER E'\\t')", nil
	case "text":
		return "(FORMAT text)", nil
	default:
		return "", fmt.Errorf("unsupported copy format %q: must be csv, tsv, or text", copyFormat)
	}
}

func quoteQualifiedTable(raw string) (string, error) {
	schema, table, err := inspect.ParseTableName(raw)
	if err != nil {
		return "", err
	}
	return quoteIdent(schema) + "." + quoteIdent(table), nil
}

func quoteIdent(ident string) string {
	return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
}
