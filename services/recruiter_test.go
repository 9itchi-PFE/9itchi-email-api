package services

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"9itchi-email-api/core"
	"9itchi-email-api/models/api"
	"9itchi-email-api/models/db"
	"9itchi-email-api/repositories"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// memRecruiters keeps searches and recruiters like the repository.
type memRecruiters struct {
	mu       sync.Mutex
	searches []db.RecruiterSearch
	people   []db.Recruiter
	at       func() time.Time
}

func (m *memRecruiters) CountSearchesSince(_ context.Context, userID string, since time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, s := range m.searches {
		if s.UserID == userID && !s.CreatedAt.Before(since) {
			n += max(s.Credits, 1)
		}
	}
	return n, nil
}

func (m *memRecruiters) LatestSearch(_ context.Context, userID, hash string, since time.Time) (*db.RecruiterSearch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.searches) - 1; i >= 0; i-- {
		s := m.searches[i]
		if s.UserID == userID && s.QueryHash == hash && !s.CreatedAt.Before(since) {
			return &s, nil
		}
	}
	return nil, repositories.ErrNotFound
}

func (m *memRecruiters) SaveSearch(_ context.Context, s *db.RecruiterSearch, found []db.Recruiter) (*db.RecruiterSearch, []db.Recruiter, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := *s
	c.ID = "search-" + string(rune('a'+len(m.searches)))
	c.CreatedAt = m.at()
	c.ResultCount = len(found)
	m.searches = append(m.searches, c)
	out := make([]db.Recruiter, 0, len(found))
	for _, f := range found {
		f.ID = "rec-" + string(rune('a'+len(m.people)))
		f.UserID, f.SearchID, f.Provider, f.CreatedAt = c.UserID, c.ID, c.Provider, c.CreatedAt
		m.people = append(m.people, f)
		out = append(out, f)
	}
	return &c, out, nil
}

func (m *memRecruiters) ListBySearch(_ context.Context, userID, searchID string) ([]db.Recruiter, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []db.Recruiter{}
	for _, p := range m.people {
		if p.UserID == userID && p.SearchID == searchID {
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Confidence > out[j].Confidence })
	return out, nil
}

func (m *memRecruiters) Get(_ context.Context, userID, id string) (*db.Recruiter, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.people {
		if p.UserID == userID && p.ID == id {
			return &p, nil
		}
	}
	return nil, repositories.ErrNotFound
}

func (m *memRecruiters) List(_ context.Context, userID string, _ int) ([]db.Recruiter, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]bool{}
	out := []db.Recruiter{}
	for i := len(m.people) - 1; i >= 0; i-- {
		p := m.people[i]
		if p.UserID == userID && !seen[p.DedupeKey] {
			seen[p.DedupeKey] = true
			out = append(out, p)
		}
	}
	return out, nil
}

func (m *memRecruiters) GetSearch(_ context.Context, userID, id string) (*db.RecruiterSearch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.searches {
		if s.UserID == userID && s.ID == id {
			return &s, nil
		}
	}
	return nil, repositories.ErrNotFound
}

func (m *memRecruiters) RecentDomains(_ context.Context, userID string, since time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []string{}
	for _, p := range m.people {
		if p.UserID == userID && !p.CreatedAt.Before(since) && p.Domain != "" {
			out = append(out, p.Domain)
		}
	}
	return out, nil
}

// memPool keeps the prospect pool like the repository (the full-text match is a whole-word match on search_text).
type memPool struct {
	mu        sync.Mutex
	companies []db.Company
	contacts  []db.Contact
	lookups   map[string]memLookup
	// spent is the provider_credits log summed per provider.
	spent map[string]int
	at    func() time.Time
}

type memLookup struct {
	count, credits int
	at             time.Time
}

