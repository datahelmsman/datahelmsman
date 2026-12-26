# 8. Editing never changes what the user did not change

- Status: accepted
- Date: 2026-12-13

## Context

Showing a document as text and parsing it back can silently change BSON types
or field order, for example Int32 into Double.

## Decision

Text is only offered for editing when parsing it gives the stored bytes again:
shell syntax first, else Canonical Extended JSON, else read-only. Saves check a
revision (SHA-256 of the document or row as loaded) and answer a conflict when
it changed.

## Consequences

- Saving unchanged text never alters data.
- For MongoDB the check protects against other users of this application, not
  against every outside writer in the short time between read and write.
