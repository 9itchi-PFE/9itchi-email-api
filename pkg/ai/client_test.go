package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"9itchi-email-api/core"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fast(c *Client) *Client {
	c.Backoff = func(int) time.Duration { return 0 }
	c.Grace = 30 * time.Millisecond
	return c
}

const matchReply = `{"score":68,"level":"good","strengths":["a"],"gaps":[],"advice":"x"}`

func TestMatchTransientFailureIsTriedAgain(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(matchReply))
	}))
	defer srv.Close()
	res, err := fast(New(srv.URL, "key")).Match(context.Background(), core.MatchInput{JobTitle: "Stage"})
	require.NoError(t, err)
	assert.Equal(t, 68, res.Score)
	assert.EqualValues(t, 3, calls.Load())
}

func TestMatchGivesUpAfterMaxAttempts(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	_, err := fast(New(srv.URL, "key")).Match(context.Background(), core.MatchInput{JobTitle: "Stage"})
	assert.ErrorIs(t, err, core.ErrPeerUnavailable)
	assert.EqualValues(t, maxAttempts, calls.Load())
}

func TestMatchOtherFailuresAreNotTriedAgain(t *testing.T) {
	for name, status := range map[string]int{"internal": http.StatusInternalServerError, "unauthorized": http.StatusUnauthorized, "unprocessable": http.StatusUnprocessableEntity} {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(status)
		}))
		_, err := fast(New(srv.URL, "key")).Match(context.Background(), core.MatchInput{JobTitle: "Stage"})
		srv.Close()
		require.Error(t, err, name)
		assert.EqualValues(t, 1, calls.Load(), name)
	}
}

func TestMatchNoRetryWhenTheDeadlineIsNear(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), minRetryWindow/2)
	defer cancel()
	_, err := fast(New(srv.URL, "key")).Match(ctx, core.MatchInput{JobTitle: "Stage"})
	assert.ErrorIs(t, err, core.ErrPeerUnavailable)
	assert.EqualValues(t, 1, calls.Load())
}

func TestMatchNoRetryOutsideTheBudgetWithoutDeadline(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(150 * time.Millisecond)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := fast(New(srv.URL, "key"))
	c.Budget = 200 * time.Millisecond
	_, err := c.Match(context.Background(), core.MatchInput{JobTitle: "Stage"})
	assert.ErrorIs(t, err, core.ErrPeerUnavailable)
	assert.EqualValues(t, 1, calls.Load(), "the budget is spent: no retry that nginx would cut")
}

func TestMatchNoRetryAfterASlowFailedAttempt(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(100 * time.Millisecond)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	c := fast(New(srv.URL, "key"))
	c.SlowAfter = 50 * time.Millisecond
	_, err := c.Match(context.Background(), core.MatchInput{JobTitle: "Stage"})
	assert.ErrorIs(t, err, core.ErrPeerUnavailable)
	assert.EqualValues(t, 1, calls.Load())
}

func TestMatchInFlightSurvivesTheUserLeaving(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(50 * time.Millisecond)
		_, _ = w.Write([]byte(matchReply))
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(2*time.Millisecond, cancel)
	c := fast(New(srv.URL, "key"))
	c.Grace = 300 * time.Millisecond
	res, err := c.Match(ctx, core.MatchInput{JobTitle: "Stage"})
	require.NoError(t, err)
	assert.Equal(t, 68, res.Score)
}

func TestMatchCallStopsAfterTheGrace(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := fast(New(srv.URL, "key")).Match(ctx, core.MatchInput{JobTitle: "Stage"})
	assert.ErrorIs(t, err, core.ErrPeerUnavailable)
	assert.Less(t, time.Since(start), 2*time.Second)
}

func TestMatchKeywordsPassThrough(t *testing.T) {
	reply := `{"score":68,"level":"good","strengths":["a"],"gaps":[],"advice":"x","keywords":{"matched":["React"],"missing":["Docker","C++"]},"keyword_coverage":33}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ai/jobs/match" || r.Header.Get("x-api-key") != "key" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(reply))
	}))
	defer srv.Close()

	res, err := New(srv.URL, "key").Match(context.Background(), core.MatchInput{JobTitle: "Stage", Candidate: "React", Language: "fr"})
	require.NoError(t, err)
	assert.Equal(t, []string{"React"}, res.KeywordsMatched)
	assert.Equal(t, []string{"Docker", "C++"}, res.KeywordsMissing)
	assert.Equal(t, 33, res.KeywordCoverage)

	reply = `{"score":68,"level":"good","strengths":["a"],"gaps":[],"advice":"x","keyword_coverage":400}`
	res, err = New(srv.URL, "key").Match(context.Background(), core.MatchInput{JobTitle: "Stage", Candidate: "React"})
	require.NoError(t, err, "an older ai-api without keywords still works")
	assert.Empty(t, res.KeywordsMatched)
	assert.Zero(t, res.KeywordCoverage, "an out-of-range coverage is dropped")
}
func TestDraftSendsTheGoal(t *testing.T) {
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ai/emails/draft" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"subject":"Candidature","body":"Bonjour"}`))
	}))
	defer srv.Close()

	subject, body, err := New(srv.URL, "key").Draft(context.Background(), "token", core.DraftInput{JobTitle: "Stage", Goal: "Un appel"})
	require.NoError(t, err)
	assert.Equal(t, "Candidature", subject)
	assert.Equal(t, "Bonjour", body)
	assert.Equal(t, "Un appel", got["goal"])
}

func TestDraftSendsKeywordsOnlyWhenGiven(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = nil
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"subject":"Candidature","body":"Bonjour"}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "key")
	_, _, err := c.Draft(context.Background(), "token", core.DraftInput{JobTitle: "Stage", Keywords: []string{"C++", "paiement"}})
	require.NoError(t, err)
	assert.Equal(t, []any{"C++", "paiement"}, got["keywords"])

	_, _, err = c.Draft(context.Background(), "token", core.DraftInput{JobTitle: "Stage"})
	require.NoError(t, err)
	assert.NotContains(t, got, "keywords", "older ai-api builds never see the field")
}
