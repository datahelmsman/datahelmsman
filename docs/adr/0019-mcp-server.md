# 19. An MCP server so agents can work through DataHelmsman

- Status: accepted
- Date: 2026-12-26

## Context

An agent should be able to work with data sources ("do this via DataHelmsman")
without being given the credentials of each one. Whether it may only read or
also write is set per source.

The database file is locked by the running process, so a second process cannot
open it. The native desktop window has no listener (ADR 16). Per-connection
read-only is enforced in `service`, the global read-only and no-delete modes
partly in `web` (ADR 11).

## Decision

- The MCP server is part of the running application and calls `service`, like
  `web` does. It holds no rules of its own.
- Desktop: a local socket only the user can open, plus `datahelmsman mcp` as a
  stdio bridge to it. Server: MCP over HTTP with a token per user.
- Each connection has an agent access level: *none* (default), *read*, *write*.
  Read-only and no-delete settings still apply on top.
- Even with *write*, an agent cannot drop or truncate a database, schema,
  table or collection, or delete a whole bucket or folder.
- All write protection moves into `service` first.
- A small set of generic tools for all kinds (list sources, browse, describe,
  read, create, change, delete, copy), with row and size limits. Agent calls
  are logged.

## Consequences

- The agent never receives credentials through this interface.
- It is no barrier against an agent that runs as the same operating system user
  with a shell: that user can read the key and the database file.
- Data an agent reads goes to the model provider.
- On engines without a read-only mode, *read* rests on the statement
  classifier.
