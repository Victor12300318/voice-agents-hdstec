-- +goose Up
-- Segredos do workspace e conexões de autenticação usados pelas ferramentas. A ferramenta guarda
-- só a referência (id); o valor é lido na hora da chamada e a API nunca o devolve.
CREATE TABLE IF NOT EXISTS workspace_secrets (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name            text NOT NULL,
    value           text NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS workspace_secrets_org_name ON workspace_secrets (organization_id, lower(name));

CREATE TABLE IF NOT EXISTS auth_connections (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name            text NOT NULL,
    kind            text NOT NULL,             -- bearer | basic | api_key
    header_name     text NOT NULL DEFAULT '',  -- api_key: nome do cabeçalho
    username        text NOT NULL DEFAULT '',  -- basic
    secret          text NOT NULL,             -- token, senha ou chave
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS auth_connections_org_name ON auth_connections (organization_id, lower(name));

-- +goose Down
DROP TABLE IF EXISTS auth_connections;
DROP TABLE IF EXISTS workspace_secrets;
