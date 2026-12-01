package statistics

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFingerprintAndHint(t *testing.T) {
	// sha256("abc") = ba7816bf8f01cfea...
	assert.Equal(t, "ba7816bf8f01cfea", Fingerprint("abc"))
	assert.Equal(t, "••••", Hint("abc"))
	assert.Equal(t, "••••"+"wxyz", Hint("0123456789wxyz"))
	assert.Equal(t, "••••", Hint("01234567wxy"), "11 chars: nothing shown")
}

func TestSendPostsUsage(t *testing.T) {
	var path, apiKey string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, apiKey = r.URL.Path, r.Header.Get("x-api-key")
		body = nil
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	c := New(srv.URL, "secret")
	c.send("hunter", 2, "0123456789wxyz")
	assert.Equal(t, "/internal/integrations/hunter/usage", path)
	assert.Equal(t, "secret", apiKey)
	assert.Equal(t, map[string]any{"amount": float64(2), "key": Fingerprint("0123456789wxyz"), "hint": "••••wxyz"}, body)

	c.send("hunter", 1, "")
	assert.Equal(t, map[string]any{"amount": float64(1)}, body, "no key: only the provider total")
}

func TestTokenReadsAndCaches(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]string{"token": "k1,k2"})
	}))
	defer srv.Close()

	c := New(srv.URL, "secret")
	assert.Equal(t, "k1,k2", c.Token("hunter"))
	assert.Equal(t, "k1,k2", c.Token("hunter"))
	assert.Equal(t, 1, calls)
}

func TestDisabledClientIsNoOp(t *testing.T) {
	assert.False(t, New("", "k").Enabled())
	var nilClient *Client
	assert.False(t, nilClient.Enabled())
	nilClient.Report("hunter", 1, "k") // must not panic
	assert.Empty(t, nilClient.Token("hunter"))
}
