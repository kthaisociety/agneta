# 0003. Sign in through identity-service, with agneta as Claude's authorization server

Status: Accepted; sign-in storage and the fake's allowed use superseded by 0004

## Context
Before agneta is public, only kthais.com accounts may use `/mcp`, each report needs an author that agents and
the Board never see, and a broken sign-in must show before an interview starts. Claude needs tokens for
agneta, but only identity-service (IS) knows who someone is (IS ADR 0002).

## Decision
- agneta is Claude's OAuth authorization server, for exactly one client: Claude's published identity, with
  PKCE. Behind it, agneta asks IS who signed in, through the `Identity` interface only.
- Until IS is ready, a fake `Identity` inside agneta (`IDENTITY_FAKE=true`) stands in for it.
- Only `AUTH_ALLOWED_EMAIL_DOMAIN` (default `kthais.com`) gets in. A report's author comes from the sign-in,
  never from the report, and is never returned or logged.
- At each hourly refresh agneta asks IS again; a revoked person loses every token.
- The interview skill calls `check_access` before the first question.
- Sign-ins live in memory until reports are stored in Postgres.

## Consequences
- A restart signs everyone out, and only one replica can run.
- Revocation takes up to an hour.
- Only claude.ai can connect; another client needs a new decision.
- `AUTH_DISABLED` and `IDENTITY_FAKE` are for local work only.
- Open: agneta's public staging host (IT-88), and whether IS's tokens include `email`.
