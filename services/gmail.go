package services

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"9itchi-email-api/core"
	"9itchi-email-api/models"
	"9itchi-email-api/models/api"
	"9itchi-email-api/models/db"
	"9itchi-email-api/pkg/google"
	"9itchi-email-api/pkg/microsoft"
	"9itchi-email-api/repositories"
	"9itchi-email-api/utils"
)

const (
	tokenGmailState   = "gmail_state"
	tokenOutlookState = "outlook_state"
	stateTTL          = 10 * time.Minute
	refreshMargin     = time.Minute
)

// MailAccount is the mailbox a student sends from: a valid access token, its address and its provider.
type MailAccount struct {
	AccessToken string
	Address     string
	Provider    string
}

// GmailService holds all business logic for the student's mailbox: Gmail or Outlook, one at a time (connecting
// one replaces the other). Handlers stay thin.
type GmailService interface {
	// GET /gmail/connect: start Gmail OAuth2 (send-only scope)
	ConnectGmail(ctx context.Context, userID string) (*api.GmailConnectResponse, *models.ApiError)
	// GET /gmail/connect?provider=google|microsoft: start the OAuth2 of that provider (send-only scopes)
	Connect(ctx context.Context, userID, provider string) (*api.GmailConnectResponse, *models.ApiError)
	// GET /gmail/callback: finish OAuth2, store AES-GCM encrypted token. Returns the client URL to redirect to.
	GmailCallback(ctx context.Context, code, state, oauthErr string) (string, *models.ApiError)
	// GET /gmail/callback, GET /outlook/callback: the same for the provider of the route.
	Callback(ctx context.Context, provider, code, state, oauthErr string) (string, *models.ApiError)
	// GET /gmail/status: connection state
	GmailStatus(ctx context.Context, userID string) (*api.GmailStatusResponse, *models.ApiError)
	// GET /admin/users/:id/gmail: whether a student connected Gmail, for the team (no address)
	UserGmailStatus(ctx context.Context, id string) (*api.GmailStatusResponse, *models.ApiError)
	// DELETE /gmail/connection: revoke access and delete token
	RevokeGmail(ctx context.Context, userID string) (*api.GmailStatusResponse, *models.ApiError)
	// Credentials returns a valid access token and the address of the connected account.
	Credentials(ctx context.Context, userID string) (accessToken, address string, apiErr *models.ApiError)
	// Account is Credentials with the provider, for the sender to pick its Mailer.
	Account(ctx context.Context, userID string) (*MailAccount, *models.ApiError)
}

type gmailService struct {
	repo    repositories.GmailRepository
	mailers map[string]core.Mailer
	cfg     utils.AppConfig
}

// NewGmailService is the mailbox service with Gmail only.
func NewGmailService(repo repositories.GmailRepository, mailer core.Mailer, cfg utils.AppConfig) GmailService {
	return NewMailboxService(repo, map[string]core.Mailer{core.ProviderGoogle: mailer}, cfg)
}

// NewMailboxService takes one Mailer per provider (core.ProviderGoogle, core.ProviderMicrosoft).
func NewMailboxService(repo repositories.GmailRepository, mailers map[string]core.Mailer, cfg utils.AppConfig) GmailService {
	return &gmailService{repo: repo, mailers: mailers, cfg: cfg}
}

// providerOf reads a stored or asked provider: empty is Gmail (rows from before Outlook).
func providerOf(p string) string {
	if p == "" {
		return core.ProviderGoogle
	}
	return p
}

// ProviderLabel is the provider as errors name it: gmail, outlook.
func ProviderLabel(provider string) string {
	if provider == core.ProviderMicrosoft {
		return "outlook"
	}
	return "gmail"
}

func stateType(provider string) string {
	if provider == core.ProviderMicrosoft {
		return tokenOutlookState
	}
	return tokenGmailState
}

// mailer is the provider's Mailer; nil when the provider is unknown or not wired.
func (s *gmailService) mailer(provider string) core.Mailer {
	return s.mailers[providerOf(provider)]
}

func apiError(code int, msg string) *models.ApiError {
	return &models.ApiError{Code: code, Error: errors.New(msg)}
}

func (s *gmailService) ConnectGmail(ctx context.Context, userID string) (*api.GmailConnectResponse, *models.ApiError) {
	return s.Connect(ctx, userID, core.ProviderGoogle)
}

