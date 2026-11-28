package router

import (
	"context"
	"net/http"
	"sync"
	"time"

	"9itchi-email-api/core"
	"9itchi-email-api/utils"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const (
	// accessCacheTTL is how long a user's plan quotas are reused by RequireAccess.
	accessCacheTTL = 30 * time.Second
	// accessTimeout bounds the payments-api call made by RequireAccess.
	accessTimeout = 5 * time.Second

	errSectionNeedsPlan = "this section is part of the subscription"
)

// accessCache keeps each user's quotas for accessCacheTTL, so that every request of a page does not call
// payments-api.
type accessCache struct {
	source core.QuotaSource
	ttl    time.Duration
	now    func() time.Time

	mu      sync.Mutex
	entries map[string]accessEntry
}

type accessEntry struct {
	quotas  map[string]int
	expires time.Time
}

func newAccessCache(source core.QuotaSource) *accessCache {
	return &accessCache{source: source, ttl: accessCacheTTL, now: time.Now, entries: map[string]accessEntry{}}
}

func (a *accessCache) quotas(ctx context.Context, userID string) (map[string]int, error) {
	a.mu.Lock()
	e, ok := a.entries[userID]
	a.mu.Unlock()
	if ok && a.now().Before(e.expires) {
		return e.quotas, nil
	}
	q, err := a.source.Quotas(ctx, userID)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	for id, old := range a.entries { // drop expired entries so the map does not grow with every user
		if !a.now().Before(old.expires) {
			delete(a.entries, id)
		}
	}
	a.entries[userID] = accessEntry{quotas: q, expires: a.now().Add(a.ttl)}
	a.mu.Unlock()
	return q, nil
}

// RequireAccess lets the request through when ANY of the plan quota keys is open: a key set to 0 closes its
// section of the app (402), any other value or a missing key opens it. Admins always pass. payments-api down =
// nothing closed. Runs after AuthMiddleware (reads user_id and role).
func RequireAccess(source core.QuotaSource, keys ...string) gin.HandlerFunc {
	return requireAccess(newAccessCache(source), keys...)
}

func requireAccess(cache *accessCache, keys ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetString("role") == "admin" || cache == nil || cache.source == nil {
			c.Next()
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), accessTimeout)
		defer cancel()
		q, err := cache.quotas(ctx, c.GetString("user_id"))
		if err != nil {
			utils.Logger.Warn("quotas for the app sections, nothing closed", zap.Error(err))
			c.Next()
			return
		}
		if sectionOpen(q, keys) {
			c.Next()
			return
		}
		c.JSON(http.StatusPaymentRequired, gin.H{"error": errSectionNeedsPlan})
		c.Abort()
	}
}

// forActions runs guard on actions only: GET and HEAD (reads of the student's own data, stored AI results included)
// always pass, so that a closed section is still shown. A GET that starts something takes the guard itself.
func forActions(guard gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead {
			c.Next()
			return
		}
		guard(c)
	}
}

// sectionOpen says whether any key is open (not set to 0).
func sectionOpen(q map[string]int, keys []string) bool {
	for _, k := range keys {
		if limit, set := q[k]; !set || limit != 0 {
			return true
		}
	}
	return false
}
