# 7. Own parser for mongo-shell syntax

- Status: accepted
- Date: 2026-12-13

## Context

Users type mongo-shell syntax in queries and documents. The options were an
embedded JavaScript engine (goja) or an own parser.

## Decision

An own recursive-descent parser (`internal/query`). Nothing is evaluated.

## Consequences

- No JavaScript sandbox to secure.
- Only the listed constructors and literals work; new syntax has to be added.
  The parser is fuzzed and its nesting depth capped.