func (m *memPool) SearchCompanies(_ context.Context, ts, country string, limit int) ([]db.Company, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []db.Company{}
	for _, c := range m.companies {
		if country != "" && c.Country != country {
			continue
		}
		for _, term := range strings.Split(ts, " | ") {
			if strings.Contains(" "+c.SearchText+" ", " "+strings.ReplaceAll(term, " <-> ", " ")+" ") {
				out = append(out, c)
				break
			}
		}
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

func (m *memPool) CompanyByDomain(_ context.Context, domain string) (*db.Company, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.companies {
		if c.Domain == domain {
			return &c, nil
		}
	}
	return nil, repositories.ErrNotFound
}

func (m *memPool) CompaniesNamed(_ context.Context, prefix string, limit int) ([]db.Company, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []db.Company{}
	for i := len(m.companies) - 1; i >= 0 && len(out) < limit; i-- {
		if strings.HasPrefix(strings.ToLower(m.companies[i].Name), strings.ToLower(prefix)) {
			out = append(out, m.companies[i])
		}
	}
	return out, nil
}

func (m *memPool) SaveCompany(_ context.Context, c *db.Company) (*db.Company, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	x := *c
	x.UpdatedAt = m.at()
	for i, p := range m.companies {
		if p.Domain == x.Domain {
			x.ID, x.Source, x.CreatedAt = p.ID, p.Source, p.CreatedAt
			m.companies[i] = x
			return &x, nil
		}
	}
	x.ID, x.CreatedAt = fmt.Sprintf("co-%d", len(m.companies)+1), m.at()
	m.companies = append(m.companies, x)
	return &x, nil
}

func (m *memPool) CompanyContacts(_ context.Context, companyID string, since time.Time, limit int) ([]db.Contact, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []db.Contact{}
	for _, c := range m.contacts {
		if c.CompanyID == companyID && !c.OptedOut && !c.UpdatedAt.Before(since) && len(out) < limit {
			out = append(out, c)
		}
	}
	return out, nil
}

func (m *memPool) SaveContact(_ context.Context, c *db.Contact) (*db.Contact, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	x := *c
	x.UpdatedAt = m.at()
	for i, p := range m.contacts {
		if strings.EqualFold(p.Email, x.Email) {
			x.ID, x.OptedOut, x.CreatedAt = p.ID, p.OptedOut, p.CreatedAt
			m.contacts[i] = x
			return &x, nil
		}
	}
	x.ID, x.CreatedAt = fmt.Sprintf("ct-%d", len(m.contacts)+1), m.at()
	m.contacts = append(m.contacts, x)
	return &x, nil
}

func (m *memPool) LookupSince(_ context.Context, domain, provider string, since time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.lookups[domain+"|"+provider]
	return ok && !l.at.Before(since), nil
}

func (m *memPool) SaveLookup(_ context.Context, domain, provider string, count, credits int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lookups[domain+"|"+provider] = memLookup{count: count, credits: credits, at: m.at()}
	return nil
}

func (m *memPool) CreditsSince(_ context.Context, provider string, since time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for k, l := range m.lookups {
		if strings.HasSuffix(k, "|"+provider) && !l.at.Before(since) {
			n += l.credits
		}
	}
	return n, nil
}

func (m *memPool) SaveCredits(_ context.Context, provider string, credits int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.spent == nil {
		m.spent = map[string]int{}
	}
	m.spent[provider] += credits
	return nil
}

// testFinder answers two people at the domain asked for (a CTO and a recruiter with a verified address).
type testFinder struct {
	name       string
	ready      bool
	credits    int
	keyCredits map[string]int
	err        error
	calls      int
	got        []core.ContactQuery
}

func (f *testFinder) Name() string { return f.name }

func (f *testFinder) Ready() bool { return f.ready }

func (f *testFinder) Find(_ context.Context, q core.ContactQuery) (*core.ContactLookup, error) {
	f.calls++
	f.got = append(f.got, q)
	if f.err != nil {
		return nil, f.err
	}
	return &core.ContactLookup{Credits: f.credits, KeyCredits: f.keyCredits, Contacts: []core.Contact{
		{Email: "CTO@" + q.Domain, FirstName: "Karim", LastName: "Sassi", Title: "CTO", Department: "executive", Confidence: 95},
		{Email: "sarra@" + q.Domain, FirstName: "Sarra", LastName: "Gharbi", Title: "Responsable RH", Department: "hr",
			Confidence: 80, Verification: "valid"},
	}}, nil
}

type testDiscoverer struct {
	calls int
	got   core.CompanyQuery
	out   []core.Company
}

func (d *testDiscoverer) Name() string { return "hunter" }

func (d *testDiscoverer) Ready() bool { return true }

func (d *testDiscoverer) Discover(_ context.Context, q core.CompanyQuery) ([]core.Company, error) {
	d.calls++
	d.got = q
	return d.out, nil
}

type testOffers struct {
	calls int
	got   []string
	out   []core.OfferCompany
	err   error
}

func (o *testOffers) OfferCompanies(_ context.Context, terms []string, _ string, _ int) ([]core.OfferCompany, error) {
	o.calls++
	o.got = terms
	return o.out, o.err
}

type fakeSkills struct {
	skills []string
	err    error
}

func (f fakeSkills) Skills(_ context.Context, bearer, _ string) ([]string, error) {
	if bearer == "" {
		return nil, errors.New("no bearer")
	}
	return f.skills, f.err
}

type recruiterHarness struct {
	svc      *recruiterService
	repo     *memRecruiters
	pool     *memPool
	finder   *testFinder
	disc     *testDiscoverer
	offers   *testOffers
	credited map[string]int64
	now      time.Time
}

func newRecruiterHarness(quotas map[string]int) *recruiterHarness {
	h := &recruiterHarness{
		finder: &testFinder{name: "hunter", ready: true, credits: 1}, disc: &testDiscoverer{}, credited: map[string]int64{},
		offers: &testOffers{out: []core.OfferCompany{{Company: "Acme", Domain: "https://www.Acme.tn/jobs",
			Description: "Acme fait de la data et du Python à Tunis.", Country: "TN", MatchedTerms: []string{"Python"}}}},
		now: time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC),
	}
	at := func() time.Time { return h.now }
	h.repo = &memRecruiters{at: at}
	h.pool = &memPool{lookups: map[string]memLookup{}, at: at}
	h.svc = NewRecruiterService(RecruiterDeps{
		Repo: h.repo, Pool: h.pool, Offers: h.offers, Finders: []core.ContactFinder{h.finder},
		Discoverers: []core.CompanyDiscoverer{h.disc}, Caps: map[string]int{"hunter": 50},
		Credits: func(p string, n int64, _ string) { h.credited[p] += n },
		Skills:  fakeSkills{skills: []string{"Go", "react", "GO", " SQL "}}, Quotas: mapQuota(quotas),
		Config: testCfg, Now: at,
	}).(*recruiterService)
	return h
}

func searchReq(contacts int, keywords ...string) api.RecruiterSearchRequest {
	return api.RecruiterSearchRequest{ResumeID: resumID, Goal: "PFE de 6 mois en data à Tunis", Contract: "pfe",
		Keywords: keywords, Contacts: contacts}
}

func TestRecruiterSearchValidation(t *testing.T) {
	h := newRecruiterHarness(nil)
	for name, req := range map[string]api.RecruiterSearchRequest{
		"no CV":            {Goal: "data"},
		"too many people":  {ResumeID: resumID, Contacts: 11},
		"negative people":  {ResumeID: resumID, Contacts: -1},
		"bad country":      {ResumeID: resumID, Country: "T1"},
		"one-letter place": {ResumeID: resumID, Country: "T"},
	} {
		_, apiErr := h.svc.Search(context.Background(), uid, req)
		require.NotNil(t, apiErr, name)
		assert.Equal(t, http.StatusBadRequest, apiErr.Code, name)
	}
	assert.Zero(t, h.finder.calls)
	assert.Zero(t, h.offers.calls)

	h.svc.Skills = fakeSkills{err: core.ErrPeerNotFound}
	_, apiErr := h.svc.Search(context.Background(), uid, searchReq(0))
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusNotFound, apiErr.Code)
}

