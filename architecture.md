---
id: architecture
type: architecture-design
status: draft
tags: [architecture, web, htmx]
---

# Architecture

DataHelmsman is a server-rendered admin UI for MongoDB and SQL databases shipped
as one Go binary. It also covers key-value stores, Cassandra, Couchbase and S3/SFTP
storage. Repository layout and conventions follow `../gompass`.

What it is for: [docs/vision.md](docs/vision.md). Why it is built this way is
recorded in [docs/adr](docs/adr/README.md).

## Layering

`web` → `service` → driver packages (`mongo`, `sqldb`, `kv`, `cql`, `cb`,
`storage`). Only the package of an engine imports its library. `web` depends on a
narrow `Backend` interface; `cmd/` wires everything by hand. Data stays `bson.Raw` until it is displayed.

| Package | Role |
| --- | --- |
| `internal/config` | Environment settings; the legacy `connections.json` is imported once |
| `internal/store` | Embedded bbolt database (pure Go, no cgo): users, saved connections |
| `internal/secret` | AES-256-GCM sealing of Mongo URIs and TOTP secrets |
| `internal/auth` | Accounts: registration with approval, Argon2id passwords, TOTP + recovery codes, passkeys (WebAuthn); `authtest` is a software passkey for tests |
| `internal/mongo` | Driver wrapper, collection/database copy between servers |
| `internal/sqldb`, `sqldb/sqlcheck` | `database/sql` access with one `Dialect` per engine; tokenizer, statement splitter and classifier |
| `internal/query`, `internal/bsonfmt` | Shell-syntax parser and BSON formatting (originally from gompass, which is retired, so they live here) |
| `internal/kv`, `internal/cql`, `internal/cb` | Redis/Valkey, Cassandra/ScyllaDB and Couchbase clients |
| `internal/storage`, `internal/tunnel` | S3 and SFTP file access; in-process SSH tunnels |
| `internal/netguard`, `internal/safeurl` | Refusal of private network targets; redacted URL errors |
| `internal/erd`, `internal/snippet` | SVG/Mermaid relation diagrams; code snippets |
| `internal/bootstrap`, `internal/version` | Start-up shared by server and desktop; build identity |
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
Saving checks a revision, see *Optimistic concurrency*.

Read-only and no-delete mode (`DATAHELMSMAN_READ_ONLY=1`, `DATAHELMSMAN_NO_DELETE=1`) are
enforced in `service` (`Pool.SetLimits`, `service/limits.go`) before anything is
dialled, so every caller of the pool is bound by them. The web layer refuses the
write routes early as well (`Server.writable`) and hides the buttons; managing
connections is refused in read-only mode only there. Under no-delete a copy never
replaces an existing collection, an upload never replaces a file and no key gets
an expiry.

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

A connection may be marked read-only; every
write to it is refused in the service layer, including as a copy destination.

Copy (`POST /c/{conn}/copy`) copies a database or one collection, as raw BSON
plus indexes, to another database on any connection. It runs as a background
task (`internal/tasks`, `Pool.StartCopy`) and the browser is sent to `/tasks`,
which polls itself every second only while something runs and offers Cancel.
Safety: a collection is copied into a staging collection
(`<name>.datahelmsman_tmp`), indexed and then renamed over the target, so a
failure keeps the old target. Same server + same database is refused (`ErrSameTarget`, also across two connection names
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
an explanation. Upload size is capped by `DATAHELMSMAN_MAX_IMPORT_MB` (default 64),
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

Accounts live in `internal/store` (bbolt file `datahelmsman.db` in the config
directory, mode 0600). Authentication is always on; there is no anonymous or
single-password mode any more.

- **Roles and approval.** Roles `admin` and `user`; status `pending`,
  `active`, `disabled`. The first account, while no active admin exists, is
  created as active admin (decided inside the creating transaction, so two
  simultaneous first registrations cannot both become admin). Every other
  account starts `pending` and cannot sign in until an admin approves it.
  `DATAHELMSMAN_ALLOW_REGISTRATION=1` opens registration after the first admin (default: closed).
  The last active admin cannot be disabled, demoted or deleted.
- **Admin pages** (`/admin/users`, `/admin/connections`): approve, disable,
  change role, delete, reset password (random temporary password shown once;
  the user must replace it at the next sign-in; there is no email), reset
  authenticator and passkeys, and delete any connection.
- **Sessions** stay in memory (a restart signs everybody out). The account is
  read on every request, so disabling a user takes effect immediately; changing
  or resetting a password ends the other sessions. Session ids are rotated at
  sign-in.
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
- **Passkeys** (optional, need `DATAHELMSMAN_PUBLIC_URL`): discoverable credentials
  with user verification required, so a passkey is a complete sign-in on its
  own. The ceremony state lives in the session and works once. It needs its own
  script (`static/passkey.js`, no build): the browser API takes binary data
  that htmx cannot send.
- **Connections** belong to a user. Names are unique per owner, so URLs use a
  random id. A connection is *private* or *shared* with all active users.
  Owners edit it; owners and admins delete it. Admins do **not** get to use
  other users' private connections (they can only see and delete them in
  `/admin/connections`). The `DATAHELMSMAN_URI` connection is `default`, shared and
  fixed. Deleting a user removes their connections. Access is checked once per request by `withConnection` before any
  handler runs; an unknown id and someone else's private id both give 404.
  Copy needs both ends usable. Tasks belong to the user who started them
  (admins see all).
