# DataHelmsman

Web admin UI for MongoDB and SQL databases as a single Go binary (no cgo),
with users, roles and per-user or shared connections. MongoDB gets a document
view; PostgreSQL, MySQL, MariaDB, SQL Server, ClickHouse, Oracle, Firebird, Exasol, libSQL, QuestDB, H2 and SQLite get a table view with
SQL console, structure editor, dump, export, foreign key navigation and relation
diagrams. Both get code snippets (Go, Java, Python, PHP, TypeScript, JavaScript);
MongoDB also gets an aggregation pipeline designer. Redis and Valkey get a key view, Cassandra/ScyllaDB and Couchbase views of their own, and S3 and SFTP
a file browser. See `architecture.md`.

**Status: alpha. Licence: MIT.** Project page: <https://datahelmsman.github.io/datahelmsman/>. Binaries and container images are published with every `v*` tag (releases page and `ghcr.io/datahelmsman/datahelmsman`); `datahelmsman -version` prints the build.

    task dev:stack:up   # development servers: MongoDB x3, PostgreSQL, MySQL, MariaDB, SQL Server
    task ci             # lint, test, build
    DATAHELMSMAN_PUBLIC_URL=http://localhost:8081 ./bin/datahelmsman

## Try it on another machine

Needs Go 1.27 or newer (no cgo, no C toolchain), git and access to the repository.
Docker is only needed for the container and the development databases.

    git clone https://github.com/datahelmsman/datahelmsman.git
    cd datahelmsman
    mkdir -p bin && go build -o bin/datahelmsman ./cmd/datahelmsman    # or: task build

    mkdir -p /tmp/datahelmsman/sqlite
    DATAHELMSMAN_CONFIG_DIR=/tmp/datahelmsman \
    DATAHELMSMAN_SQLITE_DIR=/tmp/datahelmsman/sqlite \
    DATAHELMSMAN_PUBLIC_URL=http://localhost:8081 \
    ./bin/datahelmsman

Open <http://localhost:8081>, register (the first account is the admin) and add a
connection. Nothing else is required: SQLite works without a server: add a connection of
kind SQLite, enter a file name such as `demo.db` and tick "create the file if it
does not exist yet" (or put an existing `.db` file into `DATAHELMSMAN_SQLITE_DIR`).

To get real servers to look at, start the development stack (Docker, first start
pulls the images, SQL Server is large) and add connections with these URIs:

    task dev:stack:up      # or: cd stacks/dev && docker compose up -d --wait

| Kind | URI |
| --- | --- |
| MongoDB | `mongodb://mymongo:mymongo@localhost:28017/?authSource=admin` (a second one on `28018`) |
| PostgreSQL | `postgres://datahelmsman:datahelmsman@localhost:28030/datahelmsman_dev?sslmode=disable` |
| MySQL | `mysql://datahelmsman:datahelmsman@localhost:28031/datahelmsman_dev` |
| MariaDB | `mariadb://datahelmsman:datahelmsman@localhost:28032/datahelmsman_dev` |
| SQL Server | `sqlserver://datahelmsman:DataHelmsman%23Dev1@localhost:28033?database=datahelmsman_dev&encrypt=disable` |

These are throw-away development credentials. Stop the stack with
`task dev:stack:down`. The checks are `task ci` (lint, tests, build; `task setup`
installs the linter) and `task test:integration` (against the running stack).
If the machine is only reached over the network, set `DATAHELMSMAN_LISTEN=0.0.0.0:8081`
and `DATAHELMSMAN_PUBLIC_URL` to the address you open, and keep it behind TLS.

As a container (`Dockerfile`, `compose.yml`; settings in `.env`, see `.env.example`):

    cp .env.example .env    # set DATAHELMSMAN_PUBLIC_URL and DATAHELMSMAN_SECRET_KEY
    docker compose up -d --build

The image is a static binary on Alpine, runs as an unprivileged user with a
read-only root file system, and keeps users, saved connections and SQLite files
in the `datahelmsman-data` volume (`/data`). The port is published on 127.0.0.1
only; put a TLS proxy in front and set `DATAHELMSMAN_PUBLIC_URL` to its address.

Open the page and create an account: **the first account becomes the admin**,
later accounts wait for the admin to approve them. Then add connections on the
start page (or set `DATAHELMSMAN_URI` to offer one connection to everybody).

