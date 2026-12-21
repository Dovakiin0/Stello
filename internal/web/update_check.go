package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	githubReleaseAPI  = "https://api.github.com/repos/Dovakiin0/Stello/releases/latest"
	githubReleasePage = "https://github.com/Dovakiin0/Stello/releases/latest"
	updateCmd         = "stello upgrade"
	updateFallbackCmd = "curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/update.sh | sudo bash"
)

type releaseCheck struct {
	LatestTag string
	LatestURL string
	CheckedAt time.Time
	Err       string
}

func (s *Server) currentVersion() string {
	v := strings.TrimSpace(s.cfg.Version)
	if v == "" {
		return "dev"
	}
	return v
}

func (s *Server) getReleaseStatus(ctx context.Context, force bool) releaseCheck {
	s.relMu.Lock()
	cached := s.relCache
	s.relMu.Unlock()

	if !force && !cached.CheckedAt.IsZero() {
		ttl := time.Hour
		if cached.Err != "" {
			ttl = 5 * time.Minute
		}
		if time.Since(cached.CheckedAt) < ttl {
			return cached
		}
	}

	apiURL := s.releaseAPIURL
	if apiURL == "" {
		apiURL = githubReleaseAPI
	}

	reqCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	res := releaseCheck{CheckedAt: time.Now().UTC(), LatestURL: githubReleasePage}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, apiURL, nil)
	if err != nil {
		res.Err = err.Error()
		return s.storeReleaseCheck(res)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "stello/"+s.currentVersion())

	resp, err := (&http.Client{Timeout: 4 * time.Second}).Do(req)
	if err != nil {
		res.Err = err.Error()
		return s.storeReleaseCheck(res)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		res.Err = fmt.Sprintf("GitHub API HTTP %d", resp.StatusCode)
		return s.storeReleaseCheck(res)
	}

	var payload struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		res.Err = err.Error()
		return s.storeReleaseCheck(res)
	}
	res.LatestTag = strings.TrimSpace(payload.TagName)
	if strings.TrimSpace(payload.HTMLURL) != "" {
		res.LatestURL = strings.TrimSpace(payload.HTMLURL)
	}
	return s.storeReleaseCheck(res)
}

func (s *Server) storeReleaseCheck(res releaseCheck) releaseCheck {
	s.relMu.Lock()
	// Keep previous good tag if a periodic refresh fails transiently.
	if res.Err != "" && s.relCache.LatestTag != "" && res.LatestTag == "" {
		res.LatestTag = s.relCache.LatestTag
		if s.relCache.LatestURL != "" {
			res.LatestURL = s.relCache.LatestURL
		}
	}
	s.relCache = res
	s.relMu.Unlock()
	return res
}

func (s *Server) cachedUpdateAvailable() bool {
	cur := s.currentVersion()
	if cur == "dev" {
		return false
	}

	s.relMu.Lock()
	cached := s.relCache
	ttl := time.Hour
	if cached.Err != "" {
		ttl = 5 * time.Minute
	}
	stale := cached.CheckedAt.IsZero() || time.Since(cached.CheckedAt) >= ttl
	shouldFetch := stale && !s.relFetching
	if shouldFetch {
		s.relFetching = true
	}
	s.relMu.Unlock()

	if shouldFetch {
		go func() {
			defer func() {
				s.relMu.Lock()
				s.relFetching = false
				s.relMu.Unlock()
			}()
			s.getReleaseStatus(context.Background(), false)
		}()
	}
	return isNewerVersion(cur, cached.LatestTag)
}

func isNewerVersion(current, latest string) bool {
	cur := strings.TrimSpace(current)
	lat := strings.TrimSpace(latest)
	if cur == "" || cur == "dev" || lat == "" {
		return false
	}
	cp, ok1 := parseSemverParts(cur)
	lp, ok2 := parseSemverParts(lat)
	if !ok1 || !ok2 {
		return false
	}
	for i := 0; i < len(cp) || i < len(lp); i++ {
		var cv, lv int
		if i < len(cp) {
			cv = cp[i]
		}
		if i < len(lp) {
			lv = lp[i]
		}
		if lv != cv {
			return lv > cv
		}
	}
	return false
}

func parseSemverParts(raw string) ([]int, bool) {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}
	if s == "" {
		return nil, false
	}
	fields := strings.Split(s, ".")
	parts := make([]int, 0, len(fields))
	for _, f := range fields {
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 {
			return nil, false
		}
		parts = append(parts, n)
	}
	return parts, true
}
