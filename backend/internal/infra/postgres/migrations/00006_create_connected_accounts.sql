-- +goose Up
-- Email accounts members connect, so far only Gmail. Each belongs to one user
-- and holds only the refresh token, sealed by connectedaccount and bound to
-- the user and the row's id, so storage hands out an id before the insert.
CREATE TABLE connected_accounts (
    id                       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id                  bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    provider                 text NOT NULL CHECK (provider IN ('gmail')), -- each new provider widens the list
    email                    text NOT NULL CHECK (char_length(email) BETWEEN 3 AND 254), -- from emailaddress.Parse
    oauth_subject            text NOT NULL CHECK (oauth_subject <> ''), -- the provider's sub, the account's lasting ID
    refresh_token_key_id     text NOT NULL CHECK (refresh_token_key_id <> ''),
    refresh_token_ciphertext bytea NOT NULL CHECK (octet_length(refresh_token_ciphertext) > 0),
    needs_reconnect_since    timestamptz, -- NULL: the provider accepted the token when last used
    created_at               timestamptz NOT NULL,
    -- What the member calls the account, shown instead of its address; NULL
    -- until they choose one.
    name                     text CHECK (name <> '' AND char_length(name) <= 64),
    -- The account's mark, one of the eight account colours of web/DESIGN.md,
    -- given at connect: the lowest the member's other accounts use least.
    color                    smallint NOT NULL CHECK (color BETWEEN 1 AND 8),
    -- As users_email_lowercase: emailaddress.Parse lowercases A to Z.
    CONSTRAINT connected_accounts_email_lowercase CHECK (email = lower(email COLLATE "C"))
);

-- One member connects a provider's account once; two members may each connect
-- it. Two providers may issue the same sub. It also serves listing a member's
-- accounts.
CREATE UNIQUE INDEX connected_accounts_user_provider_subject_idx ON connected_accounts (user_id, provider, oauth_subject);

-- An account removal is what is left to do for a disconnected account once
-- its row is gone: so far, revoking its refresh token at Google, which a job
-- does. The disconnect moves the token here in its transaction, so the job's
-- input holds only this row's id, never the token. user_id and account_id are
-- the deleted account's, which the sealed token is bound to. They are not
-- foreign keys: the account is gone, and the token can still be revoked if
-- its user is deleted before the job runs.
CREATE TABLE account_removals (
    id                       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id                  bigint NOT NULL,
    account_id               bigint NOT NULL,
    provider                 text NOT NULL CHECK (provider IN ('gmail')), -- as connected_accounts
    oauth_subject            text NOT NULL CHECK (oauth_subject <> ''), -- finds other connections of the same account
    refresh_token_key_id     text NOT NULL CHECK (refresh_token_key_id <> ''),
    refresh_token_ciphertext bytea NOT NULL CHECK (octet_length(refresh_token_ciphertext) > 0)
);

-- The job looks up whether another member connected the same account before
-- revoking; the unique index leads with user_id, so it cannot serve that.
CREATE INDEX connected_accounts_provider_subject_idx ON connected_accounts (provider, oauth_subject);

-- A connect state is one start of the Gmail connect flow: the callback
-- accepts it once, from the same session, before it expires. Only the state's
-- SHA-256 hash is kept; the PKCE verifier is kept as is, since the code
-- exchange sends it to Google. Both times come from the API's clock, and
-- expiry is checked in Go, as for emailed links.
CREATE TABLE transient.connect_states (
    state_hash    bytea PRIMARY KEY,
    user_id       bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    session_id    uuid NOT NULL REFERENCES transient.sessions (id) ON DELETE CASCADE, -- signing out ends the flow
    account_id    bigint REFERENCES connected_accounts (id) ON DELETE CASCADE, -- NULL: a new account; else the one to reconnect
    code_verifier text NOT NULL CHECK (code_verifier <> ''),
    created_at    timestamptz NOT NULL, -- the start, which the member's limit counts
    expires_at    timestamptz NOT NULL
);

-- Also serves counting a member's unfinished starts.
CREATE INDEX connect_states_user_id_idx ON transient.connect_states (user_id);
CREATE INDEX connect_states_session_id_idx ON transient.connect_states (session_id);
CREATE INDEX connect_states_account_id_idx ON transient.connect_states (account_id) WHERE account_id IS NOT NULL;
CREATE INDEX connect_states_expires_at_idx ON transient.connect_states (expires_at);

-- +goose Down
DROP TABLE transient.connect_states;
DROP TABLE account_removals;
DROP TABLE connected_accounts;
