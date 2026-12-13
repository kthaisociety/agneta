# 0005. Spend a sign-in token in the same transaction as what it pays for

Status: Accepted

Date: 2026-12-13

Scope: `internal/signin`: `serveCallback`, `tradeCode`, `refresh`, and `Store.inTx`

## Context
ADR 0004 moved sign-ins to Postgres and requires that a Postgres failure never signs anyone out. A request at
`/auth/callback` or `/oauth/token` spends something (a sign-in in progress, a code or a refresh token) and
writes what it buys (a grant and a code, or new tokens). If the spend commits and the write then fails, the
Advisor has lost the thing they spent and got nothing for it. Spending first, as the in-memory store did, was
the alternative; it loses the token whenever Postgres fails part-way.

## Decision
- A handler that spends a sign-in in progress, a code or a refresh token MUST spend it inside the same
  `Store.inTx` transaction as every write that spend pays for, so either both commit or neither does.
- A check that must happen before the spend, such as the callback asking identity-service, MUST look without
  spending (`peekPending`, `PeekRefresh`) and spend later inside the transaction.
- A code MUST still be spent when the trade then fails its redirect_uri or PKCE check: the transaction commits
  the spend and issues nothing (RFC 6749 §4.1.2, once only).

## Consequences
- A Postgres failure part-way leaves the code, refresh token or sign-in in progress usable, so Claude or the
  Advisor can simply try again.
- Two parallel spends of the same thing race on the `DELETE … RETURNING`; the loser sees ok false and stops.
- A new endpoint that spends something has to take this shape, or it breaks the "nothing is spent" promise
  in `signin.New`.
