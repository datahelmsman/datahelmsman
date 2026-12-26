# 15. Support wire-compatible servers through existing kinds

- Status: accepted
- Date: 2026-12-17

## Context

Many servers speak the protocol of PostgreSQL, MySQL, MongoDB or Redis.

## Decision

Use the existing kind where the server works with it (CockroachDB, YugabyteDB,
TimescaleDB, TiDB, Percona, FerretDB, Valkey). Add an own dialect only where the
catalogs differ (QuestDB, H2). Couchbase is spoken to over plain HTTP without
an SDK.

## Consequences

- Broad coverage with little code.
- Each claimed server needs its own compatibility test; how far each engine is
  supported is still to be defined for the beta.