func TestRecruiterSearchPipeline(t *testing.T) {
	h := newRecruiterHarness(nil)
	h.disc.out = []core.Company{{Domain: "beta.tn", Name: "Beta", Description: "Beta builds React apps.", Country: "TN"}}
	out, apiErr := h.svc.Search(context.Background(), uid, searchReq(2, "Python"))
	require.Nil(t, apiErr)

	assert.Equal(t, []string{"python", "go", "react", "sql", "data"}, h.offers.got, "keywords, CV skills, then the goal's words")
	assert.Equal(t, 1, h.disc.calls, "one offer company for two people: discovery runs")
	assert.Equal(t, "TN", h.disc.got.Country, "Tunisia by default")
	require.Len(t, out.Items, 2)
	first := out.Items[0]
	assert.Equal(t, "Sarra Gharbi", first.Name, "the recruiter before the CTO")
	assert.Equal(t, "Acme", first.Company)
	assert.Equal(t, "acme.tn", first.Domain)
	assert.True(t, first.Verified)
	assert.Equal(t, "Acme fait de la data et du Python à Tunis.", first.CompanySummary)
	assert.Equal(t, []string{"python", "data"}, first.MatchedKeywords)
	assert.Equal(t, "beta.tn", out.Items[1].Domain, "one person per company first")
	assert.Equal(t, api.ProspectStats{CompaniesDiscovered: 2, ContactsFound: 2}, out.Stats)
	assert.False(t, out.Cached)

	require.Len(t, h.pool.companies, 2, "every company found is in the pool")
	assert.Equal(t, "offer", h.pool.companies[0].Source)
	assert.Equal(t, "acme acme fait de la data et du python a tunis", h.pool.companies[0].SearchText)
	assert.Len(t, h.pool.contacts, 4, "every person found is in the pool")
	assert.Equal(t, "cto@acme.tn", h.pool.contacts[0].Email, "addresses lower case")
	assert.Equal(t, memLookup{count: 2, credits: 1, at: h.now}, h.pool.lookups["acme.tn|hunter"])
	assert.Equal(t, int64(2), h.credited["hunter"], "credits reported to statistics")
	assert.Equal(t, map[string]int{"hunter": 2}, h.pool.spent, "credits logged in provider_credits")
	assert.Equal(t, 50, h.finder.got[0].MaxCredits)

	require.Len(t, h.repo.searches, 1)
	assert.Equal(t, "chain", h.repo.searches[0].Provider)
	assert.Equal(t, &db.SearchStats{CompaniesDiscovered: 2, ContactsFound: 2}, h.repo.searches[0].Stats, "stats stored on the search")
	assert.Contains(t, string(h.repo.searches[0].Query), `"contract":"pfe"`)
	assert.Equal(t, "ct-2", h.repo.people[0].ContactID)

	// The next day another search does not propose the companies the student got people of.
	h.now = h.now.Add(24 * time.Hour)
	h.disc.out = nil
	again, apiErr := h.svc.Search(context.Background(), uid, searchReq(2, "Java"))
	require.Nil(t, apiErr)
	assert.Empty(t, again.Items)
}

