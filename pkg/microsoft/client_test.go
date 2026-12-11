package microsoft

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"9itchi-email-api/core"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuthURL(t *testing.T) {
	c := New("id", "secret", "http://localhost:8085/outlook/callback", "")
	u, err := url.Parse(c.AuthURL("st"))
	require.NoError(t, err)
	assert.Equal(t, "/common/oauth2/v2.0/authorize", u.Path)
	q := u.Query()
	assert.Equal(t, "id", q.Get("client_id"))
	assert.Equal(t, "st", q.Get("state"))
	assert.Equal(t, "http://localhost:8085/outlook/callback", q.Get("redirect_uri"))
	assert.Contains(t, q.Get("scope"), "https://graph.microsoft.com/Mail.Send")
	assert.Contains(t, q.Get("scope"), "offline_access")
	assert.NotContains(t, q.Get("scope"), "Mail.Read")
	assert.False(t, New("", "secret", "r", "").Configured())
	assert.True(t, c.Configured())
}

func TestExchangeRefreshAndUserEmail(t *testing.T) {
	var grants []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			require.NoError(t, r.ParseForm())
			grants = append(grants, r.Form.Get("grant_type"))
			assert.Equal(t, "secret", r.Form.Get("client_secret"))
			assert.Contains(t, r.Form.Get("scope"), "Mail.Send")
			if r.Form.Get("refresh_token") == "dead" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if r.Form.Get("grant_type") == "refresh_token" {
				_, _ = io.WriteString(w, `{"access_token":"acc2","expires_in":3600}`)
				return
			}
			_, _ = io.WriteString(w, `{"access_token":"acc","refresh_token":"ref","expires_in":3600}`)
		case "/me":
			assert.Equal(t, "Bearer acc", r.Header.Get("Authorization"))
			// A personal account: no mail, the sign-in name is the address.
			_, _ = io.WriteString(w, `{"mail":null,"userPrincipalName":"me@outlook.com"}`)
		}
	}))
	defer srv.Close()
	c := New("id", "secret", "r", "common")
	c.TokenURL, c.MeURL = srv.URL+"/token", srv.URL+"/me"

	tok, err := c.Exchange(context.Background(), "code")
	require.NoError(t, err)
	assert.Equal(t, "ref", tok.RefreshToken)
	addr, err := c.UserEmail(context.Background(), tok.AccessToken)
	require.NoError(t, err)
	assert.Equal(t, "me@outlook.com", addr)

	// No new refresh token in the reply: the old one is kept.
	fresh, err := c.Refresh(context.Background(), "ref")
	require.NoError(t, err)
	assert.Equal(t, "acc2", fresh.AccessToken)
	assert.Equal(t, "ref", fresh.RefreshToken)

	_, err = c.Refresh(context.Background(), "dead")
	assert.ErrorIs(t, err, core.ErrGmailAuth)
	assert.Equal(t, []string{"authorization_code", "refresh_token", "refresh_token"}, grants)
}

func TestSend(t *testing.T) {
	status := http.StatusAccepted
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer acc", r.Header.Get("Authorization"))
		assert.Equal(t, "text/plain", r.Header.Get("Content-Type"))
		b, _ := io.ReadAll(r.Body)
		raw, err := base64.StdEncoding.DecodeString(string(b))
		require.NoError(t, err)
		got = string(raw)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	c := New("id", "secret", "r", "")
	c.SendURL = srv.URL
	msg := core.MailMessage{From: "me@outlook.com", To: "hr@acme.tn", Subject: "Candidature", HTML: "<p>hi</p>",
		Attachments: []core.Attachment{{Filename: "CV.pdf", Data: []byte("%PDF")}}}

	require.NoError(t, c.Send(context.Background(), "acc", msg))
	assert.Contains(t, got, "To: hr@acme.tn")
	assert.Contains(t, got, `filename="CV.pdf"`)

	status = http.StatusUnauthorized
	assert.ErrorIs(t, c.Send(context.Background(), "acc", msg), core.ErrGmailAuth)
	status = http.StatusServiceUnavailable
	assert.ErrorIs(t, c.Send(context.Background(), "acc", msg), core.ErrPeerUnavailable)

	// Over Graph's 4 MB request: refused before any call.
	got = ""
	msg.Attachments[0].Data = []byte(strings.Repeat("x", 3<<20+512<<10))
	assert.ErrorIs(t, c.Send(context.Background(), "acc", msg), core.ErrMailTooLarge)
	assert.Empty(t, got)
}
