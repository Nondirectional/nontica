SHELL := /bin/bash

GO ?= go
DATABASE_URL ?= postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable
DAEMON_TOKEN ?= dev-token
PORT ?= 8080

export DATABASE_URL
export DAEMON_TOKEN
export PORT

.PHONY: build build-cli build-server build-migrate build-desktop desktop-dev desktop-dist test lint sqlc migrate migrate-down dev-up dev-down run-server fmt vet deploy-setup deploy deploy-daemon

## build: compile every package
build:
	$(GO) build ./...

## build-cli: build the nontica CLI binary
build-cli:
	mkdir -p bin
	$(GO) build -o bin/nontica ./cmd/nontica

## build-server: build the HTTP/WS server binary
build-server:
	mkdir -p bin
	$(GO) build -o bin/nontica-server ./cmd/server

## build-migrate: build the migration runner binary
build-migrate:
	mkdir -p bin
	$(GO) build -o bin/nontica-migrate ./cmd/migrate

## build-desktop: build the three binaries the desktop app needs
build-desktop:
	mkdir -p desktop/bin
	$(GO) build -o desktop/bin/nontica-server ./cmd/server
	$(GO) build -o desktop/bin/nontica ./cmd/nontica
	$(GO) build -o desktop/bin/nontica-migrate ./cmd/migrate

## desktop-dev: run the desktop app in dev mode
desktop-dev:
	pnpm -C desktop dev

## desktop-dist: package the desktop app
desktop-dist:
	pnpm -C desktop dist

## test: run the test suite
test:
	$(GO) test ./...

## vet: run go vet
vet:
	$(GO) vet ./...

## lint: run golangci-lint
lint:
	golangci-lint run

## sqlc: regenerate pkg/db/generated from pkg/db/queries
sqlc:
	sqlc generate

## migrate: apply pending up migrations
migrate:
	$(GO) run ./cmd/migrate

## migrate-down: roll back the latest migration
migrate-down:
	$(GO) run ./cmd/migrate -down

## dev-up: start local Postgres on :5433
dev-up:
	docker compose -f deploy/docker-compose.yml up -d

## dev-down: stop local Postgres
dev-down:
	docker compose -f deploy/docker-compose.yml down

## run-server: start the HTTP server
run-server:
	$(GO) run ./cmd/server

## fmt: format Go sources
fmt:
	$(GO) fmt ./...

## deploy-setup: 首次在服务器上生成 /opt/nontica/.env 并回显一次性 token
deploy-setup:
	./scripts/deploy.sh setup-remote

## deploy: 交叉编译 → rsync 服务器 → compose up → Caddy 同步 → 健康验证（幂等）
## 交叉编译（含 go PATH 自愈）由 scripts/deploy.sh 完成，本目标只做转发，不重复编译
deploy:
	./scripts/deploy.sh deploy

## deploy-daemon: 交叉编译 cmd/nontica → 上传 DAEMON_HOST → sha256 校验 → 备份 → restart → 等 daemon registered
## 目标机从 deploy/.deploy.local 的 DAEMON_HOST 读取；回滚：ROLLBACK=previous make deploy-daemon
deploy-daemon:
	./scripts/deploy.sh deploy-daemon
