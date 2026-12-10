package worldintel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// WorldMonitor X API v2 single-List cost and polling guard constants.
	DefaultXPollInterval     = 15 * time.Minute
	DefaultXListMaxResults   = 5
	DefaultXDailyPostLimit   = 650
	DefaultXMonthlyPostLimit = 20500
	XPostCostMicroUSD        = 5000 // $0.005 / post
	XMaxTextChars            = 800
	XTombstoneTTL            = 24 * time.Hour
	XMembershipAuditInterval = 24 * time.Hour
	XDeletionAuditInterval   = 24 * time.Hour
	XDeletionAuditBatchLimit = 25
	XAuthOrCreditsBackoff    = 30 * time.Minute
	XMax429Backoff           = 15 * time.Minute
	defaultXAPIBaseURL       = "https://api.x.com"
)

// XAccountPin pins an X account by immutable numeric accountId so @handle renames never fork identity.
type XAccountPin struct {
	Handle         string `json:"handle"`
	AccountID      string `json:"accountId"`
	Desk           string `json:"desk,omitempty"`
	Tier           int    `json:"tier,omitempty"`
	PropagandaRisk string `json:"propagandaRisk,omitempty"`
}

// XListConfig configures the opt-in BYOK X API v2 single-List poller.
type XListConfig struct {
	ListID           string        `json:"listId"`
	BearerToken      string        `json:"-"` // Never serialized to JSON or logged.
	APIBaseURL       string        `json:"-"` // Tests only; defaults to https://api.x.com.
	PollInterval     time.Duration `json:"pollInterval"`
	MaxResults       int           `json:"maxResults"`
	DailyPostLimit   int           `json:"dailyPostLimit"`
	MonthlyPostLimit int           `json:"monthlyPostLimit"`
	PinnedAccounts   []XAccountPin `json:"pinnedAccounts,omitempty"`
}

// XBudgetSnapshot reports current UTC daily and monthly returned-post consumption.
type XBudgetSnapshot struct {
	DayKey           string `json:"dayKey"`
	MonthKey         string `json:"monthKey"`
	DailyReserved    int    `json:"dailyReserved"`
	DailySettled     int    `json:"dailySettled"`
	DailyLimit       int    `json:"dailyLimit"`
	MonthlyReserved  int    `json:"monthlyReserved"`
	MonthlySettled   int    `json:"monthlySettled"`
	MonthlyLimit     int    `json:"monthlyLimit"`
	MonthlyCostMicro int64  `json:"monthlyCostMicroUsd"`
}

// XMembershipAuditResult reports drift detected by the $0 non-post-returning 24h membership check.
type XMembershipAuditResult struct {
	ListID       string   `json:"listId"`
	ListName     string   `json:"listName"`
	Private      bool     `json:"private"`
	MemberCount  int      `json:"memberCount"`
	MissingIDs   []string `json:"missingIds,omitempty"`
	ExtraIDs     []string `json:"extraIds,omitempty"`
	ProtectedIDs []string `json:"protectedIds,omitempty"`
	HandleDrift  []string `json:"handleDrift,omitempty"`
	Issues       []string `json:"issues,omitempty"`
	AuditedAt    int64    `json:"auditedAt"`
}

// XBudgetAdmission is a single-use token proving post budget was atomically reserved in SQLite.
type XBudgetAdmission struct {
	token    string
	dayKey   string
	monthKey string
	reserved int
	settled  bool
}

// XListPoller ports WorldMonitor's official X API v2 single-List architecture to Go + SQLite:
//   - 1 request per 15-min UTC slot (GET /2/lists/{id}/tweets)
//   - Immutable numeric accountId pinning + $0 24h membership audit
//   - Atomic SQLite returned-post budget reserve/settle ($0.005/post ceiling)
//   - 24h deletion audit + 24h tombstoning
//   - Distinct circuit breakers for 429 vs 401/403 ("auth") vs 402 ("credits")
type XListPoller struct {
	store  *store
	client *http.Client
	now    func() time.Time
	cfg    XListConfig

	mu           sync.Mutex
	backoffUntil time.Time
	backoffCause string // "" | "rate_limit" | "auth" | "credits"
	rateAttempts int
	admissions   map[string]*XBudgetAdmission
	lastMemberAt time.Time
	lastDeleteAt time.Time
}

