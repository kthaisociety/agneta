# PCR-0008: The service applies its migrations at startup

**Status:** Accepted

**Date:** 2026-12-09

## Convention

agneta MUST apply the goose migrations embedded from `internal/db/migrations/` at startup, after connecting to
Postgres and before serving. A migration that fails stops startup. Startup never runs a down migration.

## Why

Staging's database starts empty, and nobody runs goose against it after each deploy (IT-131). Migrating at
startup brings every environment's schema up to date with the image it runs, local work included.

## How to apply

- Write migrations with PCR 0006; nothing else is needed to deploy them.
- A rollback to an older image runs against the newer schema, since only `up` runs. A migration must keep the
  previous version working: add first, and rename or drop in a later release.
- Keep migrations fast. Startup waits for them, and goose's advisory lock makes other instances wait too.