func (s *gmailService) Connect(_ context.Context, userID, provider string) (*api.GmailConnectResponse, *models.ApiError) {
	provider = providerOf(provider)
	if provider != core.ProviderGoogle && provider != core.ProviderMicrosoft {
		return nil, apiError(http.StatusBadRequest, "provider must be google or microsoft")
	}
	label := ProviderLabel(provider)
	m := s.mailer(provider)
	if m == nil || !m.Configured() {
		return nil, apiError(http.StatusServiceUnavailable, label+" is not configured")
	}
	state, err := utils.IssueToken(s.cfg, utils.Claims{ID: userID, Type: stateType(provider)}, stateTTL)
	if err != nil {
		return nil, apiError(http.StatusInternalServerError, "could not start "+label+" connection")
	}
	return &api.GmailConnectResponse{URL: m.AuthURL(state)}, nil
}

// clientRedirect is the settings screen with the outcome in the query string.
func (s *gmailService) clientRedirect(result string) string {
	return s.cfg.ClientURL + "/settings/gmail?gmail=" + url.QueryEscape(result)
}

func (s *gmailService) GmailCallback(ctx context.Context, code, state, oauthErr string) (string, *models.ApiError) {
	return s.Callback(ctx, core.ProviderGoogle, code, state, oauthErr)
}

// Callback finishes the connection. A state issued for the other provider is refused. Connecting a mailbox
// replaces the one connected before; when that one was of the other provider its token is revoked (best effort).
func (s *gmailService) Callback(ctx context.Context, provider, code, state, oauthErr string) (string, *models.ApiError) {
	provider = providerOf(provider)
	label := ProviderLabel(provider)
	m := s.mailer(provider)
	claims, err := utils.ParseToken(s.cfg, state)
	if err != nil || claims.Type != stateType(provider) || claims.ID == "" || m == nil {
		return "", apiError(http.StatusBadRequest, "invalid state")
	}
	if oauthErr != "" || code == "" {
		return s.clientRedirect("denied"), nil
	}
	tok, err := m.Exchange(ctx, code)
	if err != nil {
		utils.Logger.Logger.Warnw(label+": code exchange failed", "error", err)
		return s.clientRedirect("error"), nil
	}
	prevConn, prevTok, prevErr := s.load(ctx, claims.ID)
	samePrev := prevErr == nil && providerOf(prevConn.Provider) == provider
	if tok.RefreshToken == "" && samePrev {
		tok.RefreshToken = prevTok.RefreshToken
	}
	if tok.RefreshToken == "" {
		return s.clientRedirect("error"), nil
	}
	address, err := m.UserEmail(ctx, tok.AccessToken)
	if err != nil {
		utils.Logger.Logger.Warnw(label+": userinfo failed", "error", err)
		return s.clientRedirect("error"), nil
	}
	if err := s.save(ctx, claims.ID, provider, address, tok); err != nil {
		utils.Logger.Logger.Warnw(label+": save failed", "error", err)
		return s.clientRedirect("error"), nil
	}
	if prevErr == nil && !samePrev {
		if old := s.mailer(prevConn.Provider); old != nil {
			if revErr := old.Revoke(ctx, prevTok.RefreshToken); revErr != nil {
				utils.Logger.Logger.Warnw("mailbox: revoke of the replaced provider failed", "error", revErr)
			}
		}
	}
	return s.clientRedirect("connected"), nil
}

func scopesOf(provider string) []string {
	if provider == core.ProviderMicrosoft {
		return microsoft.Scopes
	}
	return google.Scopes
}

func (s *gmailService) save(ctx context.Context, userID, provider, address string, tok *core.GoogleToken) error {
	raw, err := json.Marshal(tok)
	if err != nil {
		return err
	}
	enc, err := utils.EncryptSecret(s.cfg, raw)
	if err != nil {
		return err
	}
	provider = providerOf(provider)
	return s.repo.Upsert(ctx, &db.GmailConnection{
		UserID: userID, Provider: provider, Email: address, EncryptedToken: enc, Scopes: scopesOf(provider),
	})
}