func TestRecruiterSearchPoolHitAsksNoProvider(t *testing.T) {
	h := newRecruiterHarness(nil)
	h.offers.err = core.ErrPeerUnavailable
	h.offers.out = nil
	co, _ := h.pool.SaveCompany(context.Background(), &db.Company{Domain: "gamma.tn", Name: "Gamma", Country: "TN",
		Description: "Data et Python.", SearchText: "gamma data et python", Source: "hunter"})
	_, _ = h.pool.SaveContact(context.Background(), &db.Contact{CompanyID: co.ID, Email: "rh@gamma.tn", FirstName: "Service RH",
		Title: "Ressources humaines", Department: "hr", Confidence: 50, Source: "website"})

	out, apiErr := h.svc.Search(context.Background(), uid, searchReq(1, "python"))
	require.Nil(t, apiErr, "job-api down is no offer company, never a failure")
	require.Len(t, out.Items, 1)
	assert.Equal(t, "rh@gamma.tn", out.Items[0].Email)
	assert.Equal(t, []string{"python", "data"}, out.Items[0].MatchedKeywords)
	assert.Zero(t, h.finder.calls, "the pool had someone")
	assert.Equal(t, "tunis", h.disc.got.City, "the goal names Tunis and no pool company is there: discovery looks in Tunis")
	assert.Equal(t, api.ProspectStats{CompaniesFromPool: 1, ContactsFromPool: 1}, out.Stats)
}

func TestRecruiterSearchSkipsAskedFindersAndFindersWithoutKey(t *testing.T) {
	h := newRecruiterHarness(nil)
	website := &testFinder{name: "website", ready: true}
	noKey := &testFinder{name: "apollo", ready: false}
	h.svc.Finders = []core.ContactFinder{website, noKey, h.finder}

	h.pool.lookups["acme.tn|website"] = memLookup{at: h.now.Add(-30 * 24 * time.Hour)} // asked, nobody found: negative cache
	out, apiErr := h.svc.Search(context.Background(), uid, searchReq(1, "python"))
	require.Nil(t, apiErr)
	require.Len(t, out.Items, 1)
	assert.Zero(t, website.calls, "asked for this domain within 90 days")
	assert.Zero(t, noKey.calls, "a finder without its key is skipped")
	assert.Equal(t, 1, h.finder.calls)

	// A lookup older than 90 days is asked again.
	h2 := newRecruiterHarness(nil)
	website2 := &testFinder{name: "website", ready: true}
	h2.svc.Finders = []core.ContactFinder{website2, h2.finder}
	h2.pool.lookups["acme.tn|website"] = memLookup{at: h2.now.Add(-91 * 24 * time.Hour)}
	_, apiErr = h2.svc.Search(context.Background(), uid, searchReq(1, "python"))
	require.Nil(t, apiErr)
	assert.Equal(t, 1, website2.calls)
	assert.Zero(t, h2.finder.calls, "the chain stops once the company has someone")
}