- **URIs** (they contain passwords) are sealed with AES-256-GCM, bound to the
  connection id, before they reach the database. The key comes from
  `DATAHELMSMAN_SECRET_KEY` (hex or base64, 32 bytes) or from `secret.key` in the
  config dir, created on first start. **Back up the key with the database**;
  without it saved connections cannot be read (they are skipped with a log
  line, the service still starts). Lists and forms only show redacted URIs.
- An existing `connections.json` is imported once at start, as shared
  connections owned by the first admin, then renamed to `.migrated`. If no
  admin exists yet, restart after creating one.
- Saved connections may not point at loopback, private, link-local, multicast
  or carrier-grade addresses (`internal/netguard`, checked when saving and on
  every dial). `DATAHELMSMAN_ALLOW_PRIVATE=1` lifts this; the desktop editions
  have no guard.

## SQL databases

Connections have a *kind*. `mongo` is also the value of connections saved before
SQL existed. The SQL kinds are `postgres`, `mysql`, `mariadb`, `mssql`, `sqlite`
and those under *Oracle, Firebird, …* below, plus `clickhouse`. `/c/{id}/` shows the document view for
Mongo and a separate table workspace for SQL kinds; the two never share a page,
handler or component. Sharing, ownership, sealed URIs and the read-only flag
work the same for every kind. Operations on a connection of the wrong kind give
404 (`ErrWrongKind`).

**Why `database/sql` and no gorm/sqlx.** gorm maps Go structs to tables; here
the tables are only known at run time and the interesting parts are catalogs,
quoting, paging and DDL, which gorm hides. sqlx adds struct scanning, which a
generic grid does not use. So `internal/sqldb` uses `database/sql` with the
pure-Go drivers `pgx` (stdlib), `go-sql-driver/mysql` (MySQL and MariaDB),
`microsoft/go-mssqldb` and `modernc.org/sqlite`, plus a small `Dialect`
interface per engine: catalog queries, identifier quoting, paging, column
types, DDL for new tables and the dump. What only some engines have is an
optional interface the dialect may implement (database administration, dump,
a custom column list, a lock hint, a syntax check); the shared code asks for
it with a type assertion instead of testing the engine name.

| | PostgreSQL | MySQL / MariaDB | SQL Server | SQLite |
| --- | --- | --- | --- | --- |
| Schemas | schemas | databases (a database is the schema) | schemas of one database | `main` |
| Quoting, parameters | `"x"`, `$1` | `` `x` ``, `?` | `[x]`, `@p1` | `"x"`, `?` |
| Paging | `LIMIT/OFFSET` | `LIMIT/OFFSET` | `OFFSET…FETCH` (adds `ORDER BY (SELECT NULL)` when unordered) | `LIMIT/OFFSET` |
| Reads cannot write | read-only transaction | read-only transaction | none: the classifier refuses writes, the transaction is rolled back | separate `mode=ro` handle |
| Row lock for edits | `FOR UPDATE` | `FOR UPDATE` | `WITH (UPDLOCK, ROWLOCK, HOLDLOCK)` | immediate transaction |
| Syntax check | `Prepare` | `Prepare` (error 1295 ignored) | `sp_describe_first_result_set` (the driver prepares lazily) | `Prepare` |
| DDL source | catalogs | `SHOW CREATE TABLE` | catalogs | `sqlite_master` |
| Server side literals for the dump | `quote_nullable()` | `QUOTE()`, hex for binary | `CONVERT`/`REPLACE` | `quote()` |

**Workspace** (`/c/{id}/`): explorer on the left (schemas, then tables and
views, loaded lazily by htmx), working area right, entries *Console*, *New
table*, *Databases* (PostgreSQL, MySQL, MariaDB, SQL Server) and *Dump database*. A table has the tabs
Data, Structure and DDL; every view state (filter, sort, page) is part of the
URL. htmx swaps only the working area; full page loads and history restores get
the whole page.

**Names are never trusted.** Schema, table and column names from the URL or
form are looked up in the catalog first (`ErrNotFound` if absent) and then
quoted by the dialect; row keys travel as `k.<column>=<value>` and are matched
against the primary key columns.

