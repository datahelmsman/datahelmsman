# Architecture decisions

How this works: [ADR 1](0001-record-architecture-decisions.md).

| No. | Decision | Status | Date |
| --- | --- | --- | --- |
| 1 | [Record architecture decisions](0001-record-architecture-decisions.md) | accepted | 2026-12-26 |
| 2 | [A Go port of mongo-express as a single binary](0002-go-single-binary-port.md) | superseded by 18 | 2026-12-13 |
| 3 | [Layering and driver isolation](0003-layering.md) | accepted | 2026-12-13 |
| 4 | [Server-rendered HTML with elem-go and htmx, no build step](0004-server-rendered-htmx.md) | accepted | 2026-12-13 |
| 5 | [The server is pure Go](0005-cgo-free-server.md) | accepted | 2026-12-13 |
| 6 | [Accounts are always on; own data in bbolt with sealed secrets](0006-accounts-and-own-storage.md) | accepted | 2026-12-13 |
| 7 | [Own parser for mongo-shell syntax](0007-own-shell-parser.md) | accepted | 2026-12-13 |
| 8 | [Editing never changes what the user did not change](0008-byte-exact-editing.md) | accepted | 2026-12-13 |
| 9 | [SQL through database/sql and one dialect per engine](0009-database-sql-dialects.md) | accepted | 2026-12-13 |
| 10 | [One view per data model in a shared shell](0010-separate-view-per-data-model.md) | accepted | 2026-12-14 |
| 11 | [Write protection is enforced on the server, in layers](0011-write-protection.md) | accepted | 2026-12-13 |
| 12 | [The multi-user server does not connect into private networks](0012-network-guard.md) | accepted | 2026-12-17 |
| 13 | [SSH tunnels inside the process, with pinned host keys](0013-ssh-tunnel-in-process.md) | accepted | 2026-12-16 |
| 14 | [Exports and dumps stream and fail visibly](0014-streaming-export-import.md) | accepted | 2026-12-13 |
| 15 | [Support wire-compatible servers through existing kinds](0015-wire-compatible-engines.md) | accepted | 2026-12-17 |
| 16 | [Desktop editions reuse the web handler](0016-desktop-editions.md) | accepted | 2026-12-16 |
| 17 | [Releases from tags; MIT licence](0017-releases-from-tags.md) | accepted | 2026-12-17 |
| 18 | [One simple tool for the data a developer works with](0018-purpose-and-scope.md) | accepted | 2026-12-26 |
| 19 | [An MCP server so agents can work through DataHelmsman](0019-mcp-server.md) | accepted | 2026-12-26 |