func TestRecruiterSearchMonthlyCap(t *testing.T) {
	h := newRecruiterHarness(nil)
	h.pool.lookups["other.tn|hunter"] = memLookup{credits: 50, at: h.now.Add(-time.Hour)}
	h.pool.lookups["old.tn|hunter"] = memLookup{credits: 50, at: h.now.AddDate(0, -1, 0)}
	out, apiErr := h.svc.Search(context.Background(), uid, searchReq(1, "python"))
	require.Nil(t, apiErr)
	assert.Zero(t, h.finder.calls, "50 credits used this month: the cap is reached")
	assert.Empty(t, out.Items)
	assert.Zero(t, h.credited["hunter"])

	h.pool.lookups["other.tn|hunter"] = memLookup{credits: 48, at: h.now.Add(-time.Hour)}
	_, apiErr = h.svc.Search(context.Background(), uid, searchReq(1, "go"))
	require.Nil(t, apiErr)
	require.Equal(t, 1, h.finder.calls)
	assert.Equal(t, 2, h.finder.got[0].MaxCredits, "the finder may spend what is left")
}

func TestRecruiterSearchCapPerKey(t *testing.T) {
	h := newRecruiterHarness(nil)
	h.svc.KeyCount = func(p string) int {
		assert.Equal(t, "hunter", p)
		return 2
	}
	h.pool.lookups["other.tn|hunter"] = memLookup{credits: 50, at: h.now.Add(-time.Hour)}
	_, apiErr := h.svc.Search(context.Background(), uid, searchReq(1, "python"))
	require.Nil(t, apiErr)
	require.Equal(t, 1, h.finder.calls, "two keys: twice the cap")
	assert.Equal(t, 50, h.finder.got[0].MaxCredits)
}

func TestRecruiterSearchReportsCreditsPerKey(t *testing.T) {
	h := newRecruiterHarness(nil)
	h.finder.keyCredits = map[string]int{"key-a": 1}
	got := map[string]int64{}
	h.svc.Credits = func(p string, n int64, key string) { got[p+"|"+key] += n }
	_, apiErr := h.svc.Search(context.Background(), uid, searchReq(1, "python"))
	require.Nil(t, apiErr)
	assert.Equal(t, map[string]int64{"hunter|key-a": 1}, got, "reported with the key charged")

	h = newRecruiterHarness(nil)
	got = map[string]int64{}
	h.svc.Credits = func(p string, n int64, key string) { got[p+"|"+key] += n }
	_, apiErr = h.svc.Search(context.Background(), uid, searchReq(1, "python"))
	require.Nil(t, apiErr)
	assert.Equal(t, map[string]int64{"hunter|": 1}, got, "no key told: the provider total only")
}

func TestRecruiterSearchFinderErrorIsSkipped(t *testing.T) {
	h := newRecruiterHarness(nil)
	h.finder.err = core.ErrPeerUnavailable
	out, apiErr := h.svc.Search(context.Background(), uid, searchReq(1, "python"))
	require.Nil(t, apiErr)
	assert.Empty(t, out.Items)
	_, cached := h.pool.lookups["acme.tn|hunter"]
	assert.False(t, cached, "a failure is not a negative answer")
}

func TestRecruiterSearchAgainTodayIsNotCounted(t *testing.T) {
	h := newRecruiterHarness(map[string]int{core.QuotaRecruiterSearches: 2})
	first, apiErr := h.svc.Search(context.Background(), uid, searchReq(1, "React"))
	require.Nil(t, apiErr)
	require.NotNil(t, first.Allowance.Remaining)
	assert.Equal(t, 1, *first.Allowance.Remaining)

	again, apiErr := h.svc.Search(context.Background(), uid, api.RecruiterSearchRequest{ResumeID: resumID,
		Goal: "PFE  de 6 mois en DATA à Tunis", Contract: "pfe", Keywords: []string{" react"}, Country: "tn", Contacts: 1})
	require.Nil(t, apiErr)
	assert.True(t, again.Cached)
	assert.Equal(t, first.SearchID, again.SearchID)
	assert.Equal(t, first.Items, again.Items)
	assert.Equal(t, 1, h.offers.calls, "nothing is searched again")
	assert.Equal(t, 1, again.Allowance.Used, "nor is it counted")

	_, apiErr = h.svc.Search(context.Background(), uid, searchReq(0, "Java"))
	require.Nil(t, apiErr)
	_, apiErr = h.svc.Search(context.Background(), uid, searchReq(0, "Python"))
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusPaymentRequired, apiErr.Code)
	assert.Contains(t, apiErr.Error.Error(), "daily limit")
	again, apiErr = h.svc.Search(context.Background(), uid, searchReq(1, "React"))
	require.Nil(t, apiErr, "a search already made today still comes back at the limit")
	assert.True(t, again.Cached)
}

