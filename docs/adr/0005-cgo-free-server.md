# 5. The server is pure Go

- Status: accepted
- Date: 2026-12-13

## Context

A single binary that cross-compiles needs libraries without C code.

## Decision

The server builds with `CGO_ENABLED=0`: pure-Go drivers only (also SQLite,
`modernc.org/sqlite`) and bbolt for own data. cgo is allowed only in the Linux
desktop window (ADR 16). CI checks that the server does not depend on the
desktop toolkit.

## Consequences

- Releases for six platforms come from one Linux runner; the container is small.
- An engine without a pure-Go driver or a plain network protocol cannot be added.
