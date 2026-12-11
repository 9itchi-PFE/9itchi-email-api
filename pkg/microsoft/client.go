// Package microsoft is the Outlook side of sending: OAuth2 against Microsoft Entra (work, school and personal
// accounts) and Microsoft Graph sendMail. It asks only Mail.Send and User.Read (plus openid, email, profile,
// offline_access): 9itchi never reads the mailbox.
package microsoft

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"9itchi-email-api/core"
	"9itchi-email-api/pkg/google"
)

// Scopes: send-only mail access, the profile (address of the account) and a refresh token.
var Scopes = []string{
	"openid", "email", "profile", "offline_access",
	"https://graph.microsoft.com/Mail.Send", "https://graph.microsoft.com/User.Read",
}

type Client struct {
	ClientID     string
	ClientSecret string
	RedirectURL  string
	AuthEndpoint string
	TokenURL     string
	MeURL        string
	SendURL      string
	HTTP         *http.Client
}

// New builds the client for a tenant ("common" when empty: any work, school or personal account).
func New(clientID, clientSecret, redirectURL, tenant string) *Client {
	if tenant == "" {
		tenant = "common"
	}
	base := "https://login.microsoftonline.com/" + url.PathEscape(tenant) + "/oauth2/v2.0"
	return &Client{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURL,
		AuthEndpoint: base + "/authorize",
		TokenURL:     base + "/token",
		MeURL:        "https://graph.microsoft.com/v1.0/me?$select=mail,userPrincipalName",
		SendURL:      "https://graph.microsoft.com/v1.0/me/sendMail",
		HTTP:         &http.Client{Timeout: 30 * time.Second},
	}
}

var _ core.Mailer = (*Client)(nil)

func (c *Client) Configured() bool { return c.ClientID != "" && c.ClientSecret != "" }

func (c *Client) AuthURL(state string) string {
	q := url.Values{}
	q.Set("client_id", c.ClientID)
	q.Set("redirect_uri", c.RedirectURL)
	q.Set("response_type", "code")
	q.Set("response_mode", "query")
	q.Set("scope", strings.Join(Scopes, " "))
	// select_account: a student with several Microsoft accounts picks the one to send from.
	q.Set("prompt", "select_account")
	q.Set("state", state)
	return c.AuthEndpoint + "?" + q.Encode()
}

type tokenReply struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

func (c *Client) token(ctx context.Context, form url.Values) (*core.GoogleToken, error) {
	form.Set("client_id", c.ClientID)
	form.Set("client_secret", c.ClientSecret)
	form.Set("scope", strings.Join(Scopes, " "))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, core.ErrPeerUnavailable
	}
	defer resp.Body.Close()
	// 400 invalid_grant: the code or refresh token is expired or revoked; 401: the app credentials were refused.
	if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil, core.ErrGmailAuth
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil, fmt.Errorf("%w: microsoft token status %d", core.ErrPeerUnavailable, resp.StatusCode)
	}
	var out tokenReply
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil || out.AccessToken == "" {
		return nil, fmt.Errorf("%w: unreadable microsoft token reply", core.ErrPeerUnavailable)
	}
	return &core.GoogleToken{
		AccessToken:  out.AccessToken,
		RefreshToken: out.RefreshToken,
		Expiry:       time.Now().Add(time.Duration(out.ExpiresIn) * time.Second),
	}, nil
}

func (c *Client) Exchange(ctx context.Context, code string) (*core.GoogleToken, error) {
	return c.token(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {c.RedirectURL}})
}

// Refresh returns a new access token. Microsoft usually sends a new refresh token too (rotation), which must be
// stored; when it does not, the old one is carried over.
func (c *Client) Refresh(ctx context.Context, refreshToken string) (*core.GoogleToken, error) {
	t, err := c.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}})
	if err != nil {
		return nil, err
	}
	if t.RefreshToken == "" {
		t.RefreshToken = refreshToken
	}
	return t, nil
}

// UserEmail is the address mail leaves from: Graph's mail, else the sign-in name (personal accounts often have
// no mail property, their sign-in name is the address).
func (c *Client) UserEmail(ctx context.Context, accessToken string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.MeURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", core.ErrPeerUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return "", fmt.Errorf("%w: microsoft graph me status %d", core.ErrPeerUnavailable, resp.StatusCode)
	}
	var out struct {
		Mail              string `json:"mail"`
		UserPrincipalName string `json:"userPrincipalName"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", err
	}
	address := strings.TrimSpace(out.Mail)
	if address == "" {
		address = strings.TrimSpace(out.UserPrincipalName)
	}
	if !strings.Contains(address, "@") {
		return "", fmt.Errorf("%w: microsoft account has no address", core.ErrPeerUnavailable)
	}
	return address, nil
}

// Revoke does nothing: Microsoft has no endpoint that revokes one app's token with these scopes. The token is
// deleted here; the student removes the app's access from their Microsoft account (My Apps, or account.live.com
// consent page) to cut it at Microsoft too.
func (c *Client) Revoke(context.Context, string) error { return nil }

// Send posts the MIME message (the same one Gmail gets) to Graph sendMail; Outlook keeps a copy in Sent Items.
func (c *Client) Send(ctx context.Context, accessToken string, msg core.MailMessage) error {
	raw, err := google.BuildMIME(msg)
	if err != nil {
		return err
	}
	body := base64.StdEncoding.EncodeToString(raw)
	if len(body) > core.MaxOutlookRequestBytes {
		return core.ErrMailTooLarge
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.SendURL, bytes.NewReader([]byte(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "text/plain")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return core.ErrPeerUnavailable
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return core.ErrGmailAuth
	case resp.StatusCode == http.StatusRequestEntityTooLarge:
		return core.ErrMailTooLarge
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return fmt.Errorf("%w: microsoft sendMail status %d", core.ErrPeerUnavailable, resp.StatusCode)
	}
	return nil
}
