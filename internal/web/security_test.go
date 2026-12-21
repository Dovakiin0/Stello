package web

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Dovakiin0/Stello/v2/internal/config"
	"github.com/Dovakiin0/Stello/v2/internal/crypto"
	"github.com/Dovakiin0/Stello/v2/internal/db"
	"github.com/Dovakiin0/Stello/v2/internal/notify"
	"github.com/Dovakiin0/Stello/v2/internal/reconciler"
)

func newTestServer(t *testing.T) (*Server, *db.DB, *crypto.Vault) {
	t.Helper()
	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	vault, err := crypto.LoadOrCreateVault(dataDir, "")
	if err != nil {
		t.Fatalf("LoadOrCreateVault: %v", err)
	}
	notifier := notify.NewNotifier(database, vault)
	rec := reconciler.New(dataDir, database, vault, notifier)
	cfg := config.Config{
		Addr:    "127.0.0.1:8080",
		DataDir: dataDir,
	}
	srv, err := NewServer(cfg, database, vault, rec, notifier)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return srv, database, vault
}

func formRequest(method, target string, vals url.Values) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(vals.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.RemoteAddr = "198.51.100.10:12345"
	return req
}

func cookieByName(res *http.Response, name string) *http.Cookie {
	for _, c := range res.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestSecurityHeadersAndAtomicSetup(t *testing.T) {
	srv, database, _ := newTestServer(t)

	// Verify security headers on GET /setup (including HSTS over trusted HTTPS proxy)
	req := httptest.NewRequest(http.MethodGet, "/setup", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /setup status = %d", rec.Code)
	}
	for hdr, want := range map[string]string{
		"X-Frame-Options":           "DENY",
		"X-Content-Type-Options":    "nosniff",
		"Referrer-Policy":           "same-origin",
		"Strict-Transport-Security": "max-age=31536000",
		"Cache-Control":             "no-store",
	} {
		if got := rec.Header().Get(hdr); got != want {
			t.Fatalf("header %s = %q, want %q", hdr, got, want)
		}
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("CSP missing frame-ancestors 'none': %q", csp)
	}

	// Setup without or with invalid setup_token must be rejected
	badSetup := url.Values{
		"setup_token":      {"wrong-token"},
		"username":         {"attacker"},
		"password":         {"supersecret123"},
		"confirm_password": {"supersecret123"},
	}
	rBadSetup := formRequest(http.MethodPost, "/setup", badSetup)
	wBadSetup := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wBadSetup, rBadSetup)
	if n, _ := database.UserCount(); n != 0 {
		t.Fatalf("expected 0 users after bad setup token, got %d", n)
	}

	validTok := srv.setupToken
	if validTok == "" {
		t.Fatal("expected generated first-boot setupToken")
	}
	info, err := os.Stat(srv.setupTokenPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("setup.token mode = %v err=%v, want 0600", info, err)
	}

	// Concurrent /setup with valid token must only create 1 admin
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			form := url.Values{
				"setup_token":      {validTok},
				"username":         {fmt.Sprintf("admin%d", i)},
				"password":         {"supersecret123"},
				"confirm_password": {"supersecret123"},
			}
			r := formRequest(http.MethodPost, "/setup", form)
			w := httptest.NewRecorder()
			srv.Handler().ServeHTTP(w, r)
		}()
	}
	wg.Wait()

	n, err := database.UserCount()
	if err != nil || n != 1 {
		t.Fatalf("expected exactly 1 user after concurrent setup, got %d err=%v", n, err)
	}
	if _, err := os.Stat(srv.setupTokenPath); !os.IsNotExist(err) {
		t.Fatalf("expected setup.token to be deleted after initial setup, err=%v", err)
	}

	// Subsequent /setup redirects to /login
	form := url.Values{
		"username":         {"attacker"},
		"password":         {"supersecret123"},
		"confirm_password": {"supersecret123"},
	}
	r2 := formRequest(http.MethodPost, "/setup", form)
	w2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w2, r2)
	if w2.Code != http.StatusSeeOther || w2.Header().Get("Location") != "/login" {
		t.Fatalf("expected redirect to /login, got %d %q", w2.Code, w2.Header().Get("Location"))
	}
}