// load reads the connection and its decrypted token.
func (s *gmailService) load(ctx context.Context, userID string) (*db.GmailConnection, *core.GoogleToken, error) {
	conn, err := s.repo.Get(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	raw, err := utils.DecryptSecret(s.cfg, conn.EncryptedToken)
	if err != nil {
		return conn, nil, err
	}
	var tok core.GoogleToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		return conn, nil, err
	}
	return conn, &tok, nil
}

func (s *gmailService) GmailStatus(ctx context.Context, userID string) (*api.GmailStatusResponse, *models.ApiError) {
	conn, err := s.repo.Get(ctx, userID)
	if errors.Is(err, repositories.ErrNotFound) {
		return &api.GmailStatusResponse{Connected: false}, nil
	}
	if err != nil {
		return nil, apiError(http.StatusInternalServerError, "could not read gmail connection")
	}
	since := conn.ConnectedAt.UTC().Format(time.RFC3339)
	return &api.GmailStatusResponse{Connected: true, Provider: providerOf(conn.Provider), Email: conn.Email, Since: &since}, nil
}

// UserGmailStatus says whether a student connected Gmail and since when. The Gmail address itself is left out.
func (s *gmailService) UserGmailStatus(ctx context.Context, id string) (*api.GmailStatusResponse, *models.ApiError) {
	if !uuidRe.MatchString(id) {
		return nil, apiError(http.StatusBadRequest, "invalid user id")
	}
	res, apiErr := s.GmailStatus(ctx, strings.ToLower(id))
	if apiErr != nil {
		return nil, apiErr
	}
	res.Email = ""
	return res, nil
}

func (s *gmailService) RevokeGmail(ctx context.Context, userID string) (*api.GmailStatusResponse, *models.ApiError) {
	if conn, tok, err := s.load(ctx, userID); err == nil {
		// Best effort: the local token is deleted even when the provider cannot be reached.
		if m := s.mailer(conn.Provider); m != nil {
			if revErr := m.Revoke(ctx, tok.RefreshToken); revErr != nil {
				utils.Logger.Logger.Warnw(ProviderLabel(conn.Provider)+": revoke failed", "error", revErr)
			}
		}
	}
	if err := s.repo.Delete(ctx, userID); err != nil {
		return nil, apiError(http.StatusInternalServerError, "could not delete gmail connection")
	}
	return &api.GmailStatusResponse{Connected: false}, nil
}

func (s *gmailService) Credentials(ctx context.Context, userID string) (string, string, *models.ApiError) {
	acct, apiErr := s.Account(ctx, userID)
	if apiErr != nil {
		return "", "", apiErr
	}
	return acct.AccessToken, acct.Address, nil
}

// Account returns a valid access token of the connected mailbox, refreshed when it expires within a minute. The
// errors name the provider ("reconnect gmail", "reconnect outlook").
func (s *gmailService) Account(ctx context.Context, userID string) (*MailAccount, *models.ApiError) {
	conn, tok, err := s.load(ctx, userID)
	if errors.Is(err, repositories.ErrNotFound) {
		return nil, apiError(http.StatusConflict, "gmail is not connected")
	}
	if err != nil && conn == nil {
		return nil, apiError(http.StatusInternalServerError, "could not read gmail connection")
	}
	provider := providerOf(conn.Provider)
	label := ProviderLabel(provider)
	if err != nil {
		return nil, apiError(http.StatusConflict, label+" connection is unreadable, reconnect "+label)
	}
	if time.Until(tok.Expiry) > refreshMargin {
		return &MailAccount{AccessToken: tok.AccessToken, Address: conn.Email, Provider: provider}, nil
	}
	m := s.mailer(provider)
	if m == nil {
		return nil, apiError(http.StatusServiceUnavailable, label+" is not configured")
	}
	fresh, err := m.Refresh(ctx, tok.RefreshToken)
	if errors.Is(err, core.ErrGmailAuth) {
		return nil, apiError(http.StatusConflict, label+" access was revoked, reconnect "+label)
	}
	if err != nil {
		return nil, apiError(http.StatusBadGateway, label+" is unavailable")
	}
	if err := s.save(ctx, userID, provider, conn.Email, fresh); err != nil {
		utils.Logger.Logger.Warnw(label+": could not store refreshed token", "error", err)
	}
	return &MailAccount{AccessToken: fresh.AccessToken, Address: conn.Email, Provider: provider}, nil
}