// NewXListPoller creates an opt-in X API v2 List poller backed by SQLite budget & tombstones.
func NewXListPoller(st *store, cfg XListConfig, transport http.RoundTripper, nowFn func() time.Time) (*XListPoller, error) {
	if st == nil {
		return nil, errors.New("x list poller requires worldintel store")
	}
	if strings.TrimSpace(cfg.ListID) == "" {
		return nil, errors.New("x list poller requires listId")
	}
	if strings.TrimSpace(cfg.BearerToken) == "" {
		return nil, errors.New("x list poller requires bearerToken")
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = DefaultXPollInterval
	}
	if cfg.MaxResults <= 0 || cfg.MaxResults > 100 {
		cfg.MaxResults = DefaultXListMaxResults
	}
	if cfg.DailyPostLimit <= 0 {
		cfg.DailyPostLimit = DefaultXDailyPostLimit
	}
	if cfg.MonthlyPostLimit <= 0 {
		cfg.MonthlyPostLimit = DefaultXMonthlyPostLimit
	}
	if strings.TrimSpace(cfg.APIBaseURL) == "" {
		cfg.APIBaseURL = defaultXAPIBaseURL
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	return &XListPoller{
		store:      st,
		client:     newHTTPClient(transport, KindXList, false),
		now:        nowFn,
		cfg:        cfg,
		admissions: make(map[string]*XBudgetAdmission),
	}, nil
}

// BackoffState returns the current typed circuit-breaker status ("auth" | "credits" | "rate_limit" | "").
func (p *XListPoller) BackoffState() (cause string, until time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.now().Before(p.backoffUntil) {
		return "", time.Time{}
	}
	return p.backoffCause, p.backoffUntil
}

// ReservePostBudget atomically reserves up to maxPosts against both daily and monthly SQLite limits.
func (p *XListPoller) ReservePostBudget(ctx context.Context, maxPosts int) (*XBudgetAdmission, error) {
	if maxPosts <= 0 {
		return nil, errors.New("reservation must be positive")
	}
	now := p.now().UTC()
	dayKey := "day:" + now.Format("2006-01-02")
	monthKey := "month:" + now.Format("2006-01")

	p.store.mu.RLock()
	defer p.store.mu.RUnlock()
	if p.store.closed || p.store.db == nil {
		return nil, errors.New("worldintel store closed")
	}

	tx, err := p.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	readBucket := func(key, ptype string) (reserved, settled int, cost int64, err error) {
		_, _ = tx.ExecContext(ctx, `
INSERT OR IGNORE INTO x_post_budget (period_key, period_type, reserved_posts, settled_posts, cost_micro_usd, updated_at)
VALUES (?, ?, 0, 0, 0, ?)
`, key, ptype, now.Unix())
		err = tx.QueryRowContext(ctx, `
SELECT reserved_posts, settled_posts, cost_micro_usd FROM x_post_budget WHERE period_key = ?
`, key).Scan(&reserved, &settled, &cost)
		return
	}

	dRes, dSet, _, err := readBucket(dayKey, "day")
	if err != nil {
		return nil, err
	}
	mRes, mSet, _, err := readBucket(monthKey, "month")
	if err != nil {
		return nil, err
	}
	if dRes+dSet+maxPosts > p.cfg.DailyPostLimit {
		return nil, fmt.Errorf("x daily post budget exhausted (%d/%d)", dRes+dSet, p.cfg.DailyPostLimit)
	}
	if mRes+mSet+maxPosts > p.cfg.MonthlyPostLimit {
		return nil, fmt.Errorf("x monthly post budget exhausted (%d/%d)", mRes+mSet, p.cfg.MonthlyPostLimit)
	}

	if _, err := tx.ExecContext(ctx, `
UPDATE x_post_budget SET reserved_posts = reserved_posts + ?, updated_at = ? WHERE period_key IN (?, ?)
`, maxPosts, now.Unix(), dayKey, monthKey); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	var rnd [12]byte
	_, _ = rand.Read(rnd[:])
	adm := &XBudgetAdmission{
		token:    hex.EncodeToString(rnd[:]),
		dayKey:   dayKey,
		monthKey: monthKey,
		reserved: maxPosts,
	}
	p.mu.Lock()
	p.admissions[adm.token] = adm
	p.mu.Unlock()
	return adm, nil
}

// SettlePostBudget consumes a single-use admission token and records actual returned post count.
func (p *XListPoller) SettlePostBudget(ctx context.Context, adm *XBudgetAdmission, actualPosts int) error {
	if adm == nil {
		return errors.New("missing x post budget admission")
	}
	if actualPosts < 0 {
		actualPosts = 0
	}
	p.mu.Lock()
	existing, ok := p.admissions[adm.token]
	if !ok || existing.settled {
		p.mu.Unlock()
		return errors.New("x post budget admission invalid or already settled")
	}
	existing.settled = true
	delete(p.admissions, adm.token)
	p.mu.Unlock()

	now := p.now().UTC()
	p.store.mu.RLock()
	defer p.store.mu.RUnlock()
	if p.store.closed || p.store.db == nil {
		return errors.New("worldintel store closed")
	}
	costDelta := int64(actualPosts) * XPostCostMicroUSD
	_, err := p.store.db.ExecContext(ctx, `
UPDATE x_post_budget
SET reserved_posts = MAX(0, reserved_posts - ?),
    settled_posts = settled_posts + ?,
    cost_micro_usd = cost_micro_usd + ?,
    updated_at = ?
WHERE period_key IN (?, ?)
`, adm.reserved, actualPosts, costDelta, now.Unix(), adm.dayKey, adm.monthKey)
	return err
}

// BudgetSnapshot reads current daily and monthly post usage from SQLite.
func (p *XListPoller) BudgetSnapshot(ctx context.Context) (XBudgetSnapshot, error) {
	now := p.now().UTC()
	snap := XBudgetSnapshot{
		DayKey:       "day:" + now.Format("2006-01-02"),
		MonthKey:     "month:" + now.Format("2006-01"),
		DailyLimit:   p.cfg.DailyPostLimit,
		MonthlyLimit: p.cfg.MonthlyPostLimit,
	}
	p.store.mu.RLock()
	defer p.store.mu.RUnlock()
	if p.store.closed || p.store.db == nil {
		return snap, errors.New("worldintel store closed")
	}
	_ = p.store.reader().QueryRowContext(ctx, `
SELECT reserved_posts, settled_posts FROM x_post_budget WHERE period_key = ?
`, snap.DayKey).Scan(&snap.DailyReserved, &snap.DailySettled)
	_ = p.store.reader().QueryRowContext(ctx, `
SELECT reserved_posts, settled_posts, cost_micro_usd FROM x_post_budget WHERE period_key = ?
`, snap.MonthKey).Scan(&snap.MonthlyReserved, &snap.MonthlySettled, &snap.MonthlyCostMicro)
	return snap, nil
}

func (p *XListPoller) doXRequest(ctx context.Context, pathWithQuery string) ([]byte, int, http.Header, error) {
	if cause, until := p.BackoffState(); cause != "" {
		return nil, 0, nil, fmt.Errorf("x api circuit breaker active (%s until %s)", cause, until.UTC().Format(time.RFC3339))
	}
	base := strings.TrimRight(p.cfg.APIBaseURL, "/")
	fullURL := base + pathWithQuery
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return nil, 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+p.cfg.BearerToken)
	req.Header.Set("User-Agent", "fased-worldintel/1.0")
	req.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, 0, nil, err
	}
	defer resp.Body.Close()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if readErr != nil {
		return nil, resp.StatusCode, resp.Header, readErr
	}
	if len(body) > maxResponseBytes {
		return nil, resp.StatusCode, resp.Header, errors.New("x api response exceeded 2 MiB")
	}

	now := p.now()
	p.mu.Lock()
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		p.rateAttempts++
		d := parseRetryAfterDuration(resp.Header.Get("Retry-After"), resp.Header.Get("x-rate-limit-reset"), now)
		if d <= 0 {
			shift := p.rateAttempts
			if shift > 10 {
				shift = 10
			}
			d = time.Second << shift
		}
		if d > XMax429Backoff {
			d = XMax429Backoff
		}
		p.backoffCause = "rate_limit"
		p.backoffUntil = now.Add(d)
	case http.StatusUnauthorized, http.StatusForbidden:
		p.backoffCause = "auth"
		p.backoffUntil = now.Add(XAuthOrCreditsBackoff)
	case http.StatusPaymentRequired:
		p.backoffCause = "credits"
		p.backoffUntil = now.Add(XAuthOrCreditsBackoff)
	default:
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			p.rateAttempts = 0
			p.backoffCause = ""
			p.backoffUntil = time.Time{}
		}
	}
	p.mu.Unlock()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return body, resp.StatusCode, resp.Header, fmt.Errorf("x api HTTP %d", resp.StatusCode)
	}
	return body, resp.StatusCode, resp.Header, nil
}