func TestLoginRateLimitProxyTrustAndPasswordChangeRevocation(t *testing.T) {
	srv, database, _ := newTestServer(t)

	hash, err := crypto.HashPassword("correct-password")
	if err != nil {
		t.Fatal(err)
	}
	uid, err := database.CreateInitialUser("admin", hash)
	if err != nil {
		t.Fatal(err)
	}

	// Create two sessions: session1 (attacker/other device) and session2 (active browser)
	badForm := url.Values{"username": {"admin"}, "password": {"wrong-password"}}

	// Untrusted non-loopback peer spoofing X-Forwarded-For should still be rate-limited by RemoteAddr.
	unknownForm := url.Values{"username": {"no-such-user"}, "password": {"wrong-password"}}
	rUnknown := formRequest(http.MethodPost, "/login", unknownForm)
	rUnknown.RemoteAddr = "203.0.113.51:4444"
	wUnknown := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wUnknown, rUnknown)
	if wUnknown.Code != http.StatusSeeOther || wUnknown.Header().Get("Location") != "/login" {
		t.Fatalf("unknown user login unexpected status %d", wUnknown.Code)
	}

	for i := 0; i < 8; i++ {
		r := formRequest(http.MethodPost, "/login", badForm)
		r.RemoteAddr = "203.0.113.50:4444"
		r.Header.Set("X-Forwarded-For", fmt.Sprintf("10.0.0.%d", i+1))
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("attempt %d unexpected status %d", i+1, w.Code)
		}
	}
	rBlocked := formRequest(http.MethodPost, "/login", badForm)
	rBlocked.RemoteAddr = "203.0.113.50:4444"
	rBlocked.Header.Set("X-Forwarded-For", "10.0.0.99")
	wBlocked := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wBlocked, rBlocked)
	if wBlocked.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 9th attempt from same untrusted peer, got %d", wBlocked.Code)
	}
	if wBlocked.Header().Get("Retry-After") == "" {
		t.Fatalf("expected Retry-After header on 429")
	}

	// Loopback reverse proxy peer IS trusted for X-Forwarded-For and X-Forwarded-Proto.
	goodForm := url.Values{"username": {"admin"}, "password": {"correct-password"}}
	rLogin1 := formRequest(http.MethodPost, "/login", goodForm)
	rLogin1.RemoteAddr = "127.0.0.1:50000"
	rLogin1.Header.Set("X-Forwarded-For", "198.51.100.77")
	rLogin1.Header.Set("X-Forwarded-Proto", "https")
	wLogin1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wLogin1, rLogin1)
	if wLogin1.Code != http.StatusSeeOther || wLogin1.Header().Get("Location") != "/" {
		t.Fatalf("login 1 failed: %d %q", wLogin1.Code, wLogin1.Header().Get("Location"))
	}
	sess1 := cookieByName(wLogin1.Result(), sessionCookieName)
	if sess1 == nil || !sess1.Secure {
		t.Fatalf("expected Secure session cookie via trusted https proxy, got %+v", sess1)
	}

	rLogin2 := formRequest(http.MethodPost, "/login", goodForm)
	rLogin2.RemoteAddr = "127.0.0.1:50001"
	rLogin2.Header.Set("X-Forwarded-For", "198.51.100.88")
	wLogin2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wLogin2, rLogin2)
	sess2 := cookieByName(wLogin2.Result(), sessionCookieName)
	if sess2 == nil || sess2.Secure {
		t.Fatalf("expected non-Secure session cookie over plain HTTP, got %+v", sess2)
	}

	// Cross-origin POST without trusted Origin/Sec-Fetch-Site must be blocked by CSRF protection
	rCSRF := httptest.NewRequest(http.MethodPost, "/settings/password", strings.NewReader("current_password=x"))
	rCSRF.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rCSRF.Header.Set("Sec-Fetch-Site", "cross-site")
	rCSRF.Header.Set("Origin", "https://evil.example")
	rCSRF.AddCookie(sess2)
	wCSRF := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wCSRF, rCSRF)
	if wCSRF.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site POST, got %d", wCSRF.Code)
	}

	// Change password using sess2: must revoke sess1 and rotate sess2.
	pwForm := url.Values{
		"current_password": {"correct-password"},
		"new_password":     {"new-strong-pass"},
		"confirm_password": {"new-strong-pass"},
	}
	rPw := formRequest(http.MethodPost, "/settings/password", pwForm)
	rPw.AddCookie(sess2)
	wPw := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wPw, rPw)
	if wPw.Code != http.StatusSeeOther {
		t.Fatalf("password change failed: %d", wPw.Code)
	}
	rotated := cookieByName(wPw.Result(), sessionCookieName)
	if rotated == nil || rotated.Value == sess2.Value {
		t.Fatalf("expected rotated session cookie on password change")
	}

	// Old sess1 & old sess2 must now be rejected (redirected to /login)
	for _, old := range []*http.Cookie{sess1, sess2} {
		rCheck := httptest.NewRequest(http.MethodGet, "/settings", nil)
		rCheck.AddCookie(old)
		wCheck := httptest.NewRecorder()
		srv.Handler().ServeHTTP(wCheck, rCheck)
		if wCheck.Code != http.StatusSeeOther || wCheck.Header().Get("Location") != "/login" {
			t.Fatalf("expected revoked session to redirect to /login, got %d %q", wCheck.Code, wCheck.Header().Get("Location"))
		}
	}

	// Rotated session works
	rOK := httptest.NewRequest(http.MethodGet, "/settings", nil)
	rOK.AddCookie(rotated)
	wOK := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wOK, rOK)
	if wOK.Code != http.StatusOK {
		t.Fatalf("expected rotated session to access /settings, got %d", wOK.Code)
	}

	_ = uid
}

