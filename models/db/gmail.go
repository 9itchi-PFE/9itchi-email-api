package db

import "time"

// GmailConnection maps table gmail_connections: the one mailbox a student sends from, Gmail or Outlook.
type GmailConnection struct {
	ID     string `db:"id" json:"id"`
	UserID string `db:"user_id" json:"user_id"`
	// Provider is core.ProviderGoogle (Gmail) or core.ProviderMicrosoft (Outlook, Microsoft 365).
	Provider       string    `db:"provider" json:"provider"`
	Email          string    `db:"email" json:"email"`
	EncryptedToken string    `db:"encrypted_token" json:"encrypted_token"`
	Scopes         []string  `db:"scopes" json:"scopes"`
	ConnectedAt    time.Time `db:"connected_at" json:"connected_at"`
	CreatedAt      time.Time `db:"created_at" json:"created_at"`
	UpdatedAt      time.Time `db:"updated_at" json:"updated_at"`
}