**Data tab.** The WHERE and ORDER BY boxes take SQL fragments. `sqlcheck.Fragment`
tokenizes them (so `;` inside a string is fine) and refuses `;`, comments,
unbalanced parentheses, write/session keywords (`INSERT`, `SET`, `INTO`, …) and,
for ORDER BY, `LIMIT/UNION/…` at the top level. The fragment runs wrapped in
parentheses inside a read-only context: a read-only transaction on PostgreSQL,
a separate `mode=ro` handle on SQLite. SQL Server has no read-only
transactions: there the read runs in a transaction that is always rolled back,
and the fragment check additionally refuses `NEXT VALUE FOR` (a sequence is not
rolled back). A column named like a keyword must be quoted. In MySQL/MariaDB `#`
starts a comment and `/*! … */` (which the server executes) is refused. Values are formatted for display only (long text cut at 200
characters, binary shown as size and a hex prefix).

**Records.** Insert, edit and delete need a primary key; tables without one,
and views, are read-only (the page says so). Values go to the server as text
parameters and the server converts them (so PostgreSQL's own rules for numbers,
dates, JSON and arrays apply); a "NULL" box and, for inserts, a "use default"
box per column. Primary key columns and binary columns are not edited. Saving
sends only the columns that changed (browsers turn line breaks into CRLF, so
both sides are normalised first) and checks a revision, the SHA-256 of the row
as loaded: the row is locked (`SELECT … FOR UPDATE` in PostgreSQL and MySQL,
`UPDLOCK` in SQL Server, the write lock of an immediate transaction in SQLite),
compared and updated in one transaction. MySQL compares a string with an integer
column as floating point, which cannot tell `BIGINT` keys above 2^53 apart, so
integer keys are sent as numbers there. A mismatch is `ErrConflict`, HTTP 409. Server messages about the
data (constraint violations, bad numbers) are shown to the user.

**Console and validator** (`sqldb/sqlcheck`, `sqldb/console.go`). A script is
tokenized (strings, quoted identifiers, comments, PostgreSQL dollar quoting and
nested comments, MySQL backslash escapes, `CREATE TRIGGER … END`), split at
semicolons and each statement classified from its leading words: select,
explain, show, insert, update, delete, DDL, transaction, session, other. `WITH`
is judged by every word in it, because data-modifying CTEs hide in
parentheses; `EXPLAIN ANALYZE` by the statement it runs; `SELECT … INTO` is
DDL. Before running:

- a read-only connection or `DATAHELMSMAN_READ_ONLY` allows only select, explain
  and show, and runs them where the engine cannot write; `DATAHELMSMAN_NO_DELETE`
  refuses DELETE, DROP and TRUNCATE;
- `DELETE`/`UPDATE` without top-level `WHERE`, `DROP`, `TRUNCATE` and
  `ALTER … DROP` list a warning and need a second request ("Run anyway");
- the server parses every statement up to the first DDL/transaction/session
  statement (`Prepare`; SQL Server: `sp_describe_first_result_set`, which also
  resolves names but cannot see variables or temporary tables of earlier
  statements, so those errors are ignored), so a syntax error in statement 5 stops the script
  before statement 1 runs. Later statements may depend on earlier DDL and are
  not checked in advance. "Check syntax" runs only this check;
- SQLite: `ATTACH`, `DETACH` and `VACUUM INTO` are refused, because the engine
  runs inside this process and could otherwise open or write any file.

The statements run one after another on a private connection that is thrown
away afterwards (so `SET search_path`, temporary tables or an open `BEGIN`
cannot leak to the next user of the pool). The first failing statement stops
the run. 500 rows per result, 60 s per run. The classifier is a convenience
and a warning system, not a security boundary for writes: the boundary is the
read-only context the statements run in and the privileges of the database
user.

**Tables and databases.** The new-table form builds `CREATE TABLE` from a
structured description, never from free text: names are quoted, the type must
be one of a per-dialect list (optionally with `(n)`, `(p,s)` or `[]`), a
default is a number, a known function (`now()`, `CURRENT_TIMESTAMP`, …) or text
that becomes a quoted literal. "Preview SQL" shows the statement. Dropping a
table or view asks for confirmation. *Databases* (PostgreSQL, MySQL, MariaDB,
SQL Server) lists the server's databases, creates and drops them (dropping needs the name typed; the database
of the current connection cannot be dropped) and can save a connection to
another database on the same server with the same credentials. For SQLite,
"create database" is the *create the file* box when adding a connection (a new
empty file with mode 0600, never over an existing one) and "Delete file" removes
file, journal files and connection (refused while another connection uses the
file).

**SQLite files** live only inside `DATAHELMSMAN_SQLITE_DIR`. The location is a
relative name; `..`, absolute paths and odd characters are refused when saved,
and when opening the path is cleaned, symlinks are resolved and containment is
checked again, so a link inside the directory cannot lead out. The DSN is built
by the program, so users cannot add `file:` URIs or pragmas, and a missing file
is never created by merely opening it. The directory is shared by all users of
the instance: their connections are separate, but they name files in one
namespace.

