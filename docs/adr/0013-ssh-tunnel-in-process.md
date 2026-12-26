# 13. SSH tunnels inside the process, with pinned host keys

- Status: accepted
- Date: 2026-12-16

## Context

Many databases are only reachable through a jump host.

## Decision

Tunnel with `golang.org/x/crypto/ssh` in the process and hand it to the drivers
as their dialer: no ssh binary and no local port. The host key is read when the
connection is saved and pinned.

## Consequences

- Works in the container and on every platform.
- The user's `ssh_config` and agent are not used.
- Drivers without a dial hook (libSQL, Exasol) cannot use a tunnel.
