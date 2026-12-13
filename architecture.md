---
id: architecture
type: architecture-design
status: draft
tags: [architecture, web, htmx]
---

# Architecture

go-mymongo-admin is a server-rendered MongoDB admin UI shipped as one Go
binary. Repository layout and conventions follow `../gompass`.

## Layering

`web` → `service` → `mongo` (driver). Only `internal/mongo` imports the
MongoDB driver. `web` depends on a narrow `Backend` interface; `cmd/` wires
everything by hand. Data stays `bson.Raw` until it is displayed.

| Package | Role |
| --- | --- |
| `internal/config` | Environment settings and saved connections (`connections.json`, 0600, atomic writes; URIs hold credentials, never rendered unredacted) |
| `internal/mongo` | Driver wrapper, collection/database copy between servers |
| `internal/query`, `internal/bsonfmt` | Copied from gompass; to be extracted into a shared module later |
| `internal/tasks` | Registry for long jobs (copy, import) with progress |
| `internal/service` | Use-cases and the per-connection client pool |
| `internal/web`, `web/ui` | `net/http` routes, middleware, elem-go components |

## Frontend rules

- HTML is built with `github.com/chasefleming/elem-go`; no `html/template`.
- htmx has top priority. Handlers return fragments for `hx-*` requests.
- As little custom JS as possible, and no build step (no Node, React, Vue,
  bundlers). Third-party JS is vendored as a ready file under `web/static` and
  embedded with `embed.FS`.

## Multi-instance

Several saved connections; the active one is part of the URL (`/c/{conn}/…`).
Copying databases/collections between connections reuses `mongo.CopyDatabase`
and `mongo.CopyCollection` from gompass, reporting progress via `tasks`.

## Query parsing

`query.ParseShell` is an own recursive-descent parser for mongo-shell syntax:
unquoted/single-quoted keys, comments, trailing commas, `/re/i`, `ObjectId`,
`ISODate`/`Date`, `NumberLong`/`NumberInt`/`NumberDecimal`, `UUID`, `BinData`,
`Timestamp`, `MinKey`/`MaxKey`, plus Extended JSON wrappers. Integers become
Int32 when they fit, else Int64. Nothing is evaluated, no JS engine is used;
nesting depth is capped and the parser is fuzzed.

## Browsing

URLs: `/c/{conn}/` (databases), `/c/{conn}/db/{db}` (collections),
`/c/{conn}/db/{db}/{coll}` (documents). Query parameters follow mongo-express:
`key`/`value`/`type` (S auto-detects ObjectId, UUID, booleans), `query`,
`projection`, `runAggregate=on`, `sort[col]=1|-1`, `skip`. Search, sorting and
paging are `hx-get` requests that swap `#results`; a missing database or
collection redirects one level up. Deviation: aggregate paging uses
`$skip` then `$limit` = page size (mongo-express used `limit + skip`).

## Document editing (byte-exact round trip)

The editor shows a document in shell syntax (`bsonfmt.Shell`): `ObjectId("…")`,
`NumberLong(5)`, `1.0` for doubles, `NumberDecimal("…")`, `ISODate("…")`, field
order kept. Showing is not trusted: `service.EditText` parses the text back and
compares it with the stored bytes. Only an exact match is offered as shell text.
Otherwise the editor uses Canonical Extended JSON (any BSON type, including
deprecated ones), again verified; if even that cannot reproduce the document
(e.g. a field literally named `$oid`) it is shown read-only. A hidden `format`
field tells the save handler which parser to use. Saving unchanged text
therefore never alters a stored document (integration-tested against MongoDB,
including Int32/Int64/Double/Decimal128/Date/ObjectId/nested arrays/Symbol).

Document URLs carry the `_id` as Canonical Extended JSON, so the exact type
survives (`{"$numberLong":"5"}`); hand-written ids (`5`, `"abc"`, 24-hex,
`ObjectId("…")`) also work. An edited `_id` is rejected; a missing one is
restored. Saving, deleting and adding return to the collection view with the
same filter/sort/page (`HX-Redirect` for htmx, 302 otherwise) and show a flash.
Not yet: optimistic concurrency (replace matches on `_id` only).

Read-only and no-delete mode (`MYMONGO_READ_ONLY=1`, `MYMONGO_NO_DELETE=1`) are
enforced per write route via `Server.writable`, not just by hiding buttons.

## Administration and copying

Create/drop databases, create/rename/drop collections, delete matching
documents, create/drop indexes: each is a write route behind `Server.writable`
(read-only / no-delete) and validated in `service` (name rules, existing
targets, empty filters refused). Failures caused by user input (`ErrBadName`,
`ErrAlreadyExists`, `ErrBadQuery`, ...) come back as a fragment in the page's
error slot (HTTP 400, swapped by htmx); success redirects with a flash message.
Deviations from mongo-express: "delete matching" is its own route and refuses an
empty query (upstream dropped the whole collection when the query was empty);
`reIndex`/`compact` are not offered.

A connection may be marked `"read_only": true` in `connections.json`; every
write to it is refused in the service layer, including as a copy destination.

