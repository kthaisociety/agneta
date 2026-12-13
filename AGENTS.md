# AGENTS.md

agneta: captures what KTHAIS Advisors know but never wrote down, so the Board keeps that guidance after they
leave. The MVP only collects knowledge: an interview skill submits a JSON report through this repo's MCP
server, which validates it and stores its records in Postgres. Nothing reads them back yet.

## Commands

- Test: `make test` (vet and race-detected tests, as the PR check runs them). The database tests run only with
  `TEST_DATABASE_URL` set, such as the local Postgres's URL; each gets its own new database there.
- Run: `cp .env.example .env`, `docker compose up -d`, then `make run`. Every setting comes from the
  environment (PCR 0005). The service stops at startup if Postgres at `DATABASE_URL` doesn't answer or a
  migration fails.
- Image: `docker build -t agneta .`
- Database: `docker compose up -d` starts local Postgres. The service applies the migrations in
  `internal/db/migrations/` at startup (PCR 0006, 0008); `go tool goose` is for `status`, `down` and new
  migrations. `docker compose down` stops it and keeps the data; `docker compose down -v` also deletes the data,
  for a fresh start.

## MVP

- **Interview skill**: an agent skill that runs an interview, gets the Advisor's approval and submits one
  report with the `submit_report` MCP tool.
- **Report**: one JSON file per interview: the interviewee's name, role and the date once at the top, then a
  list of question–answer segments. The schema lives in the `interview` package (issue #1).
- **MCP server**: this repo. `/mcp` serves `submit_report`, which validates the report against the schema
  (ADR 0001), and `check_access`, which the skill calls first. Claude signs in through agneta (ADR 0003),
  for now with a fake identity-service (`IDENTITY_FAKE=true`); `submit_report` finds the author through the
  sign-in. A valid report and its records are stored in Postgres in one transaction and acknowledged with
  `stored: true`. The author is not stored yet: the `reports` table has no column for it.
- Not in the MVP: the Mattermost bot, retrieval, transcription and private Sources.

## Rules

- Read `CONTEXT.md` for vocabulary, `docs/adr/` for decisions and `docs/pcr/` for conventions before
  changing a part they cover. Record a new decision as a new ADR or PCR, never by editing an accepted one.
- The backend is Go, with `go.mod` at the repo root; any SQL database is Postgres (PCR 0001, 0002).
- Skill output is untrusted. Validate every report in Go against its JSON Schema before anything is written
  to Postgres (PCR 0003). Schemas are `.json` files loaded with `go:embed`, never restated in Go (PCR 0004).
- Stored records are never updated or deleted. New information is a new record.
- Never return the author from an API, MCP tool or prompt that agents or the Board can reach.
- Interviews are personal data about named people. No real transcripts, reports or names in the repo,
  tests, fixtures or logs: use synthetic interviews, and `@example.com` or `test.`-prefixed `kthais.com`
  addresses (ADR 0004).
- PR titles and commits are Conventional Commits (`feat:`, `fix:`, `docs:`, …): they drive releases.
