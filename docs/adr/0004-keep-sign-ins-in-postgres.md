# 0004. Keep sign-ins in Postgres, and allow the fake identity-service on staging

Status: Accepted

## Context
ADR 0003 kept sign-ins in memory until reports were stored in Postgres, and allowed the fake identity-service
only for local work. Reports are now stored (ADR 0002), and staging runs on the fake until identity-service is
ready (IT-88). Every deploy restarts agneta, and with sign-ins in memory every restart signed every tester out.

## Decision
Replaces two points of ADR 0003; the rest of it stands.
- Everything sign-in keeps is in Postgres: grants, authorization codes, access and refresh tokens, and
  sign-ins in progress. Nothing sign-in-related lives in memory, in production or in tests.
- agneta's own tokens, codes and states are stored only as SHA-256 hashes. identity-service's refresh token is
  stored as given, since agneta must send it back.
- The `signin` package owns these tables and their queries, using the shared pool (PCR 0007); `internal/db`
  knows nothing about sign-in. The migrations live with the others (PCR 0006).
- Spent codes and tokens, and revoked grants, are deleted. "Never updated or deleted" in AGENTS.md covers
  interview Records, not sign-in state.
- A database failure while checking or refreshing a token is a server error. It never counts as an unknown
  token, so it never signs anyone out.
- The fake identity-service (`IDENTITY_FAKE=true`) may run locally and on staging, with synthetic people and
  data only, never in production. Its people are `test.`-prefixed `kthais.com` addresses, plus one at
  `kthais.example` for the refused case.

## Consequences
- A restart or redeploy keeps everyone signed in, and more than one replica can run.
- Sign-in needs Postgres, so its tests are skipped without `TEST_DATABASE_URL`.
- Expired and spent rows pile up until a cleanup is built.
- identity-service's refresh token is readable by anyone who can read the database; protecting it comes with
  the real identity-service.
