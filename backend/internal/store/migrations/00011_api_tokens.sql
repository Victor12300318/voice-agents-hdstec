-- +goose Up
CREATE TABLE IF NOT EXISTS api_tokens (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    created_by      uuid REFERENCES users(id) ON DELETE SET NULL,
    name            text NOT NULL,
    token_hash      text NOT NULL UNIQUE, -- SHA-256 do token; o token em si nunca é guardado
    token_prefix    text NOT NULL,        -- início do token, só para identificar na lista
    scope           text NOT NULL DEFAULT 'read_write', -- read | read_write
    last_used_at    timestamptz,
    expires_at      timestamptz,
    revoked_at      timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS api_tokens_org_idx ON api_tokens (organization_id, created_at DESC);

-- +goose Down
DROP TABLE IF EXISTS api_tokens;
