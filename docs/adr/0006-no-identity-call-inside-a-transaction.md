# 0006. Never call identity-service inside a database transaction

Status: Accepted

Date: 2026-12-13

Scope: `internal/signin`: `serveCallback`, `refresh`

## Context
The callback and the refresh both ask identity-service something and then write to Postgres (ADR 0005). Wrapping
the whole request, network call included, in one transaction would be simpler: one all-or-nothing block, and the
refresh token locked while identity-service answers. But the transaction would hold a pooled connection, and any
row it has touched, for as long as identity-service takes, which under a slow identity-service starves every
other request of connections.

## Decision
`Identity` methods (`Finish`, `Refresh`) MUST NOT be called inside `Store.inTx` or while any transaction is open.
Look first without spending, call identity-service, then spend and write in one short transaction.

## Consequences
- Two refreshes with the same token can both reach identity-service; only the first to spend the token gets new
  tokens (ADR 0005), so identity-service may be asked once more than needed.
- A slow or failing identity-service never holds a database connection.
