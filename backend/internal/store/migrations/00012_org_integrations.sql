-- +goose Up
-- Integrações externas da Organization (ex.: Langfuse). Uma linha por tipo de integração.
CREATE TABLE IF NOT EXISTS org_integrations (
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    kind            text NOT NULL,
    enabled         boolean NOT NULL DEFAULT false,
    config          jsonb NOT NULL DEFAULT '{}'::jsonb, -- inclui segredos; a API nunca devolve os segredos
    last_status     jsonb NOT NULL DEFAULT '{}'::jsonb, -- resultado do último envio
    updated_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (organization_id, kind)
);

-- +goose Down
DROP TABLE IF EXISTS org_integrations;
