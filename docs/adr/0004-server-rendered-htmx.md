# 4. Server-rendered HTML with elem-go and htmx, no build step

- Status: accepted
- Date: 2026-12-13

## Context

The plan was to keep the frontend of mongo-express (Swig, Bootstrap, jQuery,
CodeMirror) and use `html/template`.

## Decision

Build HTML with `elem-go`, update pages with htmx fragments, write as little
JavaScript as possible and use no build step (no Node, no bundler). Third-party
JavaScript is vendored as a ready file and embedded.

## Consequences

- `go build` produces the whole application.
- State lives in the URL or the posted form. Some features need own scripts
  (tabs, panes, completion, passkeys); they stay small and dependency-free.
- No rich client-side editor.