**PostgreSQL URIs** must be URLs and may only use `sslmode`, `connect_timeout`,
`application_name`, `search_path` and `target_session_attrs`, so a URI cannot
read local files (`sslrootcert`, service files). A read-only connection starts
every session with `default_transaction_read_only`.

**MySQL, MariaDB and SQL Server URIs** are URLs too. MySQL/MariaDB accept
`mysql://` or `mariadb://` with `tls` (`true`, `false`, `skip-verify`,
`preferred`) and `timeout`; SQL Server accepts `sqlserver://` or `mssql://`
(the path is an instance name) with `database`, `encrypt`,
`TrustServerCertificate` and `connection timeout`. Everything else is refused:
the drivers offer options that read local files (`allowAllFiles`, certificate
paths), run several statements per call (`multiStatements`) or use custom
dialers. `LOAD DATA LOCAL` is refused by the driver. A read-only MySQL/MariaDB
connection sets `transaction_read_only` (`tx_read_only` on MariaDB) for every
session; SQL Server has no such setting. For SQL Server the "derived
connection" of the databases page sets `?database=`, for the others it replaces
the URI path.

**Dump** (`sqldb/dump.go`). Streams a SQL script of a table, a schema or the
whole database, as structure + data, structure only or data only, inside one
read-only, repeatable-read transaction (consistent, constant memory). Values
are quoted by the server (`quote_nullable(col::text)` in PostgreSQL, `quote(col)`
in SQLite), with date style, time zone, float digits and interval style pinned
for the session, so nothing depends on client-side formatting. Rows come as
batched `INSERT`s (500 per statement) in primary key order. Order of the script,
PostgreSQL: schemas, sequences, tables (without foreign keys), data, identity
and sequence positions, indexes, foreign keys, views; identity columns
`GENERATED ALWAYS` are loaded with `OVERRIDING SYSTEM VALUE`, generated columns
are left out. SQLite: foreign keys off, tables as stored, data, indexes and
triggers, `sqlite_sequence`, views. The tests dump the fixtures, restore the
script into an empty database and require the second dump to equal the first.
A failure after the download started appends `-- ERROR: …` so the file does not
look complete.

MySQL and MariaDB: `CREATE DATABASE IF NOT EXISTS`/`USE` per database, tables
from `SHOW CREATE TABLE` (so indexes, foreign keys and the `AUTO_INCREMENT`
counter come with them), data with `FOREIGN_KEY_CHECKS` and `UNIQUE_CHECKS`
off, views rebuilt from `information_schema.views` without the schema
qualifiers and the definer (so a dump can be restored under another database
name). Values are `QUOTE()`d; binary and spatial columns are hex (`X'…'`), `BIT`
is a bit string, the session runs in UTC. SQL Server: schemas, tables rebuilt
from the catalogs (identity, defaults, computed columns, primary key, unique and
check constraints), data wrapped in `SET IDENTITY_INSERT`, then
`DBCC CHECKIDENT … RESEED`, plain indexes, foreign keys, and views through
`EXEC(N'CREATE VIEW …')` because `CREATE VIEW` must start a batch. The script
reads with READ COMMITTED (snapshot isolation is not always enabled), so rows
written during the dump can make tables disagree with each other. Columns of
type `timestamp`/`rowversion` and `sql_variant` are left out and noted in the
script; computed columns are recreated, their values are not dumped.

Not in v1: triggers, procedures, grants, extensions, comments, ownership,
`OWNED BY` of sequences, partitioned and foreign tables, materialized views
(PostgreSQL); MySQL: events, stored routines, triggers, partitions beyond what
`SHOW CREATE TABLE` prints, sequences (MariaDB); SQL Server: triggers, synonyms,
sequences, user-defined types, columnstore/XML/spatial indexes, full-text,
temporal and in-memory tables; Valkey/Redis.

## Tools around the data

**Sort (MongoDB).** The collection view's `sort {field: -1}` field takes a
mongo-shell document and replaces the column-header sort; values must be 1, -1
or `{$meta: ...}`. It applies to the view and to the exports.

**Export (SQL).** The table page exports the rows the filter selects (all of
them, not one page) as CSV, JSON, JSON lines or `INSERT` statements. Console
results export as CSV/JSON/JSON lines by running the single read-only statement
again, in a read-only context. Values are written whole; NULL is an empty CSV
field and JSON `null`; binary values are `0x` hex text. `INSERT` reuses the
dump's server-side value quoting.

**Foreign keys.** `ForeignKey` carries structured columns and the referenced
table next to the display text, for all engines (JSON aggregation in PostgreSQL,
`CHAR(31)`-separated lists in SQL Server). Cells of foreign key columns link to
the referenced rows, using `m[column]=value` conditions that travel as query
parameters (`ReadRequest.Match`, bound as parameters, shown as removable chips).
The Structure tab lists the keys of the table and the tables referencing it
(`ReferencedBy`, same schema only, at most 500 tables).