Copy (`POST /c/{conn}/copy`) copies a database or one collection, as raw BSON
plus indexes, to another database on any connection. It runs as a background
task (`internal/tasks`, `Pool.StartCopy`) and the browser is sent to `/tasks`,
which polls itself every second only while something runs and offers Cancel.
Safety: the copy drops the destination collection first, so same server +
same database is refused (`ErrSameTarget`, also across two connection names
with the same URI), and existing destination collections need an explicit
"replace" tick. `Pool.Close` cancels running copies before disconnecting.
Without JavaScript only the POST forms work (rename/drop need htmx for PUT/DELETE).

## Export and import

Exports (`GET …/{coll}/export|expArr|expCsv`, read-only safe) cover **all**
documents the collection view's search selects, not one page, and take the
view's own parameters (`query`, `key/value/type`, `projection`, `sort[..]`,
`runAggregate`); `skip` is ignored. `export` streams one Relaxed Extended JSON
document per line, `expArr` a JSON array, `expCsv` CSV flattened like
mongo-express (dotted columns, arrays as JSON text, `ObjectId("…")`, header and
strings quoted). `canonical=on` switches JSON to Canonical Extended JSON, which
keeps Int32/Int64/Double apart (relaxed JSON cannot). A streamed export that
fails after the first byte aborts the connection instead of ending normally, so
a truncated file cannot pass as complete. Filenames use `filename=` plus
RFC 5987 `filename*=`.

Import (`POST …/{coll}/import`, multipart field `import-file`) reads
mongoexport-style files: one document per line, a JSON array, or a mix (also
mongo-express' per-line arrays), relaxed or canonical. The whole file is
validated first; a damaged file inserts nothing. Inserts are ordered batches;
a failure part-way (e.g. duplicate `_id`) reports how far it got. Round trip
canonical export → import is byte-identical (integration-tested). CSV cannot be
imported (the flattening and type guessing would be lossy) and is refused with
an explanation. Upload size is capped by `MYMONGO_MAX_IMPORT_MB` (default 64),
enforced as a request-body limit.

Known gaps: CSV cells starting with `=`, `+`, `-`, `@` are not neutralised
against spreadsheet formula injection (mongo-express does not either).

All POST forms carry a hidden `_csrf` field (`ui.InjectCSRF`, applied to every
page), so they work without JavaScript; htmx requests use the header instead.

## GridFS

A bucket is a `<name>.files` collection with a matching `<name>.chunks`; the
database page lists them next to the collections. Routes live under
`/c/{conn}/gridfs/{db}/{bucket}` (a separate prefix, because `{coll}/export`
and friends would clash with a literal `gridfs` segment in `ServeMux`).

- Listing shows filename, contentType, length, uploadDate and the remaining
  metadata. contentType is read from `metadata.contentType`, or from the
  top-level `contentType` of files written by older drivers, and is lifted
  out of the metadata column.
- Upload takes the form field `filefield` and stores the part's content type
  under `metadata.contentType`. The size is capped by the request-body limit.
- Download streams from the driver, sends the stored type (`application/octet-stream`
  if none), `Content-Disposition: attachment` and `nosniff`, so a stored HTML
  file is never rendered in the app's origin.
- Delete removes the file and its chunks. Buckets can be created (two empty
  collections) and dropped; mongo-express leaves both unimplemented.
- Uploads, deletes and bucket changes go through the usual read-only,
  no-delete and per-connection read-only checks.

Known gap: no bucket-wide total size (the stats line shows the average chunk
size of the current page only).

## Connection management

The start page adds, edits and removes connections (`POST /connections`,
`GET /c/{conn}/edit`, `PUT` / `DELETE /c/{conn}`), persisted by `config.Store`
in `connections.json` (0600, atomic write). The Pool applies changes at once
and drops the cached client of an edited or removed connection.

- The stored URI is never rendered: lists show it redacted, the edit form
  leaves the URI empty and keeps the old one when it stays empty. A name
  cannot be changed (remove and add instead).
- The environment connection (`MYMONGO_URI` → `default`) is fixed: it is not
  written to the store and cannot be edited or removed.
- Hidden under `MYMONGO_READ_ONLY`; removing also respects `MYMONGO_NO_DELETE`.
- Anyone who may use the UI can point the server at any host. Protect the app
  with authentication when it is reachable by others.

## Security (ported from mongo-express specs `signin`, `healthCheck`, `redirect`)

- Strategies `none` (default), `basic`, `form` via `MYMONGO_AUTH`; credentials
  are compared in constant time; basic/form without credentials refuse to start.
- In-memory sessions (HttpOnly, SameSite=Lax, bounded count), id rotated on sign-in.
- CSRF: per-session token, sent by htmx through `hx-headers` on `<body>` and by
  forms as `_csrf`. All non-GET requests require it. mongo-express'
  `_method` override is dropped; htmx sends real PUT/DELETE.
- Rate limits on sign-in (10 / 15 min) and sign-in page (100 / 15 min) per peer
  address; forwarded headers are not trusted.
- Health check (`MYMONGO_HEALTH_PATH`, default `/status`) is outside the gate;
  503 when no configured server is reachable.
- Redirect targets are built from `BaseURL` only, never from the request.
- Static assets are served without authentication (deliberate deviation).

## TODO (not yet implemented)

OIDC (not planned). Optimistic concurrency on document save; bucket-wide
GridFS size; CSV formula-injection guard; extracting `query` / `bsonfmt` into a
module shared with gompass.
