# 14. Exports and dumps stream and fail visibly

- Status: accepted
- Date: 2026-12-13

## Context

Exports and dumps can be larger than memory, and a truncated file can look
complete.

## Decision

Exports and dumps stream; a failure after the first byte aborts the connection
or appends an error line. Imports are limited in size. CSV cells that a
spreadsheet would run as a formula get a leading apostrophe. Saving an export to
S3 or SFTP pipes it without a temporary file.

## Consequences

- Memory use does not grow with most exports.
- CSV is not a lossless format here; MongoDB refuses to import it.
