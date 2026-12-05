# postgres-helper-go

A statically linked Go CLI for running arbitrary SQL against a **remote** PostgreSQL
server. A single self-contained binary with no runtime dependencies and no CGO — it runs
on any machine (including bare Astra Linux / busybox-like environments).

- Module: `github.com/runalsh/postgres-helper-go`
- Go: **1.27.4**
- Driver: `github.com/jackc/pgx/v5`
- CLI: `github.com/spf13/cobra`
- Tests: `github.com/stretchr/testify` + Docker (`postgres:17-alpine`)

---

## Table of contents

1. [Features](#features)
2. [Quick start](#quick-start)
3. [Build](#build)
4. [Connection parameters](#connection-parameters)
5. [Environment variables](#environment-variables)
6. [SSL modes](#ssl-modes)
7. [Ways to pass SQL](#ways-to-pass-sql)
8. [Running a SQL file](#running-a-sql-file)
9. [Subcommands (dump, dumpall, restore, inspect, stat, isready, copy)](#subcommands)
10. [Output formats](#output-formats)
11. [Timeouts and interruption](#timeouts-and-interruption)
12. [Exit codes](#exit-codes)
13. [Examples](#examples)
14. [Dev PostgreSQL container (make pg-start / pg-stop)](#dev-postgresql-container-make-pg-start--pg-stop)
15. [Tests](#tests)
16. [CI/CD](#cicd)
17. [Project structure](#project-structure)
18. [Development](#development)
19. [Troubleshooting](#troubleshooting)

---

## Features

- Connect to a remote PostgreSQL by IP/host + port.
- Configurable SSL mode; **the default is `require-no-verify`** — TLS is mandatory,
  but the certificate signature is not verified (handy for servers with a self-signed certificate).
- Database, login, password — via flags or the `PG*` environment variables.
- Run any standard SQL: `-c`, from a file `-f` (including multi-statement), from stdin
  (pipe), or the interactive REPL `-i` (with `\l`, `\dt`, `\d`, `\du`, `\di`, `\timing`, `\?`).
- Built-in pure-Go PostgreSQL utilities: `dump`, `dumpall`, `restore` (plain SQL with `COPY FROM stdin`),
  `copy-out` / `copy-in`, `isready`, `inspect`, and `stat`.
- Three output formats: `table` (default), `json`, `csv`.
- Configurable connect and query timeouts.
- Graceful shutdown on `SIGINT`/`SIGTERM`.
- Static binary with stripped symbols (`CGO_ENABLED=0`, `-ldflags "-s -w"`).

---

## Quick start

```bash
# 1. Build
git clone github.com/runalsh/postgres-helper-go
cd postgres-helper-go
make build

# 2. Run a query
./bin/postgres-helper \
  -H 10.0.0.5 -p 5432 \
  -d appdb -U postgres -W 'secret' \
  -c "SELECT version();"
```

If the default SSL mode does not fit (for example, a server without TLS), add
`--sslmode disable`.

---

## Build

```bash
make build            # bin/postgres-helper — static, stripped
make vet              # go vet ./...
make fmt              # gofmt -s -w .
make test-unit        # unit tests (-race)
make test-integration # integration tests in Docker
make test             # everything together
make clean            # remove bin/
make help             # list targets
```

Tools can be overridden:

```bash
make build GO=/usr/local/go/bin/go VERSION=1.2.0
```

Verify the artifact:

```bash
file bin/postgres-helper
# ELF 64-bit LSB executable, x86-64, statically linked, stripped
ldd bin/postgres-helper   # -> "not a dynamic executable"
```

Build flags: `-trimpath -ldflags "-s -w -X github.com/runalsh/postgres-helper-go/cmd.Version=$(VERSION)"`.
The version comes from `git describe --tags --always --dirty`, otherwise `dev`.

---

## Connection parameters

| Flag | Short | Env | Default | Description |
| --- | --- | --- | --- | --- |
| `--host` | `-H` | `PGHOST` | `localhost` | Remote server host or IP |
| `--port` | `-p` | `PGPORT` | `5432` | Port |
| `--db` | `-d` | `PGDATABASE` | — | Database to connect to (required) |
| `--user` | `-U` | `PGUSER` | — | Login (required) |
| `--password` | `-W` | `PGPASSWORD` | — | Password |
| `--sslmode` | | `PGSSLMODE` | `require-no-verify` | SSL mode (see below) |
| `--sslrootcert` | | `PGSSLROOTCERT` | — | Path to SSL root CA certificate PEM file |
| `--query` | `-c` | | — | SQL command to run |
| `--file` | `-f` | | — | Path to a SQL file |
| `--interactive` | `-i` | | `false` | Interactive REPL |
| `--format` | | | `table` | Output format: `table`, `json`, `csv` |
| `--connect-timeout` | | | `10s` | Connection establishment timeout |
| `--query-timeout` | | | `30s` | Query execution timeout |
| `--help` | `-h` | | | Help |
| `--version` | `-v` | | | Version |

Priority: **flag > environment variable > default value**.

---

## Environment variables

Compatible with the `psql`/`libpq` scheme (partially):

| Variable | Equivalent flag |
| --- | --- |
| `PGHOST` | `--host` |
| `PGPORT` | `--port` |
| `PGDATABASE` | `--db` |
| `PGUSER` | `--user` |
| `PGPASSWORD` | `--password` |
| `PGSSLMODE` | `--sslmode` |
| `PGSSLROOTCERT` | `--sslrootcert` |

### How to set the environment variables

**Once for a single command:**

```bash
PGHOST=10.0.0.5 PGPORT=5432 PGDATABASE=appdb PGUSER=postgres PGPASSWORD='secret' \
  ./bin/postgres-helper -c "SELECT version();"
```

**Export in the current shell session:**

```bash
export PGHOST=10.0.0.5
export PGPORT=5432
export PGDATABASE=appdb
export PGUSER=postgres
export PGPASSWORD='secret'
export PGSSLMODE=require-no-verify

./bin/postgres-helper -c "SELECT now();"
# connection flags are no longer needed
```

**Permanently for a user/project:**

```bash
# ~/.bashrc or ~/.profile
cat >> ~/.bashrc <<'EOF'
export PGHOST=10.0.0.5
export PGDATABASE=appdb
export PGUSER=postgres
export PGPASSWORD='secret'
EOF
source ~/.bashrc
```

**Or right before launching from a script:**

```bash
#!/usr/bin/env bash
export PGHOST=10.0.0.5 PGDATABASE=appdb PGUSER=postgres PGPASSWORD='secret'
./bin/postgres-helper -f migrate.sql
```

Priority: **flag > environment variable > default value**.

Example without connection flags:

```bash
export PGHOST=db.example.com PGDATABASE=prod PGUSER=admin PGPASSWORD=pass
postgres-helper -c "SELECT now();"
```

---

## SSL modes

| Mode | TLS | Certificate verification | When to use |
| --- | --- | --- | --- |
| `disable` | no | — | Server without SSL, local network |
| `allow` | if the server requires it | no | Compatibility |
| `prefer` | if possible | no | Compatibility |
| `require` | yes (mandatory) | signature is NOT verified | — |
| **`require-no-verify`** (default) | yes (mandatory) | signature is NOT verified (`InsecureSkipVerify`) | Self-signed certificate on the remote server |
| `verify-ca` | yes | CA chain verification | Own CA |
| `verify-full` | yes | chain + hostname match | Production with a valid certificate |

> [!IMPORTANT]
> The `require-no-verify` default does **not protect against MITM** — the certificate is not verified.
> It is chosen only for convenience with typical self-signed remote servers.
> For secure environments, use `verify-full` with a proper CA.

Example `verify-full` (server with a valid certificate):

```bash
postgres-helper -H db.example.com -d prod -U admin -W pass \
  --sslmode verify-full -c "SELECT 1;"
```

---

## Ways to pass SQL

Source priority: `-c` → `-f` → stdin (pipe) → `-i` REPL (or when stdin is a terminal).

### 1. Command via `-c`

```bash
postgres-helper -H db -d prod -U admin -W pass -c "SELECT id, name FROM users;"
```

### 2. File via `-f`

```bash
postgres-helper -H db -d prod -U admin -W pass -f schema.sql
```

### 3. stdin (pipe)

```bash
echo "SELECT count(*) FROM users;" | postgres-helper -H db -d prod -U admin -W pass

cat dump.sql | postgres-helper -H db -d prod -U admin -W pass
```

### 4. A whole SQL file (`-f`) — in detail

Instead of a single command you can point to a **whole SQL file** (a migration, schema, dump):

```bash
postgres-helper -H db -d prod -U admin -W pass -f schema.sql
```

The file can contain **any number of statements**:

```sql
-- a comment; with a semicolon inside — does not split statements
CREATE TABLE users (
  id serial PRIMARY KEY,
  name text NOT NULL
);

INSERT INTO users (name) VALUES ('a;b'), ('c');

/* block comment */
CREATE OR REPLACE FUNCTION bump(v int) RETURNS int AS $$
BEGIN
  RETURN v + 1;
END;
$$ LANGUAGE plpgsql;

SELECT bump(41);
```

The script is correctly split into individual statements, accounting for:

- string literals `'...'` (including escaped `''`);
- quoted identifiers `"..."`;
- dollar-quoted strings `$$...$$` and `$tag$...$tag$` (function/procedure bodies);
- comments `-- ...` and `/* ... */` (including nested ones).

Each statement is executed separately and sequentially. On an error at the
N-th statement, execution stops, `statement N of M failed` is written to stderr,
and the exit code is `1`.

```bash
postgres-helper ... -f schema.sql
# OK (CREATE TABLE, rows affected: 0, ...)
# OK (INSERT 0 2, rows affected: 2, ...)
# OK (CREATE FUNCTION, rows affected: 0, ...)
#  answer
# --------
#      42
#
# (1 rows, ...)
```

Multiple statements can also be passed via `-c` and via stdin — they run the same way.

### 5. Interactive REPL (`-i`)

```bash
postgres-helper -H db -d prod -U admin -W pass -i
Connected to PostgreSQL. Enter SQL ending with ';' or type \q / exit to quit.
pg> SELECT 1;
 col
-----
   1

(1 row, 320µs)
pg> \q
```

- A statement is submitted on `;`.
- Multi-line input is supported (the prompt changes to `..>`).
- Meta-commands: `\l` (databases), `\dt` (tables), `\d <table>` (columns), `\du` (roles), `\di` (indexes), `\timing` (toggle timing), `\?` (help).
- Exit: `\q`, `exit`, `quit`, or `Ctrl-D`.

---

## Subcommands

All subcommands inherit the global connection flags (`-H`, `-p`, `-d`, `-U`, `-W`, `--sslmode`, `--sslrootcert`, `--format`, `--connect-timeout`, `--query-timeout`) and `PG*` environment variables.

### `isready` (pg_isready alternative)

Checks server readiness, primary/standby role (`pg_is_in_recovery()`), and round-trip latency.
Exit codes: `0` ready, `1` rejected (auth/DB error), `2` unreachable/timeout.

```bash
postgres-helper isready -H 10.0.0.5 -U postgres -W secret
```

### `inspect` (psql `\l`, `\dt`, `\d`, `\du`, `\di`)

```bash
postgres-helper inspect dbs -H 10.0.0.5 -U postgres -W secret
postgres-helper inspect tables -H 10.0.0.5 -d appdb -U postgres -W secret
postgres-helper inspect table users -H 10.0.0.5 -d appdb -U postgres -W secret
postgres-helper inspect roles -H 10.0.0.5 -U postgres -W secret
postgres-helper inspect indexes -H 10.0.0.5 -d appdb -U postgres -W secret
```

### `stat` (runtime diagnostics)

```bash
postgres-helper stat activity -H 10.0.0.5 -U postgres -W secret          # active sessions (--all includes idle)
postgres-helper stat locks -H 10.0.0.5 -U postgres -W secret             # blocked queries & blocking PIDs
postgres-helper stat sizes -H 10.0.0.5 -d appdb -U postgres -W secret    # table/index sizes & dead tuples
```

### `copy-out` / `copy-in` (streaming table export/import)

Streams data directly through `COPY TO STDOUT` / `COPY FROM STDIN` without buffering rows in memory:

```bash
postgres-helper copy-out -H 10.0.0.5 -d appdb -U postgres -W secret \
  -t public.users --where "active = true" -f users.csv

postgres-helper copy-in -H 10.0.0.5 -d appdb -U postgres -W secret \
  -t public.users -f users.csv
```

Supported `--copy-format`: `csv` (default), `tsv`, `text`.

### `dump` (pg_dump plain-SQL alternative)

Takes a consistent `REPEATABLE READ READ ONLY` snapshot and writes schemas, sequences, tables, data (`COPY ... FROM stdin` or `--inserts`), constraints/FKs, indexes, views, functions, and triggers:

```bash
postgres-helper dump -H 10.0.0.5 -d appdb -U postgres -W secret -f appdb.sql
postgres-helper dump -H 10.0.0.5 -d appdb -U postgres -W secret --schema-only -f schema.sql
postgres-helper dump -H 10.0.0.5 -d appdb -U postgres -W secret --inserts -t app.users -f users.sql
```

### `dumpall` (pg_dumpall plain-SQL alternative)

Dumps cluster roles (with memberships and password hashes when permitted), `CREATE DATABASE` statements, and every non-template database:

```bash
postgres-helper dumpall -H 10.0.0.5 -U postgres -W secret -f cluster.sql
postgres-helper dumpall -H 10.0.0.5 -U postgres -W secret --globals-only -f globals.sql
```

### `restore` (plain-SQL pg_restore alternative)

Restores plain-SQL dumps (including files produced by `pg_dump` / `pg_dumpall` / `postgres-helper dump`), streaming inline `COPY ... FROM stdin; ... \.` blocks via `CopyFrom` and handling `\connect`:

```bash
postgres-helper restore -H 10.0.0.5 -d appdb -U postgres -W secret --single-transaction -f appdb.sql
cat appdb.sql | postgres-helper restore -H 10.0.0.5 -d appdb -U postgres -W secret
```

> [!NOTE]
> `restore` supports plain-SQL dumps only. Binary custom/tar/directory formats (`pg_dump -Fc/-Ft/-Fd`) are not supported.

---

## Output formats

### `table` (default)

```
 id | name  | role
----+-------+-------
  1 | alice | admin
  2 | bob   | NULL

(2 rows, 1.2ms)
```

For commands without a result (DDL/DML):

```
OK (CREATE TABLE, rows affected: 0, 500µs)
OK (INSERT 0 2, rows affected: 2, 900µs)
```

### `json`

```json
{
  "columns": ["id", "active"],
  "rows": [
    { "id": 42, "active": true }
  ],
  "rows_affected": 1,
  "command_tag": "SELECT 1",
  "duration_ms": 1.234
}
```

### `csv`

```
name,role
alice,admin
bob,NULL
```

`NULL` values are shown as `NULL`; fields containing commas are escaped with quotes.

---

## Timeouts and interruption

- `--connect-timeout` (default `10s`) — bounds connection establishment.
- `--query-timeout` (default `30s`) — bounds execution of each command.
- `SIGINT` (`Ctrl-C`) / `SIGTERM` cancel the current query and close the connection.

```bash
postgres-helper -H db -d prod -U admin -W pass \
  --connect-timeout 3s --query-timeout 120s \
  -c "SELECT pg_sleep(60);"
```

---

## Exit codes

| Code | Meaning |
| --- | --- |
| `0` | Success |
| `1` | Error: invalid parameters, connection/auth error, SQL error, unreadable file (`isready`: server rejected) |
| `2` | `isready` only: server unreachable or timed out (no response) |

The tool is usable in scripts:

```bash
if postgres-helper -H db -d prod -U admin -W pass -c "SELECT 1;"; then
  echo "db ok"
else
  echo "db fail" >&2
fi
```

---

## Examples

**List tables in the database:**

```bash
postgres-helper -H 10.0.0.5 -d appdb -U postgres -W secret \
  -c "SELECT table_name FROM information_schema.tables WHERE table_schema='public' ORDER BY 1;"
```

**Server version and current database as JSON:**

```bash
postgres-helper -H 10.0.0.5 -d appdb -U postgres -W secret --format json \
  -c "SELECT version() AS version, current_database() AS db;"
```

**Export a result set to CSV:**

```bash
postgres-helper -H 10.0.0.5 -d appdb -U postgres -W secret --format csv \
  -c "SELECT * FROM users;" > users.csv
```

**Run a migration from a file:**

```bash
postgres-helper -H 10.0.0.5 -d appdb -U postgres -W secret -f migration_001.sql
```

**DDL + DML without the `-c` flag (via pipe):**

```bash
printf "CREATE TABLE t(id serial primary key, v text);\nINSERT INTO t(v) VALUES ('x');\n" \
  | postgres-helper -H 10.0.0.5 -d appdb -U postgres -W secret
```

**Server health check:**

```bash
postgres-helper -H 10.0.0.5 -d appdb -U postgres -W secret \
  --connect-timeout 2s -c "SELECT 1;" >/dev/null && echo UP || echo DOWN
```

## Dev PostgreSQL container (make pg-start / pg-stop)

For manual testing of the tool, the repository ships Makefile targets that bring up a
local PostgreSQL in Docker with a **self-signed SSL certificate**
(matching the default `sslmode=require-no-verify`):

```bash
make pg-start
```

The command generates certificates (`.pgcerts/`), starts the container
`pg-helper-dev` with the volume `pg-helper-dev-data`, and prints the credentials and
connection parameters:

```text
=== PostgreSQL dev container is running ===
  Container : pg-helper-dev
  Image     : postgres:17-alpine
  Host      : 127.0.0.1
  Port      : 55432
  Database  : helperdb
  User      : helper
  Password  : helperpass123
  SSL mode  : require-no-verify (self-signed certificate)

  Connection string: postgres://helper:helperpass123@127.0.0.1:55432/helperdb?sslmode=require-no-verify

  Example (flags):
    ./bin/postgres-helper -H 127.0.0.1 -p 55432 -d helperdb -U helper -W helperpass123 -c "SELECT version();"
  Example (env):
    PGHOST=127.0.0.1 PGPORT=55432 PGDATABASE=helperdb PGUSER=helper PGPASSWORD=helperpass123 ./bin/postgres-helper -c "SELECT 1;"
```

Stop and fully clean up (the container is removed, the **data volume is removed**,
the **docker image is kept**):

```bash
make pg-stop
```

```text
Container pg-helper-dev stopped, volume pg-helper-dev-data removed. Image postgres:17-alpine kept.
```

The parameters can be overridden:

```bash
make pg-start PG_PORT=6000 PG_USER=myuser PG_PASSWORD=mypass PG_DB=mydb
```

| Variable | Default | Description |
| --- | --- | --- |
| `PG_CONTAINER` | `pg-helper-dev` | Container name |
| `PG_IMAGE` | `postgres:17-alpine` | Docker image |
| `PG_PORT` | `55432` | Published port on 127.0.0.1 |
| `PG_USER` | `helper` | User |
| `PG_PASSWORD` | `helperpass123` | Password |
| `PG_DB` | `helperdb` | Database |
| `PG_VOLUME` | `pg-helper-dev-data` | Named volume (removed by `pg-stop`) |
| `PG_CERTS_DIR` | `.pgcerts` | Certificate directory |

---

## Tests

### Unit tests (`make test-unit`)

They cover:

- configuration validation (empty host/db/user, invalid port, invalid sslmode);
- connection-string assembly (escaping special characters in the password, `sslmode`, `connect_timeout`);
- `tls.Config` setup (`InsecureSkipVerify` for `require-no-verify`, no TLS for `disable`);
- output formatters (`table`, `json`, `csv`, commands without rows);
- flag parsing, reading env defaults (`PGHOST`, `PGPORT`, `PGDATABASE`, `PGUSER`, `PGPASSWORD`, `PGSSLMODE`, `PGSSLROOTCERT`), invalid `PGPORT`, mutually exclusive `-c`/`-f`/`-i`;
- errors before connecting: a nonexistent SQL file, empty stdin, comments-only script;
- splitting scripts into statements (`internal/sqlsplit`): string literals, `''`, `E'...'`, quotes, dollar-quoted strings (`$1$` excluded), comments, nested block comments, `COPY ... FROM stdin` (`SplitScript`), REPL `IsComplete`;
- `internal/dump` SQL literal escaping & table filter parsing, `internal/inspect` table name parsing, `isready` exit codes.

### Integration tests (`make test-integration`)

They bring up real `postgres:17-alpine` containers through the Docker CLI and drive the
compiled binary end-to-end across 22 scenarios (split into `connection_ssl_test.go`,
`query_script_test.go`, `ops_inspect_test.go`, and `dump_restore_test.go`):

1. TLS `require-no-verify` against a server with a self-signed certificate.
2. `verify-full` correctly rejects a self-signed certificate.
3. Full cycle CREATE → INSERT (stdin) → SELECT (`table`/`csv`/`json`) → UPDATE (`-f`) → REPL (`-i`) → invalid SQL error → DROP.
4. `--sslmode disable` against a server without TLS.
5. Wrong password → authentication error, non-zero exit code.
6. Connection refused (closed port) → connection error.
7. Multi-statement SQL file: DDL + DML + a `plpgsql` function (dollar-quoted) + SELECT — all statements run.
8. Several statements in a single `-c`.
9. A nonexistent file in `-f` → error before any connection attempt.
10. Connecting entirely via environment variables (`PGHOST/PGPORT/PGDATABASE/PGUSER/PGPASSWORD/PGSSLMODE`).
11. A flag overrides env (`-d` beats `PGDATABASE`).
12. Mid-script failure stops at `statement N of M failed` while preserving prior committed statements.
13. Comments-only SQL file fails with `no executable statements`.
14. `--query-timeout` cancels long queries (`pg_sleep`) with deadline exceeded.
15. Default `require-no-verify` fails against a non-SSL server.
16. Nonexistent database fails with `does not exist`.
17. `isready` exit codes: `0` (ready), `1` (bad password), `2` (closed port).
18. `inspect` (`dbs`, `tables`, `table`, `roles`, `indexes`), `stat` (`activity`, `sizes`), and REPL meta-commands (`\?`, `\timing`, `\l`, `\dt`, `\d`, `\du`, `\di`).
19. `copy-out` (`--where`) → `copy-in` round-trip.
20. `restore --single-transaction` on a real `pg_dump` output produced inside the container.
21. `dump` → `restore` full round-trip (schemas, sequences, FKs, indexes, views, functions, `--inserts`).
22. `dumpall` (`--globals-only` and multi-database cluster dump with `\connect`).

Requirements: a reachable Docker daemon and the ability to pull the `postgres:17-alpine` image.
The tests are guarded by the `integration` build tag, so `go test ./...` does not touch them.

```bash
make test-integration
# or directly
go test -v -tags=integration ./tests/integration/...
```

---

## CI/CD

GitHub Actions workflows live in `.github/workflows/`:

- **`ci.yml`** — on push/PR to `main`/`master`/`develop`: format check (`gofmt -s`),
  `go vet`, `go mod verify`, unit tests (`-race` + coverage), Docker integration tests,
  and a cross-platform static build (linux amd64/386/arm64, darwin amd64/arm64,
  windows amd64/386/arm64).
- **`release.yml`** — on a `v*` tag: runs unit + integration tests as a gate, builds
  static archives for every platform, generates `checksums.txt` (SHA-256), and publishes
  a GitHub Release.

Dependency updates are automated via `.github/dependabot.yml` (weekly PRs for `gomod`
and `github-actions`).

To cut a release:

```bash
git tag v1.0.0
git push origin v1.0.0
```

---

## Project structure

```
postgres-helper-go/
├── main.go                          # entrypoint: cmd.NewRootCmd().Execute()
├── cmd/
│   ├── root.go                      # cobra root command, persistent flags, REPL, signal handling
│   ├── commands.go                  # isready, inspect, stat, REPL meta-commands
│   ├── copy_restore.go              # copy-out, copy-in, restore subcommands
│   ├── dump.go                      # dump, dumpall subcommands
│   ├── exit.go                      # custom exit codes (0/1/2 for isready)
│   └── root_test.go                 # CLI unit tests
├── internal/
│   ├── db/
│   │   ├── config.go                # Config, SSLMode, BuildConnString, BuildPgxConfig
│   │   ├── config_test.go
│   │   ├── client.go                # pgx client, Connect/Ping/Execute/CopyTo/CopyFrom
│   │   └── ...
│   ├── dump/
│   │   ├── dump.go                  # plain-SQL database & cluster dump generator
│   │   └── dump_test.go
│   ├── inspect/
│   │   ├── inspect.go               # pg_catalog / pg_stat queries & readiness check
│   │   └── inspect_test.go
│   ├── output/
│   │   ├── formatter.go             # table/json/csv
│   │   └── formatter_test.go
│   └── sqlsplit/
│       ├── sqlsplit.go              # SQL script & COPY FROM stdin splitter + IsComplete
│       └── sqlsplit_test.go
├── tests/
│   └── integration/
│       ├── helpers_test.go              # Docker container & TLS helpers (tag: integration)
│       ├── connection_ssl_test.go       # SSL, auth, env, connection tests
│       ├── query_script_test.go         # SQL execution, file scripts, formats, timeouts
│       ├── ops_inspect_test.go          # isready, inspect, stat, REPL meta-commands
│       └── dump_restore_test.go         # copy-out, copy-in, restore, dump, dumpall
├── Makefile
├── go.mod / go.sum
└── README.md
```

Execution flow:

```
main.go
  └─ cmd.NewRootCmd()            // parse flags/env
       └─ run()                  // validate → signals → connect
            └─ db.Connect()      // pgx, TLS per sslmode
                 ├─ executeScript()   // -c / -f / stdin: sqlsplit → each statement separately
                 │    └─ output.WriteResult()  // table/json/csv
                 └─ runREPL()        // -i
```

---

## Development

```bash
git clone github.com/runalsh/postgres-helper-go
cd postgres-helper-go

# format + check
make fmt
make vet

# quick unit test run
go test ./...

# a single test
go test -run TestBuildConnString ./internal/db/ -v

# an integration test
go test -v -tags=integration -run TestIntegration_SSLRequireNoVerify ./tests/integration/
```

Adding a new output format: implement a writer in `internal/output/formatter.go`
and register the value in `Format` + `ParseFormat`. Adding a new SSL mode:
a constant in `internal/db/config.go` + a branch in `BuildPgxConfig`/`isValidSSLMode`.
New statement types for script splitting go in `internal/sqlsplit/sqlsplit.go`.

---

## Troubleshooting

| Symptom | Cause / fix |
| --- | --- |
| `database name is required` | `-d`/`PGDATABASE` is not set. |
| `user is required` | `-U`/`PGUSER` is not set. |
| `invalid sslmode "..."` | Typo in `--sslmode`; see the table above for valid values. |
| `connect to postgres ...` + `connection refused` | Wrong host/port, or the server is not listening; check the firewall. |
| `password authentication failed` | Wrong login/password. |
| `x509: certificate signed by unknown authority` | You use `verify-ca`/`verify-full` with a self-signed cert. Use `require-no-verify` or pass a proper CA. |
| `no SQL provided` | Neither `-c`, nor `-f`, nor a pipe, nor `-i` — nothing to execute was given. |
| `SQL script contains no executable statements` | The file/`-c`/stdin contains only comments and blank lines. |
| `statement N of M failed: ...` | Error at the N-th statement of a multi-statement script; execution stopped. |
| `read SQL file "...": no such file` | Wrong path in `-f`. |
| Empty JSON/CSV for DDL | Expected: the command has no result rows, only the tag/row count is printed. |
| `ldd` says "not a dynamic executable" | This is correct — the binary is static. |

Logs and errors go to stderr; useful data (query results, the REPL) goes to stdout,
so output redirection is safe.
