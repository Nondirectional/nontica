SHELL := /bin/bash

GO ?= go
DATABASE_URL ?= postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable
DAEMON_TOKEN ?= dev-token
PORT ?= 8080

# 版本注入（12-09-release-version-foundation）：唯一来源是 git tag（x.y.z，无 v 前缀）。
# --exact-match：HEAD 不在 tag 上 → git describe 失败 → dev；--dirty：工作区有未提交
# 改动 → 输出带 -dirty 后缀（退出码仍为 0）。grep -v 把带 -dirty 的行滤空使管道失败，
# 三种「非发布」情形（无 tag / 距 tag 有 commit / dirty）统一输出 dev。
# 注意：这里不能写 case（case 分支的 ) 会提前终止 make 的 $(shell) 函数）。
# COMMIT 独立记录构建来源；?= 允许无 git 环境覆盖：make build-cli VERSION=0.2.0
VERSION ?= $(shell git describe --tags --exact-match --dirty 2>/dev/null | grep -v -- '-dirty$$' || echo dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS := -X nontica/internal/version.Version=$(VERSION) -X nontica/internal/version.Commit=$(COMMIT)

# 所有 go build 统一带上 ldflags（test/vet 不带，测试里 Version 保持 dev）
GOBUILD := $(GO) build -ldflags '$(LDFLAGS)'

export DATABASE_URL
export DAEMON_TOKEN
export PORT

.PHONY: version build build-cli build-server build-migrate build-desktop desktop-dev desktop-dist test lint sqlc migrate migrate-down dev-up dev-down run-server fmt vet deploy-setup deploy deploy-daemon

## version: print the version the next build would embed
version:
	@echo $(VERSION)

## build: compile every package
build:
	$(GOBUILD) ./...

## build-cli: build the nontica CLI binary
build-cli:
	mkdir -p bin
	$(GOBUILD) -o bin/nontica ./cmd/nontica

## build-server: build the HTTP/WS server binary
build-server:
	mkdir -p bin
	$(GOBUILD) -o bin/nontica-server ./cmd/server

## build-migrate: build the migration runner binary
build-migrate:
	mkdir -p bin
	$(GOBUILD) -o bin/nontica-migrate ./cmd/migrate

## build-desktop: build the three binaries the desktop app needs
build-desktop:
	mkdir -p desktop/bin
	$(GOBUILD) -o desktop/bin/nontica-server ./cmd/server
	$(GOBUILD) -o desktop/bin/nontica ./cmd/nontica
	$(GOBUILD) -o desktop/bin/nontica-migrate ./cmd/migrate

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
