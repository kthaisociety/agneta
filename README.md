# agneta
Capture what advisors and the board know but never wrote down, so they can be offboarded and the board still has guidance.

---

## Development

The backend is Go 1.27 or later, an MCP server with two tools, `check_access` and `submit_report` (docs/adr/0001, 0003). Run the tests the way the PR check does with `make test`.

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

The MCP server serves `GET /health`, which answers `ok`, and the MCP endpoint at `/mcp` with two tools, `check_access` and `submit_report`. A valid report is stored in Postgres and answered with `{"accepted": true, "stored": true, "record_count": N}`. An invalid one gets a tool error listing every bad field, and nothing is stored. Use synthetic interviews only.

Claude signs in through agneta (docs/adr/0003). Until identity-service is ready, a fake sign-in page inside agneta stands in for it: set `AUTH_DISABLED=false`, `IDENTITY_FAKE=true`, `AUTH_ALLOWED_EMAIL_DOMAIN=example.com` and `PUBLIC_URL` to where Claude reaches agneta. The page offers `ada@example.com` (signs in), `bo@example.org` (outside the domain: refused) and `cy@example.com` (revoked at the next hourly refresh). `AUTH_DISABLED=true` turns sign-in off; never use either setting outside local work.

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

- **Claude Code** reaches localhost directly: `claude mcp add --transport http agneta http://127.0.0.1:8003/mcp`. Only claude.ai can sign in, so use `AUTH_DISABLED=true` for this.
- **claude.ai, including voice in the mobile app**, calls connectors from Anthropic's servers, so it needs a public URL. Open a tunnel with `cloudflared tunnel --url http://127.0.0.1:8003 --http-host-header 127.0.0.1:8003` (the MCP SDK answers 403 to a tunnel's own `Host` header, to block DNS rebinding), set `PUBLIC_URL` to the tunnel's URL, and add a custom connector at claude.ai with that URL plus `/mcp`. Connect opens the fake sign-in page; it then shows up in the mobile app too. Anyone with the URL can sign in as a fake person, so close the tunnel when you're done.

The interview schema lives in `internal/interview/schema.json`, with an example report next to it in `example.json`.