**Code snippets.** `internal/snippet` generates a program per language (Go, Java,
Python, PHP, TypeScript, JavaScript) for the current collection search or table
view. MongoDB queries are embedded as Extended JSON that each driver parses, so
BSON types survive; SQL uses each language's usual library with the statement
`SelectSQL` renders (match values written in as literals; for display only).
Snippets read connection settings from environment variables and never contain
the saved URI. Tests parse the Go output and syntax-check Python and JavaScript
when the interpreters exist.

**Relation diagrams.** `internal/erd` lays tables out in columns (referenced
tables left, longest-path layering, barycenter ordering, cycles cut) and draws
SVG itself; no JavaScript. Tables without relations sit in a grid below. The page
`/c/{conn}/erd/{schema}` (optionally `?table=` for one table and its neighbours)
offers SVG and Mermaid downloads. Foreign keys into other schemas are counted,
not drawn; at most 120 tables are read. Names are escaped when drawn and the SVG
download carries a restrictive CSP.

**Aggregation designer (MongoDB).** `/c/{conn}/db/{db}/{coll}/pipeline` is a stage
list: operator, enabled switch, mongo-shell body, move and remove buttons. Every
action posts the whole form, so state lives in the page and the designer works
without JavaScript; htmx only swaps the result. A run previews each stage by
running the enabled stages up to it plus `$limit 20` (30 s in total, at most 20
stages). Field names for completion come from a 50-document sample for the
first stage and from the previous stage's output after that. `complete.js`
(about 130 lines, shared with the SQL console) shows the completion list; nothing else is scripted. `$out`,
`$merge`, `$function`, `$accumulator` and `$where` are refused, so a preview
never writes or runs server-side code. The pipeline can be opened in the
collection view (Aggregate) or as a code snippet.

**Console library and completion (SQL).** Every run of the console is kept in a
per-user, per-connection history (50 entries, identical texts collapse), and
named scripts can be saved (200 per connection; saving under an existing name
replaces it). Both live in the account database (`scripts` bucket) and go away
with their connection or user; an instance without an account database shows no
library. In the console, `complete.js` loads `/c/{conn}/console/words` (tables
and columns of up to 300 tables) on first use and offers keywords, table names,
column names and, after `table.`, that table's columns.

**Explain.** The console's Explain button shows the plan of a single SELECT
(`EXPLAIN` on PostgreSQL, MySQL and MariaDB, `EXPLAIN QUERY PLAN` on SQLite). It
never uses `ANALYZE`, so the query is not executed. SQL Server needs a session
setting around the statement and is not supported.

**CSV import.** "Import CSV" on an editable table (primary key, not a view,
connection not read-only) uploads a file of up to `DATAHELMSMAN_MAX_IMPORT_MB` (default 64). The header row maps to
columns by name (exact, then case-insensitive); the delimiter is `,`, `;` or
tab; empty fields can become NULL. Everything runs in one transaction with a
prepared insert, so a bad row rolls the whole file back and the error names the
line. "Dry run" rolls back at the end and only reports the row count. At most
200,000 rows per import.

**Name search.** The search box in the explorer finds tables, views and columns
whose name contains the text (case-insensitive, at most 200 hits, at most 2000
tables walked). It reads the catalogue only, never table data; each hit links
to its table.

**Schema comparison.** "Compare schemas" lays a schema of this connection next
to a schema of any SQL connection the user may use (the target gets the same
access check as the one in the path). `sqldb.DiffGraphs` compares base tables
by name, case-insensitively: tables on one side only, and per column the type,
nullability, default and primary key membership, plus foreign keys. Types are
compared as text, so two engines report notation differences. It is a report;
no migration script is generated. Schemas beyond the diagram limit (120 tables)
are cut, and the page says so.

**Edit page.** "Edit page" turns the current page of an editable table into one
form: every plain value is an input, with a NULL box and a Delete box per row.
Saving sends only the changed cells, together with the values the page was
loaded with, and `DB.ApplyChanges` runs all updates and deletes in one
transaction. Each updated row is locked and its changed columns are compared
with the loaded values (otherwise `ErrConflict`), so one stale or invalid row
undoes the whole batch; the error names the failing change. Keys, binary,
multi-line and long values are not editable there (use the record form). At
most 500 rows; with `DATAHELMSMAN_NO_DELETE` the Delete boxes are ignored.

## Shell, tabs and query panel

Every page of a connection (Mongo, SQL, storage) is rendered by `ui.Workspace` into one IDE shell: a single
"DataHelmsman" menu (Tasks, View, Theme, Admin), an explorer, the main area with one or more panes and a status bar.
The content of Mongo (documents), SQL (tables) and storage stays separate; only the shell is shared.