// PollListOnce executes one budgeted single-List fetch (GET /2/lists/{id}/tweets) and returns
// normalized, tombstones-filtered IntelEvents pinned to numeric accountId.
func (p *XListPoller) PollListOnce(ctx context.Context, src SourceConfig) ([]IntelEvent, error) {
	adm, err := p.ReservePostBudget(ctx, p.cfg.MaxResults)
	if err != nil {
		return nil, err
	}
	settled := false
	defer func() {
		if !settled {
			// Unknown failure settles conservatively as 0 posts returned when network failed before body.
			_ = p.SettlePostBudget(context.Background(), adm, 0)
		}
	}()

	q := url.Values{}
	q.Set("max_results", strconv.Itoa(p.cfg.MaxResults))
	q.Set("tweet.fields", "author_id,created_at,lang,public_metrics,referenced_tweets,attachments")
	q.Set("expansions", "author_id")
	q.Set("user.fields", "id,name,username")
	path := fmt.Sprintf("/2/lists/%s/tweets?%s", url.PathEscape(p.cfg.ListID), q.Encode())

	raw, _, _, err := p.doXRequest(ctx, path)
	if err != nil {
		return nil, err
	}

	var doc struct {
		Data []struct {
			ID        string `json:"id"`
			AuthorID  string `json:"author_id"`
			Text      string `json:"text"`
			CreatedAt string `json:"created_at"`
			Lang      string `json:"lang"`
		} `json:"data"`
		Includes struct {
			Users []struct {
				ID       string `json:"id"`
				Name     string `json:"name"`
				Username string `json:"username"`
			} `json:"users"`
		} `json:"includes"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("decode x list tweets: %w", err)
	}
	settled = true
	if sErr := p.SettlePostBudget(ctx, adm, len(doc.Data)); sErr != nil {
		return nil, sErr
	}

	pinByID := make(map[string]XAccountPin, len(p.cfg.PinnedAccounts))
	for _, pin := range p.cfg.PinnedAccounts {
		if pin.AccountID != "" {
			pinByID[pin.AccountID] = pin
		}
	}
	userByID := make(map[string]string, len(doc.Includes.Users))
	for _, u := range doc.Includes.Users {
		if u.ID != "" && u.Username != "" {
			userByID[u.ID] = u.Username
		}
	}

	nowSec := p.now().UTC().Unix()
	nowMs := p.now().UTC().UnixMilli()
	out := make([]IntelEvent, 0, len(doc.Data))
	for _, tw := range doc.Data {
		if tw.ID == "" {
			continue
		}
		if p.isTombstoned(ctx, tw.ID, nowMs) {
			continue
		}
		handle := userByID[tw.AuthorID]
		pin, pinned := pinByID[tw.AuthorID]
		if handle == "" && pinned {
			handle = pin.Handle
		}
		if handle == "" {
			handle = "i"
		}
		cleanText := StripUntrustedMarkup(tw.Text, XMaxTextChars)
		if cleanText == "" {
			continue
		}
		title := StripUntrustedMarkup(cleanText, 240)
		permalink := fmt.Sprintf("https://x.com/%s/status/%s", url.PathEscape(strings.TrimPrefix(handle, "@")), url.PathEscape(tw.ID))
		pubAt := parseFlexibleTimestamp(tw.CreatedAt, nowSec)
		reg, cc, lat, lon := InferLocation(cleanText, src.Region)
		srcName := "@" + strings.TrimPrefix(handle, "@")
		if handle == "i" {
			srcName = src.Name
		}
		cat := src.Category
		if cat == "" {
			cat = CategoryMacro
		}
		out = append(out, IntelEvent{
			ID:           fmt.Sprintf("x:%s:%s", strings.TrimPrefix(handle, "@"), tw.ID),
			SourceID:     src.ID,
			SourceName:   srcName,
			Category:     cat,
			Title:        title,
			Summary:      cleanText,
			URL:          permalink,
			LinkVerified: true,
			Region:       reg,
			CountryCode:  cc,
			Lat:          lat,
			Lon:          lon,
			Tickers:      ExtractTickers(cleanText),
			PublishedAt:  pubAt,
			IngestedAt:   nowSec,
			ReceivedAtMs: nowMs,
			Lane:         LaneBroad,
			Catalyst:     DetectCatalyst(title, cleanText, KindXList),
			Untrusted:    true,
		})
	}
	return out, nil
}

// AuditListMembership executes WorldMonitor's $0 non-post-returning 24h membership check
// (GET /2/lists/{id} + GET /2/lists/{id}/members) without consuming post budget.
func (p *XListPoller) AuditListMembership(ctx context.Context) (XMembershipAuditResult, error) {
	now := p.now().UTC()
	res := XMembershipAuditResult{
		ListID:    p.cfg.ListID,
		AuditedAt: now.Unix(),
	}
	metaPath := fmt.Sprintf("/2/lists/%s?list.fields=id,name,description,private,member_count", url.PathEscape(p.cfg.ListID))
	metaRaw, _, _, err := p.doXRequest(ctx, metaPath)
	if err != nil {
		return res, err
	}
	var metaDoc struct {
		Data struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			Private     bool   `json:"private"`
			MemberCount int    `json:"member_count"`
		} `json:"data"`
	}
	if err := json.Unmarshal(metaRaw, &metaDoc); err != nil {
		return res, err
	}
	res.ListName = metaDoc.Data.Name
	res.Private = metaDoc.Data.Private
	res.MemberCount = metaDoc.Data.MemberCount
	if res.Private {
		res.Issues = append(res.Issues, "list-private")
	}

	memPath := fmt.Sprintf("/2/lists/%s/members?max_results=100&user.fields=id,name,username,protected", url.PathEscape(p.cfg.ListID))
	memRaw, _, _, err := p.doXRequest(ctx, memPath)
	if err != nil {
		return res, err
	}
	var memDoc struct {
		Data []struct {
			ID        string `json:"id"`
			Username  string `json:"username"`
			Protected bool   `json:"protected"`
		} `json:"data"`
	}
	if err := json.Unmarshal(memRaw, &memDoc); err != nil {
		return res, err
	}

	actualByID := make(map[string]struct {
		username  string
		protected bool
	}, len(memDoc.Data))
	for _, u := range memDoc.Data {
		actualByID[u.ID] = struct {
			username  string
			protected bool
		}{username: u.Username, protected: u.Protected}
		if u.Protected {
			res.ProtectedIDs = append(res.ProtectedIDs, u.ID)
		}
	}

	expectedIDs := make(map[string]bool, len(p.cfg.PinnedAccounts))
	for _, pin := range p.cfg.PinnedAccounts {
		expectedIDs[pin.AccountID] = true
		actual, ok := actualByID[pin.AccountID]
		if !ok {
			res.MissingIDs = append(res.MissingIDs, pin.AccountID)
			continue
		}
		if pin.Handle != "" && !strings.EqualFold(strings.TrimPrefix(pin.Handle, "@"), actual.username) {
			res.HandleDrift = append(res.HandleDrift, fmt.Sprintf("%s:%s->%s", pin.AccountID, pin.Handle, actual.username))
		}
	}
	for id := range actualByID {
		if len(expectedIDs) > 0 && !expectedIDs[id] {
			res.ExtraIDs = append(res.ExtraIDs, id)
		}
	}
	if len(res.MissingIDs) > 0 {
		res.Issues = append(res.Issues, "missing-members")
	}
	if len(res.ExtraIDs) > 0 {
		res.Issues = append(res.Issues, "extra-members")
	}
	if len(res.ProtectedIDs) > 0 {
		res.Issues = append(res.Issues, "protected-member")
	}
	if len(res.HandleDrift) > 0 {
		res.Issues = append(res.Issues, "handle-mismatch")
	}
	p.mu.Lock()
	p.lastMemberAt = now
	p.mu.Unlock()
	return res, nil
}

// AuditDeletedPosts checks up to 25 post IDs against GET /2/tweets?ids=... and records 24h tombstones
// in SQLite for any deleted/missing posts (R4 compliance).
func (p *XListPoller) AuditDeletedPosts(ctx context.Context, postIDs []string) ([]string, error) {
	if len(postIDs) == 0 {
		return nil, nil
	}
	if len(postIDs) > XDeletionAuditBatchLimit {
		postIDs = postIDs[:XDeletionAuditBatchLimit]
	}
	adm, err := p.ReservePostBudget(ctx, len(postIDs))
	if err != nil {
		return nil, err
	}
	settled := false
	defer func() {
		if !settled {
			_ = p.SettlePostBudget(context.Background(), adm, 0)
		}
	}()

	q := url.Values{}
	q.Set("ids", strings.Join(postIDs, ","))
	raw, _, _, err := p.doXRequest(ctx, "/2/tweets?"+q.Encode())
	if err != nil {
		return nil, err
	}
	var doc struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Errors []struct {
			ResourceID string `json:"resource_id"`
			Type       string `json:"type"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	settled = true
	_ = p.SettlePostBudget(ctx, adm, len(doc.Data))

	alive := make(map[string]bool, len(doc.Data))
	for _, d := range doc.Data {
		alive[d.ID] = true
	}
	deletedSet := make(map[string]bool)
	for _, e := range doc.Errors {
		if e.ResourceID != "" && strings.Contains(e.Type, "resource-not-found") {
			deletedSet[e.ResourceID] = true
		}
	}
	for _, id := range postIDs {
		if !alive[id] {
			deletedSet[id] = true
		}
	}
	if len(deletedSet) == 0 {
		return nil, nil
	}

	nowMs := p.now().UTC().UnixMilli()
	expMs := nowMs + XTombstoneTTL.Milliseconds()
	deleted := make([]string, 0, len(deletedSet))
	p.store.mu.RLock()
	defer p.store.mu.RUnlock()
	if !p.store.closed && p.store.db != nil {
		for id := range deletedSet {
			deleted = append(deleted, id)
			_, _ = p.store.db.ExecContext(ctx, `
INSERT OR REPLACE INTO x_tombstones (post_id, deleted_at_ms, expires_at_ms) VALUES (?, ?, ?)
`, id, nowMs, expMs)
		}
		_, _ = p.store.db.ExecContext(ctx, `DELETE FROM x_tombstones WHERE expires_at_ms < ?`, nowMs)
	}
	p.mu.Lock()
	p.lastDeleteAt = p.now().UTC()
	p.mu.Unlock()
	return deleted, nil
}

func (p *XListPoller) isTombstoned(ctx context.Context, postID string, nowMs int64) bool {
	p.store.mu.RLock()
	defer p.store.mu.RUnlock()
	if p.store.closed || p.store.db == nil {
		return false
	}
	var expMs int64
	if err := p.store.reader().QueryRowContext(ctx, `SELECT expires_at_ms FROM x_tombstones WHERE post_id = ?`, postID).Scan(&expMs); err != nil {
		return false
	}
	return expMs > nowMs
}

func parseRetryAfterDuration(retryAfter, resetEpoch string, now time.Time) time.Duration {
	if s := strings.TrimSpace(retryAfter); s != "" {
		if secs, err := strconv.Atoi(s); err == nil && secs > 0 {
			return time.Duration(secs) * time.Second
		}
		if t, err := http.ParseTime(s); err == nil && t.After(now) {
			return t.Sub(now)
		}
	}
	if r := strings.TrimSpace(resetEpoch); r != "" {
		if epoch, err := strconv.ParseInt(r, 10, 64); err == nil {
			target := time.Unix(epoch, 0)
			if target.After(now) {
				return target.Sub(now)
			}
		}
	}
	return 0
}
