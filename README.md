# DataCraft

Web admin UI for MongoDB as a single Go binary (port of mongo-express), with
users, roles and per-user or shared connections. See `architecture.md`.

    task dev:stack:up   # development MongoDB servers
    task ci             # lint, test, build
    DATACRAFT_PUBLIC_URL=http://localhost:8081 ./bin/datacraft

Open the page and create an account: **the first account becomes the admin**,
later accounts wait for the admin to approve them. Then add connections on the
start page (or set `DATACRAFT_URI` to offer one connection to everybody).

| Variable | Meaning |
| --- | --- |
| `DATACRAFT_LISTEN` | listen address, default `127.0.0.1:8081` |
| `DATACRAFT_CONFIG_DIR` | holds `datacraft.db` (users, connections) and `secret.key`; **back up both together** |
| `DATACRAFT_SECRET_KEY` | 32-byte key (hex or base64) that encrypts saved URIs and TOTP secrets; default: generated `secret.key` |
| `DATACRAFT_PUBLIC_URL` | the address users open, e.g. `https://mongo.example.org`; needed for passkeys, `https` also makes the session cookie `Secure` |
| `DATACRAFT_URI` | a connection named `default`, shared with all users and not editable |
| `DATACRAFT_ALLOW_REGISTRATION` | `0` closes registration once an admin exists |
| `DATACRAFT_BASE_URL` | path prefix when served behind a proxy, e.g. `/mongo/` |
| `DATACRAFT_HEALTH_PATH` | unauthenticated health check, default `/status` |
| `DATACRAFT_PAGE_SIZE`, `DATACRAFT_MAX_IMPORT_MB` | documents per page (1–200); upload limit |
| `DATACRAFT_READ_ONLY=1`, `DATACRAFT_NO_DELETE=1` | refuse all writes / only deletes, for everybody |
| `DATACRAFT_DEBUG=1` | debug logging |

Run it behind TLS (a reverse proxy is fine): passwords and sessions travel in
every request. The old `DATACRAFT_AUTH`, `DATACRAFT_USER` and `DATACRAFT_PASSWORD`
no longer exist; an existing `connections.json` is imported once as shared
connections of the first admin.
