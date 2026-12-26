# 16. Desktop editions reuse the web handler

- Status: accepted
- Date: 2026-12-16

## Context

A single user wants a desktop application without running a server.

## Decision

Both editions serve the same web handler. `datahelmsman desktop` listens on
loopback and opens a Chromium app window with a one-time start link and a Host
check. `datahelmsman-desktop` is a native Wails window without a listener and
with one fixed local session.

## Consequences

- One UI for all editions.
- The Linux window needs cgo and WebKitGTK; there is no macOS window.
- The webview needs workarounds for redirects and downloads.
