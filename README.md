# go-mymongo-admin

Web admin UI for MongoDB as a single Go binary (port of mongo-express).
See `architecture.md`.

    task dev:stack:up   # development MongoDB servers
    task ci             # lint, test, build
    MYMONGO_URI=mongodb://mymongo:mymongo@localhost:28017/?authSource=admin ./bin/go-mymongo-admin

Environment: `MYMONGO_LISTEN` (default `127.0.0.1:8081`), `MYMONGO_URI`,
`MYMONGO_CONFIG_DIR`, `MYMONGO_DEBUG=1`, `MYMONGO_AUTH` (`none`|`basic`|`form`),
`MYMONGO_PAGE_SIZE`, `MYMONGO_MAX_IMPORT_MB`, `MYMONGO_READ_ONLY=1`, `MYMONGO_NO_DELETE=1`, `MYMONGO_USER`, `MYMONGO_PASSWORD`, `MYMONGO_BASE_URL`, `MYMONGO_HEALTH_PATH`.
