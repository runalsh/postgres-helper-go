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
	"github.com/runalsh/postgres-helper-go/internal/dump"
)

func newDumpCmd(opts *cliOptions) *cobra.Command {
	var (
		filePath   string
		schemaOnly bool
		dataOnly   bool
		inserts    bool
		clean      bool
		ifExists   bool
		tables     []string
		schemas    []string
	)

	cmd := &cobra.Command{
		Use:   "dump",
		Short: "Dump a PostgreSQL database to a plain-SQL script (pg_dump alternative)",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDump(cmd.Context(), *opts, filePath, dump.Options{
				SchemaOnly: schemaOnly,
				DataOnly:   dataOnly,
				Inserts:    inserts,
				Clean:      clean,
				IfExists:   ifExists,
				Tables:     tables,
				Schemas:    schemas,
			}, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}

	flags := cmd.Flags()
	flags.StringVarP(&filePath, "file", "f", "", "Output SQL file path (defaults to stdout)")
	flags.BoolVar(&schemaOnly, "schema-only", false, "Dump only DDL, no data")
	flags.BoolVar(&dataOnly, "data-only", false, "Dump only data, no DDL")
	flags.BoolVar(&inserts, "inserts", false, "Dump data as INSERT statements instead of COPY")
	flags.BoolVar(&clean, "clean", false, "Include DROP TABLE statements before CREATE")
	flags.BoolVar(&ifExists, "if-exists", false, "Use IF EXISTS with DROP statements")
	flags.StringSliceVarP(&tables, "table", "t", nil, "Dump only specified table(s) (table or schema.table)")
	flags.StringSliceVarP(&schemas, "schema", "n", nil, "Dump only specified schema(s)")
	cmd.MarkFlagsMutuallyExclusive("schema-only", "data-only")

	return cmd
}

func newDumpAllCmd(opts *cliOptions) *cobra.Command {
	var (
		filePath    string
		globalsOnly bool
		rolesOnly   bool
		inserts     bool
		clean       bool
		ifExists    bool
	)

	cmd := &cobra.Command{
		Use:   "dumpall",
		Short: "Dump all databases and global objects to a plain-SQL script (pg_dumpall alternative)",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDumpAll(cmd.Context(), *opts, filePath, dump.DumpAllOptions{
				GlobalsOnly: globalsOnly,
				RolesOnly:   rolesOnly,
				Inserts:     inserts,
				Clean:       clean,
				IfExists:    ifExists,
			}, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}

	flags := cmd.Flags()
	flags.StringVarP(&filePath, "file", "f", "", "Output SQL file path (defaults to stdout)")
	flags.BoolVar(&globalsOnly, "globals-only", false, "Dump only global objects (roles and databases)")
	flags.BoolVar(&rolesOnly, "roles-only", false, "Dump only roles")
	flags.BoolVar(&inserts, "inserts", false, "Dump data as INSERT statements instead of COPY")
	flags.BoolVar(&clean, "clean", false, "Include DROP statements before CREATE")
	flags.BoolVar(&ifExists, "if-exists", false, "Use IF EXISTS with DROP statements")
	cmd.MarkFlagsMutuallyExclusive("globals-only", "roles-only")

	return cmd
}

func runDump(
	ctx context.Context,
	opts cliOptions,
	filePath string,
	dumpOpts dump.Options,
	out io.Writer,
	errOut io.Writer,
) error {
	if opts.portErr != nil {
		return opts.portErr
	}
	cfg, err := buildDBConfig(opts)
	if err != nil {
		return err
	}

	dst := out
	if strings.TrimSpace(filePath) != "" {
		f, createErr := os.Create(filePath)
		if createErr != nil {
			return fmt.Errorf("create dump file %q: %w", filePath, createErr)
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

	if err := dump.Database(qCtx, client, dst, dumpOpts); err != nil {
		return err
	}
	if strings.TrimSpace(filePath) != "" {
		_, _ = fmt.Fprintf(errOut, "Dump written to %s\n", filePath)
	}
	return nil
}

func runDumpAll(
	ctx context.Context,
	opts cliOptions,
	filePath string,
	dumpOpts dump.DumpAllOptions,
	out io.Writer,
	errOut io.Writer,
) error {
	if opts.portErr != nil {
		return opts.portErr
	}
	if strings.TrimSpace(opts.database) == "" {
		opts.database = "postgres"
	}
	cfg, err := buildDBConfig(opts)
	if err != nil {
		return err
	}

	dst := out
	if strings.TrimSpace(filePath) != "" {
		f, createErr := os.Create(filePath)
		if createErr != nil {
			return fmt.Errorf("create cluster dump file %q: %w", filePath, createErr)
		}
		defer func() { _ = f.Close() }()
		dst = f
	}

	sigCtx, stop := signal.NotifyContext(ctxOrBackground(ctx), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	qCtx, cancel := withTimeout(sigCtx, opts.queryTimeout)
	defer cancel()

	if err := dump.Cluster(qCtx, cfg, dst, dumpOpts); err != nil {
		return err
	}
	if strings.TrimSpace(filePath) != "" {
		_, _ = fmt.Fprintf(errOut, "Cluster dump written to %s\n", filePath)
	}
	return nil
}