| Variable | Meaning |
| --- | --- |
| `DATAHELMSMAN_LISTEN` | listen address, default `127.0.0.1:8081` |
| `DATAHELMSMAN_CONFIG_DIR` | holds `datahelmsman.db` (users, connections) and `secret.key`; **back up both together** |
| `DATAHELMSMAN_SECRET_KEY` | 32-byte key (hex or base64) that encrypts saved URIs and TOTP secrets; default: generated `secret.key` |
| `DATAHELMSMAN_PUBLIC_URL` | the address users open, e.g. `https://mongo.example.org`; needed for passkeys, `https` also makes the session cookie `Secure` |
| `DATAHELMSMAN_URI` | a MongoDB connection named `default`, shared with all users and not editable |
| `DATAHELMSMAN_SQLITE_DIR` | the only directory SQLite databases may live in; unset disables SQLite connections. A SQLite connection is a file name relative to it |
| `DATAHELMSMAN_ALLOW_REGISTRATION` | `1` lets visitors register accounts that an admin approves; default off (the first account, the admin, can always register) |
| `DATAHELMSMAN_BASE_URL` | path prefix when served behind a proxy, e.g. `/mongo/` |
| `DATAHELMSMAN_HEALTH_PATH` | unauthenticated health check, default `/status`; a plain path, answers are cached for 10 s and carry no details |
| `DATAHELMSMAN_ALLOW_PRIVATE=1` | the multi-user server refuses connections to loopback, private, link-local and carrier-grade addresses (so users cannot probe the server's network); this allows them. The desktop edition is not restricted |
| `DATAHELMSMAN_TRUSTED_PROXY=1` | behind a reverse proxy that appends the client address to `X-Forwarded-For`: rate limits use it instead of the proxy's address |
| `DATAHELMSMAN_PAGE_SIZE`, `DATAHELMSMAN_MAX_IMPORT_MB` | documents per page (1–200); upload limit |
| `DATAHELMSMAN_READ_ONLY=1`, `DATAHELMSMAN_NO_DELETE=1` | refuse all writes / only deletes, for everybody |
| `DATAHELMSMAN_DEBUG=1` | debug logging |

Run it behind TLS (a reverse proxy is fine): passwords and sessions travel in
every request. The old `DATAHELMSMAN_AUTH`, `DATAHELMSMAN_USER` and `DATAHELMSMAN_PASSWORD`
no longer exist; an existing `connections.json` is imported once as shared
connections of the first admin.

## The interface

DataHelmsman looks like an IDE: one *DataHelmsman* menu (Tasks, View, Theme) on top, an explorer on the left (your
connections above, the tables, collections or files of the selected one below, each with a filter), tabs and content
in the middle, and a status bar. Open tabs and panes are remembered in the browser session.

- **Split:** the *split* button in a pane's tab bar (or *View → Split right*) opens the current tab in a new pane to the right;
  open something else there to compare two tables side by side. Clicking into a pane focuses it, and the explorer opens items in the focused pane.
- **Theme:** Catppuccin Latte (light) and Macchiato (dark); follows the system, *DataHelmsman → Theme* overrides it.
- **Query panel:** every pane has its own: SQL console or MongoDB search for the page shown in that pane. Toggle with `Ctrl+\`` or the *Queries* button in the status bar; drag its top edge to resize.
- **Icons:** from [catppuccin/vscode-icons](https://github.com/catppuccin/vscode-icons) (MIT, see `internal/web/ui/icons/LICENSE`).

## Servers that speak another engine's protocol

These need no kind of their own and are tested (`task compat:up`, `task test:compat`): **CockroachDB**,
**YugabyteDB** and **TimescaleDB** (kind PostgreSQL), **TiDB** and **Percona Server** (kind MySQL), **FerretDB** (kind
MongoDB; the explain plan looks different). **QuestDB** has its own kind because it has no PostgreSQL catalogs; it
has no keys, indexes or dump. Neon, Supabase and Aurora are plain PostgreSQL or MySQL. **Greenplum** (kind PostgreSQL) is *experimental*:
it should work like PostgreSQL but is untested, as there is no public image. Vertica is not supported. **H2** (started with `-pg`) has its own kind, `h2`:
its pg_catalog is too thin, so structure is read from INFORMATION_SCHEMA; no foreign keys, extra indexes or dump.

## Copying SQL tables

**Copy to…** on a table or a SQL connection copies a table or a whole schema to
another connection of the same kind: PostgreSQL, SQL Server, SQLite, MySQL or
MariaDB. A preview lists what is new, what would be replaced and what stands in
the way. Nothing is replaced without your consent, and nothing with `CASCADE`.

- PostgreSQL, SQL Server, SQLite: one transaction, so after an error or a cancel
  the target is as before.
- MySQL, MariaDB: the data is loaded into a `dhm_staging_…` database first,
  then exchanged with one `RENAME TABLE`; if keys or views fail afterwards it is
  exchanged back. The target database may have another name. Needs `CREATE` and
  `DROP`, and all privileges on `dhm\_%`.*. Should the program be killed in
  between, the previous tables are in a `dhm_old_…` database.

Procedures, functions, grants and comments are not copied, nor are triggers
(except SQLite). Own PostgreSQL types and extensions must already exist in the
target. On SQL Server, views of the target that are not copied stay and read
the new table.

## Redis and Valkey

Kind *Redis / Valkey* (`redis://[:password@]host:6379/0`, `rediss://` for TLS; also works with KeyDB and Dragonfly)
has its own view next to tables and documents: the explorer folds keys at `:`, the key list searches with a glob
pattern (SCAN, paged), a key page shows strings, hashes, lists, sets, sorted sets and streams (long ones are cut) and
edits strings, hash fields and expiry. The query panel is a command console. Read-only connections only allow
commands that read; "no delete" mode refuses commands that remove data, including setting an expiry; connection-changing commands (`CONFIG`,
`SELECT`, `SUBSCRIBE`, scripts, …) are never available, and `FLUSHALL`/`FLUSHDB` need a trailing `CONFIRM`. SSH
tunnels work like for databases.

## Cassandra and ScyllaDB

Kind *Cassandra / ScyllaDB* (`cassandra://[user:password@]host:9042[/keyspace]?tls=true&skip_verify=true`) has a CQL
view of its own: the explorer lists keyspaces and their tables and materialized views, a table page shows the columns
(partition and clustering keys marked), indexes, the definition and rows a page at a time (the driver's paging state is
the cursor, nothing scans a whole table). Rows are not edited by key; the query panel runs CQL. Read-only connections
only allow `SELECT`/`LIST`; "no delete" refuses `DELETE`, `DROP`, `TRUNCATE`; `USE`, `GRANT`, `REVOKE` and role
statements are never available. SSH tunnels work like for databases.

## Couchbase

Kind *Couchbase (self-hosted)* (`couchbase://user:password@host:8093?tls=true&skip_verify=true`, the query service; 18093 with
TLS) talks SQL++ over HTTP, no SDK. The explorer lists buckets and their `scope.collection`, a collection page shows
documents (id and JSON, 50 per page, in key order), the query panel runs SQL++. Read-only connections send the server's
own `readonly` flag; "no delete" refuses `DELETE`, `DROP` and `MERGE`; `GRANT`/`REVOKE` are never available. Documents
are not edited by form; use the console. SSH tunnels work. Cloud (Capella) is not covered.

## Oracle, Firebird, Exasol and libSQL

Own kinds with their own catalogs, same table view as the other SQL engines: *Oracle* (`oracle://user:password@host:1521/SERVICE`,
schemas are the visible owners, DDL from `DBMS_METADATA`), *Firebird* (`firebird://user:password@host:3050/path/or/alias`,
one schema), *Exasol* (`exasol://user:password@host:8563/schema?skip_verify=true`; no SSH tunnel, statements commit as they
run, so there is no rollback) and *libSQL / Turso* (`libsql://[:authToken@]host:8080?tls=false`; SQLite dialect over HTTP, so no SSH
tunnel). They are pure Go; see `task test:integration` for the containers used to check them.

Limits worth knowing: on Exasol an edit with more than one change and a CSV import are refused (there is no rollback, so
they could not be all-or-nothing). Where the engine or driver has no read-only transaction (libSQL, TiDB, Exasol and a few others), "read-only"
rests on the statement classifier alone; PostgreSQL, MySQL/MariaDB, SQLite and ClickHouse also enforce it in the session. For
real protection give such a connection a database account that can only read. `skip_verify=true` and `secure=false`
switch certificate checks or TLS off; saving such a connection writes a warning to the log. On a Couchbase collection without
an index, a page read right after a change may still miss it (the server scans sequentially); reload, or create an index.

## Agents (MCP)

An agent can work with your data sources through DataHelmsman without getting
their credentials. Each connection has a setting **Agents (MCP)**: *no access*
(the default), *may read*, or *may read and change*. The read-only and
no-delete modes apply on top.

Agents can list, read, create, change, delete single records and files, and
copy. They cannot drop or empty databases, schemas, tables or collections,
delete folders or buckets, or replace anything by creating or copying. Every
call is written to the log. Cassandra, Couchbase and the console views are not
offered to agents.

**Desktop.** Start the app, then register the bridge with your agent, for
example with Claude Code:

```sh
claude mcp add datahelmsman -- /path/to/datahelmsman mcp
```

`datahelmsman-desktop mcp` does the same. The bridge talks to the running app
over a local socket that only your user can open.

**Server.** Create a token on the account page. The endpoint is `/mcp` below the
base address and takes the header `Authorization: Bearer <token>`. Use HTTPS.

```sh
claude mcp add --transport http datahelmsman https://dhm.example.org/mcp \
  --header "Authorization: Bearer <token>"
```

Two things to know: whatever an agent reads is sent to its model provider, and
the access levels do not restrain an agent that can run commands as your own
operating system user, since that user can read the key and the database.

## SSH tunnel

A connection to MongoDB, PostgreSQL, MySQL, MariaDB or SQL Server can reach its
server through an SSH jump host: open **SSH tunnel** in the connection form,
enter host, user and password or private key. DataHelmsman speaks SSH itself, so
nothing has to be installed and no local port is opened. The host key is looked
up when the connection is saved and pinned; a server that later presents
another key is refused. Passwords and keys are stored encrypted like the
connection URI. When editing, leave secret fields empty to keep the stored ones.

## File storage: S3 and SFTP

Two more connection kinds browse files instead of tables or documents, in the
same window with the same explorer and tabs:

- **S3** for anything that speaks the S3 API (AWS, MinIO, Ceph, Cloudflare R2,
  Backblaze, Wasabi): `s3://ACCESS:SECRET@host:9000/bucket?secure=false`. The
  bucket is optional (without it all buckets are listed); `region=` and
  `pathstyle=0` are the only options.
- **SFTP** (what SSHFS shows, without mounting anything): choose *SFTP*, enter the
  start directory (`.` for the login directory) and fill in the **SSH tunnel**
  section with host, user, password or key. Nothing has to be installed and no
  FUSE is involved.

Storage is wired into the data tools: **imports** (SQL CSV and MongoDB JSON) can
read their file from a storage connection instead of an upload, and every export
link (table rows, collections, database dump) has a small ⇪ link that **saves the
export straight into a storage** without keeping it on the server.

Both list folders lazily in the explorer, preview text and images, download,
upload, create folders, rename and delete (read-only connections and
`DATAHELMSMAN_NO_DELETE` are respected). An upload or "Save to storage" only
overwrites an existing file when you tick **replace an existing file**, and never
under no-delete.

**Copy** on a file or folder copies it to any writable S3, SFTP or folder
connection, in every direction, as a background task with progress and cancel.
If a file exists at the target, nothing is copied unless you allow replacing.
A cancelled or failed copy keeps the files that were already complete.

An S3 connection can also use an SSH
tunnel. HTML and SVG files are never shown inline, only downloaded.

The desktop editions also offer **local folders** (give the full path). Nothing
leads out of the chosen folder, not even a symbolic link, and DataHelmsman's own
configuration directory stays hidden inside it. The multi-user server does not
offer folders.

## Desktop (Linux, Windows)

There are two ways to run DataHelmsman on your own machine, next to the multi-user web server:

**Native window: `datahelmsman-desktop`.** The same interface in a system webview (WebKitGTK on Linux, WebView2 on Windows),
single user, no sign-in, no network port. It keeps size and position, allows only one running instance, asks where to save
exports and dumps (native "save as" dialog), and opens SQLite files by their full path (`/home/me/app.db`,
`C:\Users\me\app.db`). Data lives in the config directory (`DATAHELMSMAN_CONFIG_DIR` to change it).

- Linux build (needs cgo plus `libgtk-3-dev` and `libwebkit2gtk-4.1-dev`): `task build:desktop`, then `./bin/datahelmsman-desktop`.
- Wayland shows the window icon only from a desktop entry: copy `packaging/linux/datahelmsman.desktop` to
  `~/.local/share/applications/` and `packaging/linux/datahelmsman.png` to `~/.local/share/icons/hicolor/256x256/apps/`
  (and put `datahelmsman-desktop` on your `PATH`). X11 and Windows use the embedded icon.
- Windows build (no cgo, cross-compiles from Linux): `task build:release` writes `dist/datahelmsman-desktop-windows-amd64.exe`.
  Windows 11 has the WebView2 runtime; on Windows 10 install the "Evergreen" runtime from Microsoft. The executable is not
  code-signed, so SmartScreen may warn.
- Only `cmd/datahelmsman-desktop` uses cgo and the toolkit (Wails); the web server `cmd/datahelmsman` stays cgo-free.

**App window in your browser: `datahelmsman desktop`.** Part of the normal server binary: it listens on a free loopback port,
signs you in through a one-time start link and opens Edge, Chrome, Chromium or Brave in app mode (no tabs, no address bar).
Closing the window ends the program. Use it where the native window cannot be built. Only requests with a loopback `Host`
header are answered, and the start link works exactly once.

`task build:release` also cross-compiles `dist/datahelmsman-linux-amd64` and `dist/datahelmsman-windows-amd64.exe` (the server).
