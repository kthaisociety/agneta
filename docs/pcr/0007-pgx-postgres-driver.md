# PCR-0007: Talk to Postgres through pgx

**Status:** Accepted

**Date:** 2026-11-29

## Convention

Go code MUST reach Postgres through `github.com/jackc/pgx/v5`, with one `pgxpool.Pool` opened at startup in
`internal/db` and passed to whatever needs it.

## Why

pgx is the most used Postgres driver for Go and is already in `go.mod` for goose (PCR 0006). Its native
interface offers what `database/sql` doesn't, such as batches and `COPY`. One pool shared by the whole process stops connections being opened per request.

## How to apply

- Open the pool with `db.Open`. It pings Postgres, so an unreachable `DATABASE_URL` stops startup with one
  line (PCR 0005).
- Use `pgxpool` and `pgx` directly, not `database/sql`, except through `stdlib.OpenDBFromPool` for a library
  that needs a `*sql.DB`, such as goose. Another driver or an ORM needs a new PCR first.
