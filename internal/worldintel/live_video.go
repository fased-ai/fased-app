package worldintel

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	liveVideoCacheTTL   = 15 * time.Minute
	liveVideoMaxEntries = 64
	liveVideoMaxBytes   = 2 * 1024 * 1024
)

var (
	youtubeChannelIDRe   = regexp.MustCompile(`^UC[A-Za-z0-9_-]{18,28}$`)
	youtubeCanonicalRe   = regexp.MustCompile(`<link\s+rel="canonical"\s+href="https://www\.youtube\.com/watch\?v=([A-Za-z0-9_-]{11})"`)
	youtubeVideoIDJSONRe = regexp.MustCompile(`"videoId":"([A-Za-z0-9_-]{11})"`)
	youtubeOGURLRe       = regexp.MustCompile(`property="og:url"\s+content="https://www\.youtube\.com/watch\?v=([A-Za-z0-9_-]{11})"`)
)

// LiveVideoResolution is returned by GET /api/v1/intel/live-video/resolve.
type LiveVideoResolution struct {
	ChannelID  string `json:"channelId"`
	VideoID    string `json:"videoId,omitempty"`
	Live       bool   `json:"live"`
	EmbedURL   string `json:"embedUrl,omitempty"`
	ResolvedAt int64  `json:"resolvedAt"`
}

type cachedLiveVideo struct {
	res       LiveVideoResolution
	expiresAt time.Time
}

var (
	liveVideoCacheMu sync.Mutex
	liveVideoCache   = make(map[string]cachedLiveVideo)
)

// ExtractLiveYouTubeVideoID inspects a YouTube /channel/<id>/live HTML page and extracts
// the active broadcast videoId only when the page indicates an active live stream.
func ExtractLiveYouTubeVideoID(htmlBody string) (string, bool) {
	if htmlBody == "" {
		return "", false
	}
	isLive := strings.Contains(htmlBody, `"isLive":true`) ||
		strings.Contains(htmlBody, `"isLiveNow":true`) ||
		strings.Contains(htmlBody, `"isLiveBroadcast":true`) ||
		strings.Contains(htmlBody, `"liveBroadcastDetails"`)
	if !isLive {
		return "", false
	}
	if m := youtubeCanonicalRe.FindStringSubmatch(htmlBody); len(m) == 2 {
		return m[1], true
	}
	if m := youtubeOGURLRe.FindStringSubmatch(htmlBody); len(m) == 2 {
		return m[1], true
	}
	if m := youtubeVideoIDJSONRe.FindStringSubmatch(htmlBody); len(m) == 2 {
		return m[1], true
	}
	return "", false
}

// ResolveLiveVideo resolves the active YouTube live broadcast video ID for a validated
// channel ID (UC...) so the opt-in Live TV player uses youtube-nocookie.com/embed/<videoId>
// instead of error-prone channel embeds. Cached for 15 minutes in memory.
func (s *Service) ResolveLiveVideo(ctx context.Context, channelID string) (LiveVideoResolution, error) {
	cleanID := strings.TrimSpace(channelID)
	if !youtubeChannelIDRe.MatchString(cleanID) {
		return LiveVideoResolution{}, fmt.Errorf("invalid YouTube channel id")
	}

	now := time.Now().UTC()
	if s != nil && s.now != nil {
		now = s.now().UTC()
	}

	if s != nil && s.fixtureMode {
		return LiveVideoResolution{
			ChannelID:  cleanID,
			VideoID:    "fixtureLive",
			Live:       true,
			EmbedURL:   "https://www.youtube-nocookie.com/embed/fixtureLive?autoplay=1&mute=1&rel=0",
			ResolvedAt: now.Unix(),
		}, nil
	}

	liveVideoCacheMu.Lock()
	if cached, ok := liveVideoCache[cleanID]; ok && now.Before(cached.expiresAt) {
		liveVideoCacheMu.Unlock()
		return cached.res, nil
	}
	liveVideoCacheMu.Unlock()

	client := s.publicClient
	if client == nil {
		client = newHTTPClient(s.httpTransport, "", false)
	}
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	targetURL := "https://www.youtube.com/channel/" + cleanID + "/live"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return LiveVideoResolution{}, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Cookie", "SOCS=CAESEwgDEgk2MTk4NDYwODMaAmVuIAEaBgiA_LyaBg")

	resp, err := client.Do(req)
	if err != nil {
		return LiveVideoResolution{}, err
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, liveVideoMaxBytes))
	if err != nil {
		return LiveVideoResolution{}, err
	}

	res := LiveVideoResolution{
		ChannelID:  cleanID,
		ResolvedAt: now.Unix(),
	}
	if resp.StatusCode == http.StatusOK {
		if vid, ok := ExtractLiveYouTubeVideoID(string(bodyBytes)); ok {
			res.VideoID = vid
			res.Live = true
			res.EmbedURL = "https://www.youtube-nocookie.com/embed/" + vid + "?autoplay=1&mute=1&rel=0"
		}
	}

	liveVideoCacheMu.Lock()
	if len(liveVideoCache) >= liveVideoMaxEntries {
		for k, v := range liveVideoCache {
			if !now.Before(v.expiresAt) {
				delete(liveVideoCache, k)
			}
		}
		if len(liveVideoCache) >= liveVideoMaxEntries {
			liveVideoCache = make(map[string]cachedLiveVideo)
		}
	}
	ttl := liveVideoCacheTTL
	if !res.Live {
		ttl = 3 * time.Minute
	}
	liveVideoCache[cleanID] = cachedLiveVideo{res: res, expiresAt: now.Add(ttl)}
	liveVideoCacheMu.Unlock()

	return res, nil
}
