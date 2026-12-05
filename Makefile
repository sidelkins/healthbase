# Tool versions. Go, sqlc and golangci-lint run from Docker images when they
# are not installed locally, so `make test` works with only Docker.
GO_VERSION   := 1.27
SQLC_VERSION := 1.31.1
LINT_VERSION := v2.15.0
GO_LICENSES  := github.com/google/go-licenses/v2@v2.0.1

# Licenses compatible with AGPL-3.0-or-later that dependencies may use.
ALLOWED_LICENSES := MIT,ISC,BSD-2-Clause,BSD-3-Clause,Apache-2.0,MPL-2.0,Zlib
# Modules go-licenses cannot classify, each checked by hand (see THIRD_PARTY_LICENSES.md):
# github.com/segmentio/asm is MIT-0 (MIT No Attribution).
LICENSES_IGNORE := --ignore github.com/sidelkins/healthbase --ignore github.com/segmentio/asm

# deploy/docker-compose.override.yml (gitignored) holds local deployment
# details such as reverse proxy labels; it is used when present.
COMPOSE := docker compose -f deploy/docker-compose.yml \
	$(if $(wildcard deploy/docker-compose.override.yml),-f deploy/docker-compose.override.yml)
UID     := $(shell id -u)
GID     := $(shell id -g)
TTY     := $(shell [ -t 0 ] && echo -it)

DOCKER_RUN = docker run --rm --init $(TTY) -u $(UID):$(GID) \
	-e HOME=/tmp -e GOPATH=/src/.cache/gopath -e GOCACHE=/src/.cache/go-build \
	-e GOLANGCI_LINT_CACHE=/src/.cache/golangci-lint -e GOFLAGS=-modcacherw \
	$(DOCKER_ARGS) -v $(CURDIR):/src -w /src

ifeq ($(shell command -v go 2>/dev/null),)
GO = $(DOCKER_RUN) golang:$(GO_VERSION) go
else
GO = go
endif

ifeq ($(shell command -v golangci-lint 2>/dev/null),)
LINT = $(DOCKER_RUN) golangci/golangci-lint:$(LINT_VERSION) golangci-lint
else
LINT = golangci-lint
endif

.PHONY: help run test lint fmt sqlc build up down logs hashpw licenses clean

help: ## List targets
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-10s %s\n", $$1, $$2}'

run: export HEALTHBASE_DB_PATH ?= .dev/healthbase.db
run: export HEALTHBASE_LISTEN ?= :8080
run: export LOG_LEVEL ?= debug
run: DOCKER_ARGS = -p 127.0.0.1:8080:8080 -e HEALTHBASE_DB_PATH -e HEALTHBASE_LISTEN -e LOG_LEVEL \
	-e HEALTHBASE_TOKENS -e HEALTHBASE_ADMIN_PASSWORD_HASH -e HEALTHBASE_SESSION_SECRET -e TZ
run: | .cache ## Run the server locally on :8080 (database in .dev/)
	@mkdir -p .dev
	$(GO) run ./cmd/healthbased serve

test: | .cache ## Run all tests with the race detector
	$(GO) test -race -count=1 ./...

lint: | .cache ## Run golangci-lint
	$(LINT) run ./...

fmt: | .cache ## Format code
	$(LINT) fmt ./...

sqlc: ## Regenerate internal/db from migrations and queries
	docker run --rm -u $(UID):$(GID) -v $(CURDIR):/src -w /src sqlc/sqlc:$(SQLC_VERSION) generate
	@for f in internal/db/sqlc.go internal/db/models.go internal/db/*.sql.go; do \
		grep -q SPDX-License-Identifier $$f || sed -i '1i // SPDX-License-Identifier: AGPL-3.0-or-later\n' $$f; \
	done

build: | .cache ## Build bin/healthbased (static, CGO disabled)
	$(GO) build -trimpath -ldflags "-s -w -X main.version=$$(git describe --tags --always --dirty 2>/dev/null || echo dev)" \
		-o bin/healthbased ./cmd/healthbased

up: deploy/.env ## Build and start the Docker Compose stack
	@mkdir -p deploy/data
	HEALTHBASE_VERSION=$$(git describe --tags --always --dirty 2>/dev/null || echo dev) $(COMPOSE) up -d --build

down: ## Stop the Docker Compose stack
	$(COMPOSE) down

logs: ## Follow the service logs
	$(COMPOSE) logs -f

hashpw: deploy/.env ## Hash an admin password for HEALTHBASE_ADMIN_PASSWORD_HASH
	$(COMPOSE) run --rm healthbased hashpw

licenses: | .cache ## Fail on dependency licenses not compatible with AGPL; print the list
	$(GO) run $(GO_LICENSES) check ./... $(LICENSES_IGNORE) --allowed_licenses=$(ALLOWED_LICENSES)
	$(GO) run $(GO_LICENSES) report ./... $(LICENSES_IGNORE)

clean: ## Remove build output and caches
	rm -rf bin .dev .cache

deploy/.env:
	cp deploy/.env.example deploy/.env
	@echo "Created deploy/.env from the example; edit HEALTHBASE_TOKENS before exposing the service."

.cache:
	@mkdir -p .cache
