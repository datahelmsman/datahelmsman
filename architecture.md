---
id: architecture
type: architecture-design
status: draft
tags: [architecture, web, htmx]
---

# Architecture

DataCraft is a server-rendered MongoDB admin UI shipped as one Go
binary. Repository layout and conventions follow `../gompass`.

## Layering

`web` → `service` → `mongo` (driver). Only `internal/mongo` imports the
MongoDB driver. `web` depends on a narrow `Backend` interface; `cmd/` wires
everything by hand. Data stays `bson.Raw` until it is displayed.

| Package | Role |
| --- | --- |
| `internal/config` | Environment settings; the legacy `connections.json` is imported once |
| `internal/store` | Embedded bbolt database (pure Go, no cgo): users, saved connections |
| `internal/secret` | AES-256-GCM sealing of Mongo URIs and TOTP secrets |
| `internal/auth` | Accounts: registration with approval, Argon2id passwords, TOTP + recovery codes, passkeys (WebAuthn); `authtest` is a software passkey for tests |
| `internal/mongo` | Driver wrapper, collection/database copy between servers |
| `internal/query`, `internal/bsonfmt` | Shell-syntax parser and BSON formatting (originally from gompass, which is retired, so they live here) |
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

Several saved connections; the connection id is part of the URL
(`/c/{id}/…`). Copying databases/collections between connections reuses
`mongo.CopyDatabase` and `mongo.CopyCollection`, reporting progress via
`tasks`. Who may use which connection is described under *Users*.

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

Read-only and no-delete mode (`DATACRAFT_READ_ONLY=1`, `DATACRAFT_NO_DELETE=1`) are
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
an explanation. Upload size is capped by `DATACRAFT_MAX_IMPORT_MB` (default 64),
enforced as a request-body limit.

CSV text cells that a spreadsheet would read as a formula (first character
`=`, `+`, `-`, `@`, tab or CR) get a leading apostrophe; numbers are left alone.
This deviates from mongo-express on purpose.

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

The stats line shows the file count, the bucket's total size (an aggregation
over `length`) and the average chunk size of the current page.

## Users, roles and connections

Accounts live in `internal/store` (bbolt file `datacraft.db` in the config
directory, mode 0600). Authentication is always on; there is no anonymous or
single-password mode any more.

- **Roles and approval.** Roles `admin` and `user`; status `pending`,
  `active`, `disabled`. The first account, while no active admin exists, is
  created as active admin (decided inside the creating transaction, so two
  simultaneous first registrations cannot both become admin). Every other
  account starts `pending` and cannot sign in until an admin approves it.
  `DATACRAFT_ALLOW_REGISTRATION=0` closes registration after the first admin.
  The last active admin cannot be disabled, demoted or deleted.
- **Admin pages** (`/admin/users`, `/admin/connections`): approve, disable,
  change role, delete, reset password (random temporary password shown once;
  the user must replace it at the next sign-in; there is no email), reset
  authenticator and passkeys, and delete any connection.
- **Sessions** stay in memory (a restart signs everybody out). The account is
  read on every request, so disabling a user takes effect immediately. Session
  ids are rotated at sign-in.
- **Passwords** are Argon2id (RFC 9106 low-memory profile, parameters stored in
  the hash), 10–128 characters. Unknown emails and wrong passwords give the
  same message and take the same time; a pending/disabled state is only
  revealed after the correct password.
- **TOTP** (optional): secret sealed with the server key, one time per 30 s
  step (replay-protected, one step of clock drift), 10 single-use recovery codes
  stored as SHA-256 hashes and shown once. Turning it off or making new
  recovery codes needs the password. Sign-in with a password parks the session
  in a "second factor pending" state (5 minutes, 5 wrong codes) that grants no
  access.
- **Passkeys** (optional, need `DATACRAFT_PUBLIC_URL`): discoverable credentials
  with user verification required, so a passkey is a complete sign-in on its
  own. The ceremony state lives in the session and works once. This is the one
  place that needs JavaScript (`static/passkey.js`, ~80 lines, no build): the
  browser API takes binary data that htmx cannot send.
- **Connections** belong to a user. Names are unique per owner, so URLs use a
  random id. A connection is *private* or *shared* with all active users.
  Owners edit it; owners and admins delete it. Admins do **not** get to use
  other users' private connections (they can only see and delete them in
  `/admin/connections`). The `DATACRAFT_URI` connection is `default`, shared and
  fixed. Access is checked once per request by `withConnection` before any
  handler runs; an unknown id and someone else's private id both give 404.
  Copy needs both ends usable. Tasks belong to the user who started them
  (admins see all).
- **URIs** (they contain passwords) are sealed with AES-256-GCM, bound to the
  connection id, before they reach the database. The key comes from
  `DATACRAFT_SECRET_KEY` (hex or base64, 32 bytes) or from `secret.key` in the
  config dir, created on first start. **Back up the key with the database**;
  without it saved connections cannot be read (they are skipped with a log
  line, the service still starts). Lists and forms only show redacted URIs.
- An existing `connections.json` is imported once at start, as shared
  connections owned by the first admin, then renamed to `.migrated`. If no
  admin exists yet, restart after creating one.
- Anyone who may add connections can point this server at any host.

## Optimistic concurrency

The edit form carries a revision, the SHA-256 of the document's bytes as
loaded. A save re-reads the document and refuses with `ErrConflict` (HTTP 409,
the typed text stays in the page) if it differs. Read, compare and write run
under a per-collection lock, so two users of this application cannot both pass
the check. A writer outside this application can still slip in between the
read and the write; MongoDB has no compare-and-replace on a content hash
without transactions. Deleting does not check a revision.

## Security (ported from mongo-express specs `signin`, `healthCheck`, `redirect`)

- Authentication is described under *Users, roles and connections*.
- In-memory sessions (HttpOnly, SameSite=Lax, `Secure` when the public URL is https, bounded count), id rotated on sign-in.
- CSRF: per-session token, sent by htmx through `hx-headers` on `<body>` and by
  forms as `_csrf`. All non-GET requests require it. mongo-express'
  `_method` override is dropped; htmx sends real PUT/DELETE.
- Rate limits on sign-in, registration, second factor and passkey requests
  (10 / 15 min) and the sign-in pages (100 / 15 min) per peer address;
  forwarded headers are not trusted.
- Health check (`DATACRAFT_HEALTH_PATH`, default `/status`) is outside the gate;
  503 when no configured server is reachable.
- Redirect targets are built from `BaseURL` only, never from the request.
- Static assets are served without authentication (deliberate deviation).

## TODO (not yet implemented)

OIDC (not planned). Password reset by email (there is no mail sending; an
admin resets). A UI to move connections between owners. Sessions survive no
restart.
