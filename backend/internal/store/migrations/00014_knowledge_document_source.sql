-- +goose Up
-- De onde o documento veio: nome do arquivo enviado ou URL importada. Vazio para texto colado.
ALTER TABLE knowledge_documents ADD COLUMN IF NOT EXISTS source text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE knowledge_documents DROP COLUMN IF EXISTS source;
