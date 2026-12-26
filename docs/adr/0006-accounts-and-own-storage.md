# 6. Accounts are always on; own data in bbolt with sealed secrets

- Status: accepted
- Date: 2026-12-13

## Context

mongo-express protects itself with one shared password and reads its
connections from configuration. Several people need own connections.

## Decision

Every request needs an account (roles, approval by an admin, optional TOTP and
passkeys). Users and connections live in an embedded bbolt database. Connection
URIs, SSH settings and TOTP secrets are sealed with AES-256-GCM, bound to their
record. Connections are private or shared; admins can delete but not use the
private connections of others. Sessions are kept in memory.

## Consequences

- No external database is needed to run the application.
- Database and key must be backed up together.
- A restart signs everybody out, and only one instance can use a database.
