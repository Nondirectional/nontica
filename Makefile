SHELL := /bin/bash

GO ?= go
DATABASE_URL ?= postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable
DAEMON_TOKEN ?= dev-token
PORT ?= 8080

export DATABASE_URL
export DAEMON_TOKEN
export PORT

.PHONY: build build-cli test lint sqlc migrate migrate-down dev-up dev-down run-server fmt vet

## build: compile every package
build:
	$(GO) build ./...

## build-cli: build the nontica CLI binary
build-cli:
	mkdir -p bin
	$(GO) build -o bin/nontica ./cmd/nontica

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