- **Explorer:** two panes like a database IDE. Top: the connections (filter, `+` new, reload; one click selects, a double
  click opens the start page). Bottom: the tree of the selected connection via `/c/{conn}/tree`,
  `/c/{conn}/sqltree/{schema}`, `/c/{conn}/mongotree/{db}`, with a filter that runs in the browser (`shell.js`). The tree
  follows the focused pane's connection. The divider is draggable (`datahelmsman.explorer.height`).
- **Panes:** `.panes` holds any number of `section.pane`; each has its own tab bar, `#content` and query panel. Only the
  focused pane carries the ids (`content`, `ctx`, `panel-body`, …): `panes.js` parks the ids of a pane in `data-sid`
  when it loses the focus, so the server's `hx-target="#content"` and the existing fragments need no change. A pointer
  or focus event inside a pane focuses it before htmx handles the click. `<template id="pane-template">` is rendered by
  the same Go function as a pane. Split copies the active tab into a new pane to the right.
- **Fragments:** links swap `#content` of the focused pane; for `HX-Request` (not history restore) the server returns a
  fragment (`<title>`, `ContextRoot`, out-of-band status bar). Partial handlers check `HX-Target` (`results`, `designer`).
- **Tabs:** the server decides what is a tab (`tabFor`: SQL table, Mongo collection, ERD, pipeline) and describes
  the page in `.ctx` (`data-*`, including `data-status`). `tabs.js` keeps panes and tabs in `sessionStorage`
  (`datahelmsman.tabs.v2`, max 16 per pane); after a reload the server-rendered page belongs to the focused pane and the
  others are loaded again, each taking the focus while loading (`DCPanes.loadIn`). The window URL follows the focus.
