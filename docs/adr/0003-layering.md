# 3. Layering and driver isolation

- Status: accepted
- Date: 2026-12-13

## Context

The application talks to many different servers, each through its own library.

## Decision

`web` → `service` → driver packages. Only the driver package of an engine
imports its library (`mongo`, `sqldb`, `kv`, `cql`, `cb`, `storage`). `web`
depends on a narrow `Backend` interface, `cmd/` wires everything by hand
(no DI framework). Documents stay `bson.Raw` until they are displayed. The
router is `net/http`, not a third-party one.

## Consequences

- Driver types do not leak into handlers, and tests can replace the backend.
- Rules such as read-only must be passed down to each driver package.
