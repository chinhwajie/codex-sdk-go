.DEFAULT_GOAL := help

CODEX ?= codex
GO ?= go
PYTHON ?= python3
SCHEMA_DIR ?= schema

ENSURE_CODEX = "$(PYTHON)" internal/codegen/ensure_codex.py --codex "$(CODEX)"
CODEGEN = "$(PYTHON)" internal/codegen/generate.py --schema-dir "$(SCHEMA_DIR)"

.PHONY: help ensure-codex export-schema generate-types generate-method-names generate-bindings generate regenerate check

help:
	@printf '%s\n' \
		'make ensure-codex           Check or install Codex CLI for the host OS and architecture' \
		'make export-schema           Export the full app-server contract, including experimental APIs' \
		'make generate-types         Generate Go types from the schema bundle' \
		'make generate-method-names Generate Go method constants from the four RPC schemas' \
		'make generate-bindings      Generate Go client methods and server parameter decoders' \
		'make generate              Run all three Go generation steps from the existing contract' \
		'make check                 Check generated code, run race tests and go vet' \
		'make regenerate            Export the contract, generate Go code, and run checks'

ensure-codex:
	$(ENSURE_CODEX)

export-schema:
	codex_cli=$$($(ENSURE_CODEX)) && \
		mkdir -p "$(SCHEMA_DIR)" && \
		"$$codex_cli" app-server generate-json-schema --experimental --out "$(SCHEMA_DIR)" && \
		version=$$("$$codex_cli" --version) && \
		printf '%s\n' "$$version" > "$(SCHEMA_DIR)/CODEX_VERSION"

generate-types:
	$(CODEGEN) types

generate-method-names:
	$(CODEGEN) method-names

generate-bindings:
	$(CODEGEN) bindings

generate: generate-types generate-method-names generate-bindings

check:
	$(CODEGEN) --check
	"$(GO)" test -race ./...
	"$(GO)" vet ./...

regenerate:
	$(MAKE) export-schema
	$(MAKE) generate
	$(MAKE) check
