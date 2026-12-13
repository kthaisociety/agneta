-- +goose Up
-- Sign-in state (docs/adr/0004). The signin package owns these tables and their queries. agneta's own tokens,
-- codes and states are stored only as SHA-256 hashes; refresh_token is identity-service's, kept as given.
CREATE TABLE sign_in_grants (
    id text PRIMARY KEY,
    subject text NOT NULL,
    email text NOT NULL,
    refresh_token text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- Deleting a grant deletes everything issued for it, so its tokens and codes stop working at once.
CREATE TABLE sign_in_access_tokens (
    hash text PRIMARY KEY,
    grant_id text NOT NULL REFERENCES sign_in_grants (id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);

CREATE TABLE sign_in_refresh_tokens (
    hash text PRIMARY KEY,
    grant_id text NOT NULL REFERENCES sign_in_grants (id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);

CREATE TABLE sign_in_codes (
    hash text PRIMARY KEY,
    grant_id text NOT NULL REFERENCES sign_in_grants (id) ON DELETE CASCADE,
    challenge text NOT NULL,
    redirect_uri text NOT NULL,
    expires_at timestamptz NOT NULL
);

CREATE TABLE sign_in_pending (
    hash text PRIMARY KEY,
    claude_state text NOT NULL,
    challenge text NOT NULL,
    redirect_uri text NOT NULL,
    expires_at timestamptz NOT NULL
);

CREATE INDEX ON sign_in_access_tokens (grant_id);
CREATE INDEX ON sign_in_refresh_tokens (grant_id);
CREATE INDEX ON sign_in_codes (grant_id);

-- +goose Down
DROP TABLE sign_in_pending;
DROP TABLE sign_in_codes;
DROP TABLE sign_in_refresh_tokens;
DROP TABLE sign_in_access_tokens;
DROP TABLE sign_in_grants;
