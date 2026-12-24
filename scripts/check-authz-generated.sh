#!/usr/bin/env bash
set -euo pipefail
TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/opencc-authz.XXXXXX")"
trap 'rm -rf "$TMP_DIR"' EXIT
go run ./internal/authz/gen "$TMP_DIR/catalog_gen.go" "$TMP_DIR/authzCatalog.ts"
diff -u internal/authz/catalog_gen.go "$TMP_DIR/catalog_gen.go"
diff -u web/src/generated/authzCatalog.ts "$TMP_DIR/authzCatalog.ts"
