// Package ai is the HTTP client for 9itchi-ai-api. Base URL comes from env, never hard-coded.
package ai

import (
	"context"
	"errors"
	"net/http"
	"time"

	"9itchi-email-api/core"
	"9itchi-email-api/pkg/httpx"
)

const (
	// attemptTimeout bounds one call. ai-api walks its provider chain (up to 60 s each) before it answers: the old
	// 50 s client timeout cut calls that were still going, and ai-api logged them as "context canceled".
	attemptTimeout = 100 * time.Second
	// maxAttempts is how many times a transient failure (429, 502, 503, 504, connection error) is tried.
	maxAttempts = 3
	// minRetryWindow: a retry is not started when the caller's deadline leaves less than this after the pause.
	minRetryWindow = 10 * time.Second
	// budgetMargin is added to attemptTimeout for a call's total budget (105 s, behind nginx's 120 s).
	budgetMargin = 5 * time.Second
	// slowAttempt: a failed attempt that took longer is not tried again (a long provider walk ended in an error).
	slowAttempt = 20 * time.Second
	// inflightGrace is how long a call already sent may go on after its caller's context ends (the user left): its
	// answer is usually seconds away and the provider call is paid for.
	inflightGrace = 15 * time.Second
)

type Client struct {
	BaseURL string
	APIKey  string
	// HTTP has no timeout of its own: each attempt is bounded by attemptTimeout in call.
	HTTP *http.Client
	// Backoff is the pause before retry number attempt (default 2 s, 4 s); Grace how long a call already sent goes on
	// after its caller's context ends (default inflightGrace). Zero values are the defaults; tests set them.
	Backoff func(attempt int) time.Duration
	Grace   time.Duration
	// Budget (default 105 s) is the most a call with its retries may take; SlowAfter (default 20 s) the length of a
	// failed attempt after which it is not tried again.
	Budget    time.Duration
	SlowAfter time.Duration
}

func New(baseURL, apiKey string) *Client {
	return &Client{
		BaseURL: baseURL,
		APIKey:  apiKey,
		HTTP:    &http.Client{},
	}
}

func (c *Client) backoff(attempt int) time.Duration {
	if c.Backoff != nil {
		return c.Backoff(attempt)
	}
	return time.Duration(attempt) * 2 * time.Second
}

func (c *Client) grace() time.Duration {
	if c.Grace > 0 {
		return c.Grace
	}
	return inflightGrace
}

func (c *Client) slowAttempt() time.Duration {
	if c.SlowAfter > 0 {
		return c.SlowAfter
	}
	return slowAttempt
}

func (c *Client) budget() time.Duration {
	if c.Budget > 0 {
		return c.Budget
	}
	return attemptTimeout + budgetMargin
}

// call sends the request, trying a transient failure again with a growing pause, within the call's total budget (nginx
// cuts a request at 120 s: a retry that cannot finish before then only ends in a raw 504). A call that timed out, or
// whose failed attempt was already slow, is not tried again (ai-api is slow, not failed). Once sent, a call survives
// its caller's context for the grace period.
func (c *Client) call(ctx context.Context, r httpx.Request, out any) error {
	var err error
	start, budget := time.Now(), c.budget()
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if ctx.Err() != nil {
			return core.ErrPeerUnavailable
		}
		began := time.Now()
		var timedOut bool
		timedOut, err = c.once(ctx, r, out, min(attemptTimeout, budget-time.Since(start)))
		if err == nil || timedOut || ctx.Err() != nil || !transient(err) {
			return err
		}
		pause := c.backoff(attempt)
		if attempt == maxAttempts || time.Since(began) > c.slowAttempt() ||
			time.Since(start)+pause+minRetryWindow > budget || remaining(ctx) < pause+minRetryWindow {
			break
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(pause):
		}
	}
	return err
}

func (c *Client) once(ctx context.Context, r httpx.Request, out any, timeout time.Duration) (timedOut bool, err error) {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(c.grace(), cancel) })
	defer func() { stop(); cancel() }()
	err = httpx.Do(cctx, c.HTTP, r, out)
	return err != nil && cctx.Err() != nil, err
}

// transient: ai-api was busy or unreachable, so the same call may work a moment later.
func transient(err error) bool {
	var se *httpx.StatusError
	if errors.As(err, &se) {
		switch se.Status {
		case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
		return false
	}
	return errors.Is(err, core.ErrPeerUnavailable)
}

func remaining(ctx context.Context) time.Duration {
	if d, ok := ctx.Deadline(); ok {
		return time.Until(d)
	}
	return time.Hour
}

var _ core.Drafter = (*Client)(nil)

// Draft calls POST /ai/emails/draft on behalf of the user.
func (c *Client) Draft(ctx context.Context, bearer string, in core.DraftInput) (string, string, error) {
	var out struct {
		Subject string `json:"subject"`
		Body    string `json:"body"`
	}
	body := map[string]any{
		"job_title": in.JobTitle, "company": in.Company, "job_description": in.JobDescription,
		"candidate_summary": in.CandidateSummary, "language": in.Language, "tone": in.Tone, "goal": in.Goal,
	}
	if len(in.Keywords) > 0 {
		body["keywords"] = in.Keywords
	}
	if in.Kind != "" {
		body["kind"], body["previous_email"], body["days_since"] = in.Kind, in.Previous, in.DaysSince
	}
	err := c.call(ctx, httpx.Request{
		// The internal key is what ai-api checks now; the bearer is kept until every ai-api has the internal route.
		Method: http.MethodPost, URL: httpx.URL(c.BaseURL, "/ai/emails/draft"), Bearer: bearer, APIKey: c.APIKey,
		Body: body,
	}, &out)
	return out.Subject, out.Body, err
}

var _ core.Matcher = (*Client)(nil)

// Match calls POST /ai/jobs/match (internal). The CV text and the offer are never logged.
func (c *Client) Match(ctx context.Context, in core.MatchInput) (*core.MatchResult, error) {
	var out struct {
		Score     int      `json:"score"`
		Level     string   `json:"level"`
		Strengths []string `json:"strengths"`
		Gaps      []string `json:"gaps"`
		Advice    string   `json:"advice"`
		Keywords  struct {
			Matched []string `json:"matched"`
			Missing []string `json:"missing"`
		} `json:"keywords"`
		KeywordCoverage int `json:"keyword_coverage"`
	}
	skills := in.JobSkills
	if skills == nil {
		skills = []string{}
	}
	err := c.call(ctx, httpx.Request{
		Method: http.MethodPost, URL: httpx.URL(c.BaseURL, "/ai/jobs/match"), APIKey: c.APIKey,
		Body: map[string]any{
			"job":     map[string]any{"title": in.JobTitle, "description": in.JobDescription, "skills": skills},
			"company": in.Company, "candidate": in.Candidate, "language": in.Language,
		},
	}, &out)
	if err != nil {
		return nil, err
	}
	coverage := out.KeywordCoverage
	if coverage < 0 || coverage > 100 {
		coverage = 0
	}
	return &core.MatchResult{
		Score: out.Score, Level: out.Level, Strengths: out.Strengths, Gaps: out.Gaps, Advice: out.Advice,
		KeywordsMatched: out.Keywords.Matched, KeywordsMissing: out.Keywords.Missing, KeywordCoverage: coverage,
	}, nil
}
