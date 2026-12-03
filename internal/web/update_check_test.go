package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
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
