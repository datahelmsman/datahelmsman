# 9. SQL through database/sql and one dialect per engine

- Status: accepted
- Date: 2026-12-13

## Context

Tables are only known at run time, and the interesting parts are catalogs,
quoting, paging and DDL. An ORM such as gorm hides these; struct scanning
(sqlx) does not help a generic grid.

## Decision

`database/sql` with pure-Go drivers and a small `Dialect` interface per engine.
Abilities that only some engines have are optional interfaces, checked by type
assertion instead of by engine name. Names from requests are looked up in the
catalog and then quoted; DSNs are built by the program from an allow-list of URI
options.

## Consequences

- A new SQL engine is mostly one file.
- Engines differ in what they offer (dump, explain, transactions, read-only);
  the UI has to say so. Exasol refuses operations that could not be atomic.
