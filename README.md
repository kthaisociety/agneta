# agneta
Capture what advisors and the board know but never wrote down, so they can be offboarded and the board still has guidance.

---

## Development

The backend is Go 1.27 or later, an MCP server with one tool, `submit_report` (docs/adr/0001). Run the tests the way the PR check does with `make test`.

Run it locally. The server needs Postgres: it stops at startup if `DATABASE_URL` doesn't answer.

```
cp .env.example .env
docker compose up -d
go tool goose up
make run
```

`docker compose up -d` starts a local Postgres and `go tool goose up` creates its tables (the settings come
from `.env`). The server doesn't create them itself yet, so run `go tool goose up` again after pulling a new
migration. The tables are described in docs/adr/0002.

The MCP server serves `GET /health`, which answers `ok`, and the MCP endpoint at `/mcp`. There is no sign-in yet. A valid report is stored in Postgres and answered with `{"accepted": true, "stored": true, "record_count": N}`. An invalid one gets a tool error listing every bad field, and nothing is stored. Use synthetic interviews only.

### Database tests

The tests in `internal/db` write to a real Postgres, kept apart from your dev data. They are skipped unless
`TEST_DATABASE_URL` is set. Create and migrate the test database once:

```
docker compose exec postgres createdb -U agneta agneta_test
GOOSE_DBSTRING='postgres://agneta:agneta@localhost:5437/agneta_test?sslmode=disable' go tool goose up
```

Then run the tests against it. `-count=1` stops Go from reusing a cached result, which can't see that the database changed:

```
TEST_DATABASE_URL='postgres://agneta:agneta@localhost:5437/agneta_test?sslmode=disable' go test -count=1 ./...
```

### Connect Claude

- **Claude Code** reaches localhost directly: `claude mcp add --transport http agneta http://127.0.0.1:8003/mcp`.
- **claude.ai, including voice in the mobile app**, calls connectors from Anthropic's servers, so it needs a public URL. Open a tunnel with `cloudflared tunnel --url http://127.0.0.1:8003 --http-host-header 127.0.0.1:8003` (the MCP SDK answers 403 to a tunnel's own `Host` header, to block DNS rebinding), then add a custom connector at claude.ai with the tunnel's URL plus `/mcp`. It then shows up in the mobile app too. Anyone with the URL can call the tool, so close the tunnel when you're done.

The interview schema lives in `internal/interview/schema.json`, with an example report next to it in `example.json`.