func TestRecruiterSearchTunisDay(t *testing.T) {
	h := newRecruiterHarness(map[string]int{core.QuotaRecruiterSearches: 1})
	// 22:30 UTC on May 10 is 23:30 in Tunis: still May 10 there.
	h.now = time.Date(2026, 5, 10, 22, 30, 0, 0, time.UTC)
	out, apiErr := h.svc.Search(context.Background(), uid, searchReq(0, "Go"))
	require.Nil(t, apiErr)
	assert.Equal(t, time.Date(2026, 5, 10, 23, 0, 0, 0, time.UTC), out.Allowance.ResetsAt, "midnight in Tunis")

	h.now = time.Date(2026, 5, 10, 22, 59, 0, 0, time.UTC)
	_, apiErr = h.svc.Search(context.Background(), uid, searchReq(0, "Java"))
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusPaymentRequired, apiErr.Code)

	// 23:00 UTC is midnight in Tunis: a new day.
	h.now = time.Date(2026, 5, 10, 23, 0, 0, 0, time.UTC)
	out, apiErr = h.svc.Search(context.Background(), uid, searchReq(0, "Go"))
	require.Nil(t, apiErr)
	assert.False(t, out.Cached, "yesterday's search is not given back")
	assert.Equal(t, 2, h.offers.calls)
}

func TestRecruiterSearchNotInThePlan(t *testing.T) {
	h := newRecruiterHarness(map[string]int{core.QuotaRecruiterSearches: 0})
	_, apiErr := h.svc.Search(context.Background(), uid, searchReq(0, "Go"))
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusPaymentRequired, apiErr.Code)
	assert.Contains(t, apiErr.Error.Error(), "part of the subscription")
	assert.Zero(t, h.finder.calls)
	assert.Zero(t, h.offers.calls)

	a, apiErr := h.svc.Allowance(context.Background(), uid)
	require.Nil(t, apiErr)
	require.NotNil(t, a.Limit)
	assert.Zero(t, *a.Limit)
	assert.Zero(t, *a.Remaining)

	h = newRecruiterHarness(map[string]int{core.QuotaRecruiterSearches: -1})
	a, apiErr = h.svc.Allowance(context.Background(), uid)
	require.Nil(t, apiErr)
	assert.Nil(t, a.Limit, "negative: no limit")
}

func TestRecruiterListKeepsEachPersonOnce(t *testing.T) {
	h := newRecruiterHarness(nil)
	_, _ = h.svc.Search(context.Background(), uid, searchReq(1, "Go"))
	h.repo.people = append(h.repo.people, h.repo.people[0]) // the same person found again
	out, apiErr := h.svc.List(context.Background(), uid)
	require.Nil(t, apiErr)
	assert.Len(t, out.Items, 1)
	assert.NotNil(t, out.Items[0].MatchedKeywords)
	other, _ := h.svc.List(context.Background(), "someone-else")
	assert.Empty(t, other.Items)
}

func TestRecruiterItemLogoIsHTTPOnly(t *testing.T) {
	for raw, want := range map[string]string{
		"https://acme.tn/logo.png":      "https://acme.tn/logo.png",
		"http://logo.example/a.svg":     "http://logo.example/a.svg",
		"":                              "",
		"javascript:alert(1)":           "",
		"data:image/png;base64,AAAA":    "",
		"//acme.tn/logo.png":            "",
		"https://user:pw@acme.tn/l.png": "",
		"https:///logo.png":             "",
	} {
		items := toRecruiterItems([]db.Recruiter{{ID: "r1", LogoURL: raw}})
		assert.Equal(t, want, items[0].LogoURL, raw)
	}
}

func TestSearchTerms(t *testing.T) {
	q := prospectQuery{Keywords: []string{"Machine Learning", "Développement"}, Skills: []string{"python", "développement"},
		Goal: "Je cherche un stage PFE de 6 mois en intelligence artificielle à partir de février"}
	terms := searchTerms(q)
	assert.Equal(t, []string{"machine learning", "developpement", "python", "intelligence", "artificielle"}, terms)
	assert.Equal(t, "machine <-> learning | developpement | python | intelligence | artificielle", tsQuery(terms))
	assert.Equal(t, []string{"python"}, matchedTerms(terms, wordText("Python, Pythonistas")))
	assert.Equal(t, 4, titleBucket("Chargée de recrutement", "201-500"))
	assert.Equal(t, 3, titleBucket("CTO", ""))
	assert.Equal(t, 1, titleBucket("CTO", "1001-5000"))
	assert.Equal(t, 2, titleBucket("Head of Data", "201-500"))
	assert.Equal(t, 1, titleBucket("Comptable", ""))
}

