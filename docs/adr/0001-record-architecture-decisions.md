# 1. Record architecture decisions

- Status: accepted
- Date: 2026-12-26

## Context

The decisions so far are spread over `architecture.md` and commit messages.
`architecture.md` describes how things work and is partly out of date; it does
not show which choices are deliberate and what they cost.

## Decision

Architecture decisions are recorded in `docs/adr`, one numbered file each, with
*Context*, *Decision* and *Consequences*. A record is not rewritten when the
decision changes: a new one supersedes it and the old status points to it.
`architecture.md` stays the description of the current state.

## Consequences

- ADRs 2 and following were written after the fact, on 2026-12-26, from
  `architecture.md`, the porting notes and the commit history. Their date is the
  date of the decision.
- A change that contradicts a record needs a new record.
