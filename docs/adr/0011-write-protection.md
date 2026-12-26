# 11. Write protection is enforced on the server, in layers

- Status: accepted
- Date: 2026-12-13

## Context

Read-only and no-delete modes must hold against hand-made requests, not only in
the UI. Consoles accept free text.

## Decision

Write routes are wrapped in `Server.writable`, services check the connection's
read-only flag, and consoles apply a policy per engine. Where the engine offers
a read-only session or handle it is used as well. The statement classifier is a
convenience and a warning system, not a security boundary.

## Consequences

- Where an engine has no read-only mode (libSQL, TiDB, Exasol and others) only
  the classifier protects; real protection needs a read-only database user.
- Every new write route or console must be added to these checks.