func TestRecruiterSearchAsksOnlyWhatIsLeft(t *testing.T) {
	h := newRecruiterHarness(map[string]int{core.QuotaRecruiterSearches: 3})
	h.disc.out = []core.Company{
		{Domain: "beta.tn", Name: "Beta", Description: "Python.", Country: "TN"},
		{Domain: "gamma.tn", Name: "Gamma", Description: "Python.", Country: "TN"},
		{Domain: "delta.tn", Name: "Delta", Description: "Python.", Country: "TN"},
	}
	first, apiErr := h.svc.Search(context.Background(), uid, searchReq(2, "Python"))
	require.Nil(t, apiErr)
	require.Len(t, first.Items, 2)
	assert.Equal(t, 2, first.Allowance.Used, "one credit per person found")
	assert.Equal(t, 1, *first.Allowance.Remaining)

	// Five asked with one credit left: only one person comes back, and only one credit is taken.
	out, apiErr := h.svc.Search(context.Background(), uid, searchReq(5, "Data"))
	require.Nil(t, apiErr)
	assert.Len(t, out.Items, 1)
	assert.Equal(t, 3, out.Allowance.Used)
	assert.Zero(t, *out.Allowance.Remaining)
	assert.Contains(t, string(h.repo.searches[1].Query), `"contacts":1`, "stored as the search made")

	_, apiErr = h.svc.Search(context.Background(), uid, searchReq(5, "Go"))
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusPaymentRequired, apiErr.Code)
}

func TestRecruiterSearchPrefersTheCity(t *testing.T) {
	h := newRecruiterHarness(nil)
	h.offers.out = []core.OfferCompany{
		{Company: "Acme", Domain: "acme.tn", Description: "Python.", City: "Tunis", Country: "TN", MatchedTerms: []string{"Python"}},
		{Company: "Sfaxtech", Domain: "sfaxtech.tn", Description: "Python.", City: "Sfax", Country: "TN", MatchedTerms: []string{"Python"}},
	}
	req := searchReq(1, "Python")
	req.Goal = "PFE en data à Sfax"
	out, apiErr := h.svc.Search(context.Background(), uid, req)
	require.Nil(t, apiErr)
	require.Len(t, out.Items, 1)
	assert.Equal(t, "sfaxtech.tn", out.Items[0].Domain, "the company in the city of the goal first")
	assert.NotContains(t, h.offers.got, "sfax", "a city is a place, not a keyword")
	assert.Zero(t, h.disc.calls, "one company in Sfax for one person: no discovery")

	h = newRecruiterHarness(nil)
	h.offers.out = []core.OfferCompany{{Company: "Acme", Domain: "acme.tn", Description: "Python.", City: "Tunis", Country: "TN"}}
	req = searchReq(1, "Python")
	req.City = "Sousse"
	_, apiErr = h.svc.Search(context.Background(), uid, req)
	require.Nil(t, apiErr)
	assert.Equal(t, 1, h.disc.calls, "no company in Sousse yet: discovery looks there")
	assert.Equal(t, "Sousse", h.disc.got.City)
}

func TestCityOfGoal(t *testing.T) {
	assert.Equal(t, "sfax", cityOfGoal("Stage PFE à SFAX puis Tunis"))
	assert.Equal(t, "ben arous", cityOfGoal("PFE data, Ben Arous"))
	assert.Equal(t, "", cityOfGoal("PFE en data"))
	assert.True(t, sameCity("Sidi Bouzid", "sidi bouzid"))
	assert.False(t, sameCity("", "tunis"))
}

// ctxPool fails its calls once their context is done, like Postgres does.
type ctxPool struct{ *memPool }

func (p ctxPool) LookupSince(ctx context.Context, domain, provider string, since time.Time) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return p.memPool.LookupSince(ctx, domain, provider, since)
}

func (p ctxPool) SaveLookup(ctx context.Context, domain, provider string, count, credits int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return p.memPool.SaveLookup(ctx, domain, provider, count, credits)
}

func (p ctxPool) SaveContact(ctx context.Context, c *db.Contact) (*db.Contact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return p.memPool.SaveContact(ctx, c)
}

// slowSite reads nothing at acme.tn and, at any other domain, outlasts the search's budget then answers nobody
// without an error (a site whose pages timed out).
type slowSite struct{ calls int }

func (s *slowSite) Name() string { return "website" }

func (s *slowSite) Ready() bool { return true }

