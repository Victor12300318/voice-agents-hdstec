-- +goose Up
-- Tronco SIP direto (provider = 'sip'): quem pode ligar para o número.
-- sip_allowed_sources: IPs, faixas CIDR ou domínios do PBX. sip_username/sip_password: digest opcional.
ALTER TABLE phone_numbers ADD COLUMN IF NOT EXISTS sip_allowed_sources text[] NOT NULL DEFAULT '{}';
ALTER TABLE phone_numbers ADD COLUMN IF NOT EXISTS sip_username text NOT NULL DEFAULT '';
ALTER TABLE phone_numbers ADD COLUMN IF NOT EXISTS sip_password text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE phone_numbers DROP COLUMN IF EXISTS sip_allowed_sources;
ALTER TABLE phone_numbers DROP COLUMN IF EXISTS sip_username;
ALTER TABLE phone_numbers DROP COLUMN IF EXISTS sip_password;