func TestWebhookFailClosedReplayAndSecretCacheControl(t *testing.T) {
	srv, database, vault := newTestServer(t)

	hash, _ := crypto.HashPassword("correct-password")
	uid, _ := database.CreateInitialUser("admin", hash)
	_ = database.CreateSession(hashToken("tok-test"), uid, time.Now().Add(time.Hour))

	// Create a bare local git repo so webhook-triggered sync succeeds without network
	origin := filepath.Join(t.TempDir(), "origin")
	if err := os.MkdirAll(origin, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Repository with EMPTY webhook secret must fail closed (401)
	repo := &db.Repository{
		Name:             "infra",
		URL:              origin,
		Branch:           "main",
		AuthType:         "none",
		WebhookSecretEnc: "",
		PollIntervalSec:  0,
	}
	if _, err := database.CreateRepository(repo); err != nil {
		t.Fatal(err)
	}

	rNoSec := httptest.NewRequest(http.MethodPost, "/webhooks/git", bytes.NewBufferString(`{}`))
	wNoSec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wNoSec, rNoSec)
	if wNoSec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when webhook secret empty, got %d", wNoSec.Code)
	}

	// 2. Configure webhook secret
	whSecret := "super-webhook-secret"
	enc, err := vault.Encrypt(whSecret)
	if err != nil {
		t.Fatal(err)
	}
	repo.WebhookSecretEnc = enc
	if err := database.UpdateRepository(repo); err != nil {
		t.Fatal(err)
	}

	payload := []byte(`{"ref":"refs/heads/main"}`)
	mac := hmac.New(sha256.New, []byte(whSecret))
	mac.Write(payload)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	// Invalid signature must NOT poison delivery ID replay cache
	rBad := httptest.NewRequest(http.MethodPost, "/webhooks/git", bytes.NewReader(payload))
	rBad.Header.Set("X-Hub-Signature-256", "sha256=deadbeef")
	rBad.Header.Set("X-GitHub-Delivery", "delivery-1")
	wBad := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wBad, rBad)
	if wBad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on bad signature, got %d", wBad.Code)
	}

	// Valid signature with delivery-1 -> 202 Accepted
	rGood := httptest.NewRequest(http.MethodPost, "/webhooks/git", bytes.NewReader(payload))
	rGood.Header.Set("X-Hub-Signature-256", sig)
	rGood.Header.Set("X-GitHub-Delivery", "delivery-1")
	wGood := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wGood, rGood)
	if wGood.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on valid webhook, got %d", wGood.Code)
	}

	// Replayed delivery-1 -> 409 Conflict
	rReplay := httptest.NewRequest(http.MethodPost, "/webhooks/git", bytes.NewReader(payload))
	rReplay.Header.Set("X-Hub-Signature-256", sig)
	rReplay.Header.Set("X-GitHub-Delivery", "delivery-1")
	wReplay := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wReplay, rReplay)
	if wReplay.Code != http.StatusConflict {
		t.Fatalf("expected 409 on replayed delivery ID, got %d", wReplay.Code)
	}

	// 3. Secret endpoints set Cache-Control: no-store
	proj := &db.Project{
		RepoID:      repo.ID,
		Name:        "api",
		Slug:        "api",
		ComposePath: "docker-compose.yml",
		SyncStatus:  "synced",
	}
	pid, err := database.CreateProject(proj)
	if err != nil {
		t.Fatal(err)
	}
	secEnc, _ := vault.Encrypt("s3cr3t")
	if err := database.UpsertSecret(pid, "API_KEY", secEnc); err != nil {
		t.Fatal(err)
	}
	secs, _ := database.ListSecrets(pid)

	rRev := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/projects/%d/secrets/%d/reveal", pid, secs[0].ID), nil)
	rRev.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "tok-test"})
	wRev := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wRev, rRev)
	if wRev.Code != http.StatusOK || wRev.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("reveal secret status=%d Cache-Control=%q", wRev.Code, wRev.Header().Get("Cache-Control"))
	}

	rJSON := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/projects/%d/secrets/json", pid), nil)
	rJSON.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "tok-test"})
	wJSON := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wJSON, rJSON)
	if wJSON.Code != http.StatusOK || wJSON.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("secrets json status=%d Cache-Control=%q", wJSON.Code, wJSON.Header().Get("Cache-Control"))
	}

	// /repo HTML must not embed plaintext webhook secret; dedicated API reveals it with no-store
	rRepo := httptest.NewRequest(http.MethodGet, "/repo", nil)
	rRepo.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "tok-test"})
	wRepo := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wRepo, rRepo)
	if wRepo.Code != http.StatusOK || wRepo.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET /repo status=%d Cache-Control=%q", wRepo.Code, wRepo.Header().Get("Cache-Control"))
	}
	if strings.Contains(wRepo.Body.String(), whSecret) {
		t.Fatalf("GET /repo HTML must not contain plaintext webhook secret")
	}

	rWH := httptest.NewRequest(http.MethodGet, "/api/repo/webhook-secret", nil)
	rWH.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "tok-test"})
	wWH := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wWH, rWH)
	if wWH.Code != http.StatusOK || wWH.Header().Get("Cache-Control") != "no-store" || !strings.Contains(wWH.Body.String(), whSecret) {
		t.Fatalf("webhook-secret api status=%d cc=%q body=%s", wWH.Code, wWH.Header().Get("Cache-Control"), wWH.Body.String())
	}

	// Unix socket proxy requests ("@") are trusted for HTTPS/client IP detection (rightmost XFF wins).
	unixReq := httptest.NewRequest(http.MethodGet, "/", nil)
	unixReq.RemoteAddr = "@"
	unixReq.Header.Set("X-Forwarded-Proto", "https")
	unixReq.Header.Set("X-Forwarded-For", "198.51.100.99, 203.0.113.42")
	if !srv.isHTTPS(unixReq) || srv.clientIP(unixReq) != "203.0.113.42" {
		t.Fatalf("expected Unix socket proxy headers to be trusted with rightmost XFF, https=%v ip=%s", srv.isHTTPS(unixReq), srv.clientIP(unixReq))
	}
}
