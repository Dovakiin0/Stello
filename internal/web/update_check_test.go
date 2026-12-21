package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Dovakiin0/Stello/v2/internal/crypto"
)

func TestIsNewerVersion(t *testing.T) {
	cases := []struct {
		current string
		latest  string
		want    bool
	}{
		{"v1.3.5", "v1.4.0", true},
		{"v1.3.5", "v1.3.6", true},
		{"v1.3.5", "v1.3.5", false},
		{"v1.10.0", "v1.9.9", false},
		{"1.3.5", "v1.3.6", true},
		{"v1.4.0-rc1", "v1.4.0", false},
		{"dev", "v1.3.5", false},
		{"", "v1.3.5", false},
		{"v1.3.5", "", false},
	}
	for _, tc := range cases {
		if got := isNewerVersion(tc.current, tc.latest); got != tc.want {
			t.Errorf("isNewerVersion(%q, %q) = %v, want %v", tc.current, tc.latest, got, tc.want)
		}
	}
}

func TestGetReleaseStatusAndCaching(t *testing.T) {
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v1.4.0","html_url":"https://github.com/Dovakiin0/Stello/releases/tag/v1.4.0"}`))
	}))
	defer ts.Close()

	srv, _, _ := newTestServer(t)
	srv.cfg.Version = "v1.3.5"
	srv.releaseAPIURL = ts.URL

	res1 := srv.getReleaseStatus(context.Background(), false)
	if res1.Err != "" || res1.LatestTag != "v1.4.0" {
		t.Fatalf("unexpected release status: %+v", res1)
	}
	if !isNewerVersion(srv.currentVersion(), res1.LatestTag) {
		t.Fatalf("expected v1.4.0 to be newer than v1.3.5")
	}

	// Subsequent non-forced call uses cache.
	_ = srv.getReleaseStatus(context.Background(), false)
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected 1 HTTP call (cached), got %d", got)
	}

	// Forced check refreshes from upstream.
	_ = srv.getReleaseStatus(context.Background(), true)
	if got := hits.Load(); got != 2 {
		t.Fatalf("expected 2 HTTP calls after force check, got %d", got)
	}
}

func TestSettingsUpdateBannerCommands(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v1.4.0","html_url":"https://github.com/Dovakiin0/Stello/releases/tag/v1.4.0"}`))
	}))
	defer ts.Close()

	srv, database, _ := newTestServer(t)
	srv.releaseAPIURL = ts.URL

	hash, err := crypto.HashPassword("correct-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.CreateInitialUser("admin", hash); err != nil {
		t.Fatal(err)
	}

	rLogin := formRequest(http.MethodPost, "/login", url.Values{
		"username": {"admin"},
		"password": {"correct-password"},
	})
	rLogin.RemoteAddr = "127.0.0.1:50001"
	wLogin := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wLogin, rLogin)
	sessCookie := cookieByName(wLogin.Result(), sessionCookieName)
	if sessCookie == nil {
		t.Fatalf("expected session cookie on login")
	}

	// Older version shows banner with stello upgrade and canonical fallback URL.
	srv.cfg.Version = "v1.3.5"
	rOutdated := httptest.NewRequest(http.MethodGet, "/settings?check=1", nil)
	rOutdated.AddCookie(sessCookie)
	wOutdated := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wOutdated, rOutdated)
	if wOutdated.Code != http.StatusOK {
		t.Fatalf("expected 200 for outdated /settings, got %d", wOutdated.Code)
	}
	body := wOutdated.Body.String()
	if !strings.Contains(body, "stello upgrade") {
		t.Fatalf("expected update banner to render 'stello upgrade'")
	}
	const wantFallback = "https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/update.sh"
	if !strings.Contains(body, wantFallback) {
		t.Fatalf("expected update banner to render canonical fallback URL %q", wantFallback)
	}

	// Up-to-date version omits the update banner.
	srv.cfg.Version = "v1.4.0"
	rCurrent := httptest.NewRequest(http.MethodGet, "/settings", nil)
	rCurrent.AddCookie(sessCookie)
	wCurrent := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wCurrent, rCurrent)
	if wCurrent.Code != http.StatusOK {
		t.Fatalf("expected 200 for current /settings, got %d", wCurrent.Code)
	}
	currentBody := wCurrent.Body.String()
	if strings.Contains(currentBody, "is available on GitHub") || strings.Contains(currentBody, "stello upgrade") || strings.Contains(currentBody, wantFallback) {
		t.Fatalf("expected update banner to be omitted when up to date")
	}
}
