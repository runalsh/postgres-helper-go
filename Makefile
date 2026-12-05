BINARY_NAME := postgres-helper
BUILD_DIR := bin
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
LDFLAGS := -s -w -X github.com/runalsh/postgres-helper-go/cmd.Version=$(VERSION)

GO ?= go
CGO_ENABLED ?= 0

# --- Dev PostgreSQL container (make pg-start / make pg-stop) ---
PG_CONTAINER ?= pg-helper-dev
PG_IMAGE     ?= postgres:17-alpine
PG_PORT      ?= 55432
PG_USER      ?= helper
PG_PASSWORD  ?= helperpass123
PG_DB        ?= helperdb
PG_VOLUME    ?= pg-helper-dev-data
PG_CERTS_DIR ?= .pgcerts

.PHONY: all build test test-unit test-integration vet fmt clean help pg-start pg-stop

all: build

help: ## Show available targets
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-18s %s\n", $$1, $$2}'

build: ## Build statically linked stripped binary
	@mkdir -p $(BUILD_DIR)
	CGO_ENABLED=$(CGO_ENABLED) $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BUILD_DIR)/$(BINARY_NAME) .

test: test-unit test-integration ## Run all unit and integration tests

test-unit: ## Run unit tests
	$(GO) test -v -race ./...

test-integration: ## Run Docker-based integration tests
	$(GO) test -v -tags=integration ./tests/integration/...

vet: ## Run go vet
	$(GO) vet ./...

fmt: ## Format Go source files
	gofmt -s -w .

clean: ## Remove build artifacts
	rm -rf $(BUILD_DIR)

pg-start: ## Start dev PostgreSQL container with self-signed SSL certs and print credentials
	@mkdir -p $(PG_CERTS_DIR)
	@openssl req -x509 -newkey rsa:2048 -keyout $(PG_CERTS_DIR)/server.key \
		-out $(PG_CERTS_DIR)/server.crt -days 30 -nodes \
		-subj "/CN=localhost" >/dev/null 2>&1 || (echo "openssl failed"; exit 1)
	@docker rm -f $(PG_CONTAINER) >/dev/null 2>&1 || true
	@docker run -d --name $(PG_CONTAINER) \
		-e POSTGRES_USER=$(PG_USER) \
		-e POSTGRES_PASSWORD=$(PG_PASSWORD) \
		-e POSTGRES_DB=$(PG_DB) \
		-p 127.0.0.1:$(PG_PORT):5432 \
		-v $(PG_VOLUME):/var/lib/postgresql/data \
		-v $(PG_CERTS_DIR)/server.crt:/certs/server.crt:ro \
		-v $(PG_CERTS_DIR)/server.key:/certs/server.key:ro \
		$(PG_IMAGE) sh -c 'cp /certs/server.crt /var/lib/postgresql/server.crt && cp /certs/server.key /var/lib/postgresql/server.key && chown postgres:postgres /var/lib/postgresql/server.crt /var/lib/postgresql/server.key && chmod 600 /var/lib/postgresql/server.key && chmod 644 /var/lib/postgresql/server.crt && exec docker-entrypoint.sh postgres -c ssl=on -c ssl_cert_file=/var/lib/postgresql/server.crt -c ssl_key_file=/var/lib/postgresql/server.key'
	@echo "Waiting for PostgreSQL to become ready..."
	@for i in $$(seq 1 30); do \
		if docker exec $(PG_CONTAINER) pg_isready -U $(PG_USER) -d $(PG_DB) -q; then \
			echo "PostgreSQL is ready after $$i second(s)."; break; \
		fi; \
		sleep 1; \
	done
	@echo ""
	@echo "=== PostgreSQL dev container is running ==="
	@echo "  Container : $(PG_CONTAINER)"
	@echo "  Image     : $(PG_IMAGE)"
	@echo "  Host      : 127.0.0.1"
	@echo "  Port      : $(PG_PORT)"
	@echo "  Database  : $(PG_DB)"
	@echo "  User      : $(PG_USER)"
	@echo "  Password  : $(PG_PASSWORD)"
	@echo "  SSL mode  : require-no-verify (self-signed certificate)"
	@echo ""
	@echo "  Connection string: postgres://$(PG_USER):$(PG_PASSWORD)@127.0.0.1:$(PG_PORT)/$(PG_DB)?sslmode=require-no-verify"
	@echo ""
	@echo "  Example (flags):"
	@echo "    ./bin/postgres-helper -H 127.0.0.1 -p $(PG_PORT) -d $(PG_DB) -U $(PG_USER) -W $(PG_PASSWORD) -c \"SELECT version();\""
	@echo "  Example (env):"
	@echo "    PGHOST=127.0.0.1 PGPORT=$(PG_PORT) PGDATABASE=$(PG_DB) PGUSER=$(PG_USER) PGPASSWORD=$(PG_PASSWORD) ./bin/postgres-helper -c \"SELECT 1;\""
	@echo ""

pg-stop: ## Stop dev PostgreSQL container and remove its data volume (image is kept)
	@docker rm -f $(PG_CONTAINER) >/dev/null 2>&1 || echo "Container $(PG_CONTAINER) not running, nothing to stop."
	@docker volume rm $(PG_VOLUME) >/dev/null 2>&1 || echo "Volume $(PG_VOLUME) not found, nothing to clean."
	@echo "Container $(PG_CONTAINER) stopped, volume $(PG_VOLUME) removed. Image $(PG_IMAGE) kept."
