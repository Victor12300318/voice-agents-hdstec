-- +goose Up
-- Um User pode participar de vários workspaces (Organizations), com um papel em cada um.
-- users.organization_id continua existindo e passa a guardar o último workspace usado.
CREATE TABLE IF NOT EXISTS workspace_members (
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    user_id         uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role            text NOT NULL DEFAULT 'member', -- admin | member
    created_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (organization_id, user_id)
);
CREATE INDEX IF NOT EXISTS workspace_members_user_idx ON workspace_members (user_id);

-- Quem já existe era o único usuário do seu workspace: vira administrador dele.
INSERT INTO workspace_members (organization_id, user_id, role, created_at)
SELECT organization_id, id, 'admin', created_at FROM users
ON CONFLICT DO NOTHING;

ALTER TABLE users ADD COLUMN IF NOT EXISTS name text NOT NULL DEFAULT '';
-- Criar workspace gasta as chaves de voz da plataforma, então é uma permissão por usuário.
ALTER TABLE users ADD COLUMN IF NOT EXISTS can_create_workspaces boolean NOT NULL DEFAULT false;
-- Sessões abertas antes da última troca de senha deixam de valer.
ALTER TABLE users ADD COLUMN IF NOT EXISTS password_changed_at timestamptz;
UPDATE users SET can_create_workspaces = true;

-- Convite para um workspace. Só o hash do link é guardado.
CREATE TABLE IF NOT EXISTS workspace_invites (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    email           text NOT NULL,
    role            text NOT NULL DEFAULT 'member',
    token_hash      text NOT NULL UNIQUE,
    invited_by      uuid REFERENCES users(id) ON DELETE SET NULL,
    expires_at      timestamptz NOT NULL,
    accepted_at     timestamptz,
    revoked_at      timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS workspace_invites_pending_idx ON workspace_invites (organization_id, lower(email))
    WHERE accepted_at IS NULL AND revoked_at IS NULL;

-- Link de uso único para um User definir uma senha nova.
CREATE TABLE IF NOT EXISTS password_links (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash  text NOT NULL UNIQUE,
    created_by  uuid REFERENCES users(id) ON DELETE SET NULL,
    expires_at  timestamptz NOT NULL,
    used_at     timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS password_links_user_idx ON password_links (user_id);

-- +goose Down
DROP TABLE IF EXISTS password_links;
DROP TABLE IF EXISTS workspace_invites;
ALTER TABLE users DROP COLUMN IF EXISTS password_changed_at;
ALTER TABLE users DROP COLUMN IF EXISTS can_create_workspaces;
ALTER TABLE users DROP COLUMN IF EXISTS name;
DROP TABLE IF EXISTS workspace_members;
