# 2. A Go port of mongo-express as a single binary

- Status: superseded by [ADR 18](0018-purpose-and-scope.md)
- Date: 2026-12-13

## Context

mongo-express is a server-rendered Node.js admin UI for MongoDB. The goal was to
ship it as one Go binary. The first plan asked for functional parity, the
existing frontend assets and no new features.

## Decision

Rewrite it in Go with server-side rendering and all assets embedded. Use the
mongo-express specs as the reference for behaviour.

## Consequences

- Parity is no longer the goal: users, SQL and other engines, and a new UI came
  on top. Deliberate differences in behaviour are noted in `architecture.md`.
- The query parser and the document round trip had to be written anew
  (ADR 7 and 8).
