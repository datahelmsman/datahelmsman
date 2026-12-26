# 17. Releases from tags; MIT licence

- Status: accepted
- Date: 2026-12-17

## Context

The project is public on GitHub under the name DataHelmsman (before: DataCraft).

## Decision

A `v*` tag runs the tests and publishes binaries, checksums and a container
image. A tag with a `-` suffix is a pre-release; only other tags move the
image tag `latest`. The licence is MIT.

## Consequences

- No manual release steps.
- While there are only pre-releases, images are pulled by version. `latest`
  stays where it was before this rule (v0.1.0-alpha.3).
- The binaries are not code-signed.
