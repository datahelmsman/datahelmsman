# 12. The multi-user server does not connect into private networks

- Status: accepted
- Date: 2026-12-17

## Context

Every user may add connections, so the server could be used to reach services
in its own network (SSRF).

## Decision

Saved connections of users may not point at loopback, private, link-local,
multicast or carrier-grade addresses. The address of every dial is checked, not
only the name at saving time. `DATAHELMSMAN_ALLOW_PRIVATE=1` turns the guard
off; the desktop editions have no guard.

## Consequences

- Against DNS rebinding the dial-time check holds.
- The typical self-hosted setup with databases in the local network needs the
  variable.