- **Query panel:** every pane has one, filled from `data-panel-url`: the SQL console (`/c/{conn}/console?panel=1`) or
  the Mongo search form (`.../{coll}/query`), so a console always belongs to its pane. Visibility and height are kept
  in `localStorage`; Ctrl+` toggles the focused pane's panel. Opening `/c/{conn}/console` directly opens the panel.
- **Status bar:** connection, kind, read-only and `via ssh` of the focused pane.
- **Theme:** Catppuccin Latte/Macchiato via `--ctp-*` tokens; `theme.js` (auto/dark/light) runs in the head.
- **Icons:** `ui/icons/sprite.svg` built by `icons/build.py` from catppuccin/vscode-icons (MIT, `LICENSE` alongside).

## Desktop editions

Three programs share `internal/bootstrap` (database, encryption box, accounts, pool) and the web handler:

- `cmd/datahelmsman` – multi-user server, cgo-free. `datahelmsman desktop` is its single-user variant: listener on `127.0.0.1:0`,
  one local admin (`local@datahelmsman.local`, random password never shown), `web.Options.Desktop` adds `GET /desktop/start?token=…`
  (constant-time compare, single use) and `loopbackOnly` (Host must be a loopback name, against DNS rebinding); the window is a
  Chromium-family browser in `--app` mode with its own `--user-data-dir`.
- `cmd/datahelmsman-desktop` – native window with Wails v2 (system webview), the only place with cgo and the toolkit. The web handler is
  the asset handler, so there is no listener. `Desktop.Embedded` replaces cookies by one fixed session of the local user
  (`sessionStore.fixed`), because the webview's asset scheme has no reliable cookie jar. Three wrappers close the webview's gaps:
  `followRedirects` resolves HTTP redirects in-process (the scheme shows the redirect body instead), `downloads` diverts
  `Content-Disposition: attachment` responses into a native save dialog and answers 204, and window size/position are kept in
  `window.json`. SQLite uses `sqldb.AnyDir`, which accepts any absolute path (a server confines files to one directory);
  `Connection.ValidateFor(true)` skips the "relative name" rule. `DATAHELMSMAN_DESKTOP_SCRIPT` (only in builds made with `-tags testhook`) runs a JavaScript file on every page
  load, as a test hook for driving the window.
- Single-user mode hides the account, sign-out and admin entries (`ui.Nav.Single`).

## SSH tunnels

`internal/tunnel` forwards connections through an SSH server using
`golang.org/x/crypto/ssh` in-process (no ssh binary, no listening port, no
cgo). `Tunnel.Dial` has the signature of the drivers' dialers; the pool hands it
to `sqldb.Options.Dial` (pgx `DialFunc`, go-sql-driver registered dialer,
go-mssqldb `Connector.Dialer`) and `mongo.ConnectVia` (`SetDialer`), so every
connection, also to each replica-set member, goes through the tunnel and the
jump host resolves the names. SSH channels refuse deadlines, so a channel is
relayed through `net.Pipe`.

`config.Connection.SSH` (`tunnel.Config`) is stored sealed (`store.Connection.SSH`,
context `<id>/ssh`) next to the sealed URI. The host key fingerprint is pinned:
`tunnel.Probe` reads it when the connection is saved (or the address changed),
`Tunnel` refuses a different key and refuses to connect without a pinned one.
Editing with empty secret fields keeps the stored ones (`Pool.mergeTunnel`).
Tests use `tunnel/tunneltest`, an in-process SSH server that counts forwarded
dials; the integration test proves every engine of the dev stack works through it.

## File storage (S3, SFTP, local folders)

`internal/storage` defines `FS` (List, Open, Put, Mkdir, Remove, Rename) with two
backends: `S3` (minio-go, pure Go; first path part is the bucket unless the URI
fixes one, directories are key prefixes, renaming prefixes is unsupported) and
`SFTP` (pkg/sftp over the SSH connection of the connection's tunnel; uploads go
to a temporary name first). Kinds `s3` and `sftp` are `config.IsStorage`; `IsSQL`
excludes them, so every table-oriented code path stays unreachable. For `sftp`
the `SSH` settings are the server settings and the URI is the start directory.

Kind `local` (`storage.Local`) is a folder of this machine and exists only where
`Pool.AllowLocalFiles` was called, which the two desktop editions do. All access
goes through an `os.Root`; `ownDir` (database and key) is refused and hidden even
when it lies inside the chosen folder. `Put` writes a temporary file and renames
it over the target, keeping its permissions.

`FS.Put` overwrites only with `replace`; without it the result is `ErrExists`,
also when the file appeared during the upload. Local and SFTP link the temporary
file into place (falling back to check-then-rename where hard links do not
exist, which leaves a small window). S3 sends `If-None-Match: *`; files above one
part (16 MiB) are assembled through `minio.Core`, because `PutObject` drops the
condition when completing a multipart upload. A server without conditional writes
is not covered by the integration test.

`storage.Copy` (started as a task by `Pool.StartFileCopy`) lists the whole
source first, checks names (`ValidName`, so an object key cannot climb out of a
folder) and clashes against the target, and only then writes. Files are streamed
one after the other through a pipe; a source that delivers fewer or more bytes
than announced fails the `Put`, which leaves the old target file. Limits:
100 000 entries, 64 levels.

`Pool.Storage*` clean every path (`storage.Clean` rejects `..`), refuse changes on
read-only connections and map backend errors. The web layer (`web/storage.go`,
`ui/storage.go`) is the third view next to documents and tables: directory
listing, preview, download (`fileRaw` serves only png/jpeg/gif/webp inline,
everything else as attachment with a sandboxing CSP), upload/mkdir/rename/delete,
lazy explorer tree. Tests: `tunneltest` (in-process SSH + SFTP server) and
`gofakes3` for unit tests; the dev stack has real `sftp-dev` and `s3-dev`
containers for `task test:integration`.

Integration with the data tools (`web/storage_link.go`): imports take
`storage_conn` + `storage_path` instead of an upload (`openFromStorage` checks
the connection is usable, the path is clean and the size is under the body
limit). Saving an export is `POST /c/{conn}/save-to-storage`: the `source` (only
a path below that connection ending in an export endpoint) is replayed as a GET
through the gated mux (`Server.app`) into a `capture` response writer whose body
is an `io.Pipe` read by `StoragePut`, so nothing is spooled; the file name comes
from the export's `Content-Disposition` unless the user typed one.

## Copying between SQL databases

`sqldb.Copy` reuses the dump building blocks and runs the statements on the
target one by one, in one transaction on a connection that is discarded
afterwards. An engine implements `copier` and either `txCopier` (PostgreSQL, SQL Server,
SQLite) or `swapper` (MySQL, MariaDB, whose DDL commits by itself: staging
database, `RENAME TABLE`, keys and views, exchange back on failure; once the
exchange starts a cancel is not followed). The preview is the same code path
with `DryRun`: for a `txCopier` drops and structure are executed and rolled
back, so missing types and dependants are reported by the server; a `swapper`
only builds the tables in staging and checks references from the catalog.
The same database on both sides is refused after asking the servers.

## Key-value servers (Redis, Valkey)

`internal/kv` wraps go-redis (the only importer, like the Mongo and SQL drivers) and has no UI code. `ParseURI` accepts
`redis://` and `rediss://` with only the `skip_verify` option; `Connect` takes the tunnel's dial function (`Options.Dialer`).
Listing is SCAN with a COUNT hint and a page size, the explorer tree scans at most 20000 keys per level and says when it
stopped. `Get` caps collections at `MaxItems` and strings at `MaxValue`. The console (`Exec`) splits a line like
redis-cli, applies `Policy` (never: state-changing, blocking, admin commands; read-only: an allow-list of read commands;
no-delete: a list of commands that remove) and prints replies in redis-cli format. Kind `redis` is `config.IsKV`; it is
excluded from `IsSQL`. `Pool.KV*` caches one client per connection (closed with the tunnel on edit), enforces read-only
and maps errors (`ErrKeyNotFound`). The web side has its own pages (`/c/{conn}/keys`, `key`, `kvinfo`, `kvtree`,
`kvconsole`); key pages are tabs keyed by name, the console is the pane's query panel.

