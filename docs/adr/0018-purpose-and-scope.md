# 18. One simple tool for the data a developer works with

- Status: accepted
- Date: 2026-12-26
- Supersedes: [ADR 2](0002-go-single-binary-port.md) (parity with mongo-express
  as the goal; the Go single binary itself stays)

## Context

The project started as a port of mongo-express and has grown far beyond it, to
many engines. Its purpose was not written down.

## Decision

DataHelmsman covers the basics (browse, filter, create, change, delete, copy
between stages) for the data sources a backend developer works with, in one
layout. See [vision](../vision.md). The desktop app has priority over the
server. The beta focuses on MongoDB, PostgreSQL, MySQL, SQL Server, SQLite,
Redis, S3 and files (local and SFTP).

## Consequences

- A feature that goes deep into one engine is not a goal.
- Engines outside the focus do not hold up a release.
- Anything that can lose data is a release blocker.
- Parity with mongo-express is no longer a measure.