func (s *slowSite) Find(ctx context.Context, q core.ContactQuery) (*core.ContactLookup, error) {
	s.calls++
	if q.Domain != "acme.tn" {
		<-ctx.Done()
	}
	return &core.ContactLookup{Domain: q.Domain}, nil
}

func TestProspectBudgetSpentKeepsThePicks(t *testing.T) {
	h := newRecruiterHarness(nil)
	h.svc.Pool = ctxPool{h.pool}
	site := &slowSite{}
	h.svc.Finders = []core.ContactFinder{site, h.finder}
	h.disc.out = []core.Company{{Domain: "beta.tn", Name: "Beta", Description: "Beta fait du Python.", Country: "TN"}}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	picks, _, err := h.svc.prospect(ctx, uid, prospectQuery{Keywords: []string{"python"}, Country: "TN", Contacts: 3})
	require.NoError(t, err, "the budget running out is not a failure")
	require.Len(t, picks, 2, "Acme's two people found before the budget ran out")
	assert.Equal(t, "acme.tn", picks[0].cand.company.Domain)
	assert.Equal(t, 2, site.calls)
	assert.Contains(t, h.pool.lookups, "acme.tn|website", "a whole visit is recorded")
	assert.NotContains(t, h.pool.lookups, "beta.tn|website", "a visit cut short is not: the site is read again next time")
	assert.NotContains(t, h.pool.lookups, "beta.tn|hunter", "no finder asked once the budget is spent")
}

func TestFinderOrderTakesTurnsOnATie(t *testing.T) {
	h := newRecruiterHarness(nil)
	apollo := &testFinder{name: "apollo", ready: true, credits: 1}
	h.svc.Finders = []core.ContactFinder{h.finder, apollo}
	h.svc.Caps = map[string]int{"hunter": 50, "apollo": 50}
	first := map[string]int{}
	for range 4 {
		order, _, err := h.svc.finderOrder(context.Background(), h.now)
		require.NoError(t, err)
		require.Len(t, order, 2)
		first[order[0].Name()]++
	}
	assert.Equal(t, map[string]int{"hunter": 2, "apollo": 2}, first, "equal use: Hunter and Apollo take turns")
}

func TestFinderOrderRotatesThreeProviders(t *testing.T) {
	h := newRecruiterHarness(nil)
	apollo := &testFinder{name: "apollo", ready: true, credits: 1}
	quick := &testFinder{name: "quickenrich", ready: true, credits: 1}
	h.svc.Finders = []core.ContactFinder{h.finder, apollo, quick}
	h.svc.Caps = map[string]int{"hunter": 50, "apollo": 50, "quickenrich": 50}
	var firsts, seconds []string
	for range 6 {
		order, _, err := h.svc.finderOrder(context.Background(), h.now)
		require.NoError(t, err)
		require.Len(t, order, 3)
		firsts, seconds = append(firsts, order[0].Name()), append(seconds, order[1].Name())
	}
	assert.ElementsMatch(t, []string{"hunter", "hunter", "apollo", "apollo", "quickenrich", "quickenrich"}, firsts, "equal use: each takes the first turn")
	assert.ElementsMatch(t, []string{"hunter", "hunter", "apollo", "apollo", "quickenrich", "quickenrich"}, seconds, "and the fallback order rotates too")
}

func TestRecruiterSearchLeavesBigCompaniesOutAndAsksTheCountry(t *testing.T) {
	h := newRecruiterHarness(nil)
	h.offers.out = append([]core.OfferCompany{
		{Company: "Google", Domain: "google.com", Description: "Python at scale.", Country: "TN", MatchedTerms: []string{"Python"}},
		{Company: "KPMG Tunisie", Domain: "careers.kpmg.com", Description: "Data audit.", Country: "TN", MatchedTerms: []string{"Python", "data"}},
		{Company: "Telnet", Domain: "9itchi-pfe.com", Description: "Telnet fait de la data et du Python.", Country: "TN", MatchedTerms: []string{"Python"}},
	}, h.offers.out...)
	h.disc.out = nil

	out, apiErr := h.svc.Search(context.Background(), uid, searchReq(5, "Python"))
	require.Nil(t, apiErr)
	require.NotEmpty(t, out.Items)
	for _, q := range h.finder.got {
		assert.NotContains(t, []string{"google.com", "careers.kpmg.com", "9itchi-pfe.com"}, q.Domain, "never asked for a big group or this site")
		assert.Equal(t, "TN", q.Country, "the finder is told where the people should work")
	}
	for _, it := range out.Items {
		assert.NotEqual(t, "Google", it.Company)
		assert.NotEqual(t, "KPMG Tunisie", it.Company)
	}
}