## Cassandra and ScyllaDB (CQL)

`internal/cql` wraps gocql (its only importer) and has no UI code. `ParseURI` accepts `cassandra://` with the options
`tls` and `skip_verify`; the SSH tunnel plugs in as `ClusterConfig.Dialer`. Keyspaces, tables, columns and indexes come
from `system_schema`. `Read` builds a quoted `SELECT` and returns one page with the paging state as cursor; values are
rendered to text and cut at `MaxCell`. `Policy.Check` guards the console: `USE`, `GRANT`, `REVOKE` and role statements
are never allowed, read-only connections allow `SELECT`/`LIST`, no-delete refuses `DELETE`, `DROP`, `TRUNCATE` and batches
that delete. Kind `cassandra` is `config.IsCQL`, excluded from `IsSQL`. `Pool.CQL*` caches a client per connection. Web:
`/c/{conn}/cqltable`, `cqltree`, `cqlconsole`; tables are tabs keyed by keyspace and table.

## Couchbase

`internal/cb` is plain `net/http` against `/query/service` (the SSH dialer becomes the transport's `DialContext`), so there is
no SDK. Collections come from `system:keyspaces` (a row without bucket is the default collection of that bucket), pages are
`ORDER BY META().id LIMIT n+1 OFFSET`, the cursor is the offset. `Policy.Check` scans the words of a statement outside
literals and comments; read-only additionally sets `readonly: true` in the request so the server itself refuses writes.
Queries ask for `request_plus` consistency; sequential scans of a collection
without an index can still miss recent writes. Kind `couchbase` is `config.IsCB`, excluded from `IsSQL`. Web: `/c/{conn}/cbcollection`, `cbtree`, `cbconsole`.

## Oracle, Firebird, Exasol, libSQL, QuestDB, H2

Each has a dialect in `internal/sqldb` (`oracle.go`, `firebird.go`, `exasol.go`, `libsql.go`, `questdb.go`, `h2.go`) behind the same `Dialect`
interface as the others. Oracle uses the `ALL_*` views, `OFFSET … FETCH NEXT` and `:n` placeholders; Firebird reads
`RDB$` system tables and rebuilds the definition from the structure; libSQL reuses the SQLite dialect over the Turso
HTTP driver (no dial hook, so SSH tunnels are refused for it, and read-only transactions are not available, `noReadTx`).
Exasol (`exasol.go`) reads `EXA_ALL_*`, needs an ORDER BY for any OFFSET, and its websocket driver has neither a dial hook
nor usable transactions with autocommit on, so `exasolConnector` makes `BeginTx` a no-op (statements commit as they run).
Because of that, `ApplyChanges` (more than one change) and `ImportCSV` return `ErrNoTransactions` on engines whose
dialect has the `noTransactions()` marker. Engine-side read-only sessions exist only for the engines that offer them;
for the others the SQL classifier is the sole guard (documented in the README). H2 runs in its `-pg` server mode over pgx with a dialect over `INFORMATION_SCHEMA`.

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
- In-memory sessions (HttpOnly, SameSite=Lax, `Secure` when the public URL is
  https, bounded count; anonymous and idle ones are evicted first).
- CSRF: per-session token, sent by htmx through `hx-headers` on `<body>` and by
  forms as `_csrf`. All non-GET requests require it. mongo-express'
  `_method` override is dropped; htmx sends real PUT/DELETE.
- Rate limits on sign-in, registration, second factor and passkey requests
  (10 / 15 min) and the sign-in pages (100 / 15 min) per peer address, in a
  bounded table. `X-Forwarded-For` counts only with
  `DATAHELMSMAN_TRUSTED_PROXY=1`.
- Request bodies are capped (1 MiB before sign-in); the server has read, write
  and idle timeouts, which streaming downloads extend.
- Every response carries CSP, `nosniff`, `X-Frame-Options: DENY` and
  `Referrer-Policy`, plus HSTS over https; pages are `no-store`. htmx needs
  `'unsafe-eval'`.
- Health check (`DATAHELMSMAN_HEALTH_PATH`, default `/status`) is outside the
  gate; 503 when no configured server is reachable. The answer is cached and
  carries no details.
- Redirect targets are built from `BaseURL` only, never from the request.
- Static assets are served without authentication (deliberate deviation).

## Known limitations

- Read-only on engines without a read-only mode rests on the statement
  classifier alone.
- Console history and named scripts can be changed in read-only mode; they are
  application data.
- `datahelmsman desktop` passes its one-time start token in the URL.
- `skip_verify=true` and `secure=false` are only warned about in the log.
- No password reset by email (there is no mail sending; an admin resets), no
  OIDC, no way to move a connection to another owner, sessions do not survive a
  restart.
