# 10. One view per data model in a shared shell

- Status: accepted
- Date: 2026-12-14

## Context

Documents, tables, keys, wide-column tables and files do not fit one generic
view.

## Decision

Each family has its own pages, handlers and components: documents (MongoDB),
tables (SQL), keys (Redis, Valkey), CQL, Couchbase and files (S3, SFTP). Only
the IDE shell with explorer, panes and tabs is shared. A connection of the
wrong kind gives 404.

## Consequences

- Each view can follow its data model.
- A cross-cutting feature or rule has to be done once per view.
