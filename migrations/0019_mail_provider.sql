-- +goose Up
-- The mailbox a student sends from: Gmail (google) or Outlook / Microsoft 365 (microsoft). One per student; rows
-- made before are Gmail.
ALTER TABLE gmail_connections ADD COLUMN provider text NOT NULL DEFAULT 'google' CHECK (provider IN ('google', 'microsoft'));

-- +goose Down
ALTER TABLE gmail_connections DROP COLUMN provider;
