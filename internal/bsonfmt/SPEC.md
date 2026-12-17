---
id: bson-presentation
type: module-design
status: draft
title: BSON Presentation Model
parent: datahelmsman-architecture
tags: [bson, presentation, performance]
---

# BSON Presentation Model

## Responsibility

`internal/bsonfmt` turns immutable `bson.Raw` values into type-aware display models. It owns Extended JSON formatting and the lazy document-tree model; it does not own database access, Gio widgets, or application state.

## Tree Contract

A tree preserves BSON field order and identifies nodes by zero-based index paths. Index paths remain unambiguous when keys contain dots or are duplicated. The document root starts expanded, while nested documents, arrays, and CodeWithScope scopes start collapsed. Collapsing an ancestor preserves descendant expansion state for the life of that tree.

Expanded containers reveal children in chunks of 100. Each container keeps a sequential byte cursor and one-child lookahead, so repeated reveals traverse the BSON stream once rather than rescanning prefixes. Synthetic “Show more…” rows never claim an unknown remaining count.

## Bounded Presentation

Visible keys and variable-size scalar values use explicit, size-bounded previews. Binary values include subtype, total size, and a bounded base64 prefix. BSON-specific scalar labels remain recognizable, including ObjectId, date, decimal, timestamp, regular expression, and CodeWithScope values.

Parsing uses error-returning wire readers and validates BSON semantics that driver accessors would otherwise normalize, including array indexes, boolean bytes, legacy binary lengths, and nested document envelopes. Malformed data becomes a presentation error and must not panic. Validation remains lazy: a malformed child is reported when its bounded container chunk is traversed.

## Boundary

The model is independent of Gio and MongoDB I/O. A tree is mutable presentation state and is confined to one UI owner; it is not safe for concurrent mutation. Raw document bytes must remain immutable for the tree's lifetime.
