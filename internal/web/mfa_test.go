package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/Dovakiin0/Stello/v2/internal/crypto"
	"github.com/Dovakiin0/Stello/v2/internal/db"
)

func TestTOTPSetupLoginRecoveryAndDisable(t *testing.T) {
	srv, database, _ := newTestServer(t)

	hash, err := crypto.HashPassword("correct-password")
	if err != nil {
		t.Fatal(err)
	}
	uid, err := database.CreateInitialUser("admin", hash)
	if err != nil {
		t.Fatal(err)
	}

	// Sign in with password first (2FA not yet enabled).
	rLogin := formRequest(http.MethodPost, "/login", url.Values{
		"username": {"admin"},
		"password": {"correct-password"},
	})
	rLogin.RemoteAddr = "127.0.0.1:50000"
	wLogin := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wLogin, rLogin)
	sessCookie := cookieByName(wLogin.Result(), sessionCookieName)
	if sessCookie == nil {
		t.Fatalf("expected session cookie on initial login")
	}

	// 1. Begin 2FA setup.
	rBegin := httptest.NewRequest(http.MethodPost, "/settings/2fa/begin", nil)
	rBegin.Header.Set("Sec-Fetch-Site", "same-origin")
	rBegin.AddCookie(sessCookie)
	wBegin := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wBegin, rBegin)
	if wBegin.Code != http.StatusOK {
		t.Fatalf("2fa begin status = %d, body = %s", wBegin.Code, wBegin.Body.String())
	}
	var beginResp struct {
		SetupToken string `json:"setup_token"`
		Secret     string `json:"secret"`
		QRDataURL  string `json:"qr_data_url"`
	}
	if err := json.Unmarshal(wBegin.Body.Bytes(), &beginResp); err != nil {
		t.Fatal(err)
	}
	if beginResp.SetupToken == "" || beginResp.Secret == "" || !strings.HasPrefix(beginResp.QRDataURL, "data:image/png;base64,") {
		t.Fatalf("unexpected 2fa begin response: %+v", beginResp)
	}

	// 2. Confirm with bad code -> 400 and keeps setup alive with returned setup_token.
	badBody, _ := json.Marshal(map[string]string{"setup_token": beginResp.SetupToken, "code": "000000"})
	rBadConf := httptest.NewRequest(http.MethodPost, "/settings/2fa/confirm", bytes.NewReader(badBody))
	rBadConf.Header.Set("Sec-Fetch-Site", "same-origin")
	rBadConf.Header.Set("Content-Type", "application/json")
	rBadConf.AddCookie(sessCookie)
	wBadConf := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wBadConf, rBadConf)
	if wBadConf.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad totp confirm, got %d", wBadConf.Code)
	}
	var badResp struct {
		SetupToken string `json:"setup_token"`
	}
	_ = json.Unmarshal(wBadConf.Body.Bytes(), &badResp)
	if badResp.SetupToken == "" {
		t.Fatalf("expected retry setup_token after bad confirm")
	}

	// 3. Confirm with valid TOTP code -> 200 + 8 recovery codes.
	validCode, err := totp.GenerateCode(beginResp.Secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	goodBody, _ := json.Marshal(map[string]string{"setup_token": badResp.SetupToken, "code": validCode})
	rGoodConf := httptest.NewRequest(http.MethodPost, "/settings/2fa/confirm", bytes.NewReader(goodBody))
	rGoodConf.Header.Set("Sec-Fetch-Site", "same-origin")
	rGoodConf.Header.Set("Content-Type", "application/json")
	rGoodConf.AddCookie(sessCookie)
	wGoodConf := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wGoodConf, rGoodConf)
	if wGoodConf.Code != http.StatusOK {
		t.Fatalf("2fa confirm status = %d, body = %s", wGoodConf.Code, wGoodConf.Body.String())
	}
	var confResp struct {
		OK            bool     `json:"ok"`
		RecoveryCodes []string `json:"recovery_codes"`
	}
	if err := json.Unmarshal(wGoodConf.Body.Bytes(), &confResp); err != nil {
		t.Fatal(err)
	}
	if !confResp.OK || len(confResp.RecoveryCodes) != recoveryCodeCount {
		t.Fatalf("unexpected confirm response: %+v", confResp)
	}

	// 4. Password login now stops at /login/2fa and does NOT issue session cookie yet.
	rLogin2 := formRequest(http.MethodPost, "/login", url.Values{
		"username": {"admin"},
		"password": {"correct-password"},
	})
	rLogin2.RemoteAddr = "127.0.0.1:50001"
	wLogin2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wLogin2, rLogin2)
	if wLogin2.Code != http.StatusSeeOther || wLogin2.Header().Get("Location") != "/login/2fa" {
		t.Fatalf("expected redirect to /login/2fa, got %d %q", wLogin2.Code, wLogin2.Header().Get("Location"))
	}
	if cookieByName(wLogin2.Result(), sessionCookieName) != nil {
		t.Fatalf("must not issue full session cookie before 2FA")
	}
	pendingCookie := cookieByName(wLogin2.Result(), pending2FACookieName)
	if pendingCookie == nil {
		t.Fatalf("expected pending 2FA cookie")
	}

	// 5. Complete login with recovery code (single-use).
	recCode := confResp.RecoveryCodes[0]
	r2FA := formRequest(http.MethodPost, "/login/2fa", url.Values{"code": {recCode}})
	r2FA.RemoteAddr = "127.0.0.1:50001"
	r2FA.AddCookie(pendingCookie)
	w2FA := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w2FA, r2FA)
	if w2FA.Code != http.StatusSeeOther || w2FA.Header().Get("Location") != "/" {
		t.Fatalf("expected 2FA recovery login to succeed, got %d %q", w2FA.Code, w2FA.Header().Get("Location"))
	}
	sessAfter2FA := cookieByName(w2FA.Result(), sessionCookieName)
	if sessAfter2FA == nil {
		t.Fatalf("expected session cookie after 2FA")
	}

	// Reusing the same recovery code must fail.
	rLogin3 := formRequest(http.MethodPost, "/login", url.Values{
		"username": {"admin"},
		"password": {"correct-password"},
	})
	rLogin3.RemoteAddr = "127.0.0.1:50002"
	wLogin3 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wLogin3, rLogin3)
	pendingCookie3 := cookieByName(wLogin3.Result(), pending2FACookieName)
	rReuse := formRequest(http.MethodPost, "/login/2fa", url.Values{"code": {recCode}})
	rReuse.RemoteAddr = "127.0.0.1:50002"
	rReuse.AddCookie(pendingCookie3)
	wReuse := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wReuse, rReuse)
	if wReuse.Code != http.StatusSeeOther || wReuse.Header().Get("Location") != "/login/2fa" {
		t.Fatalf("expected reused recovery code to fail, got %d %q", wReuse.Code, wReuse.Header().Get("Location"))
	}

	// 6. Disable 2FA using password + second recovery code.
	rDisable := formRequest(http.MethodPost, "/settings/2fa/disable", url.Values{
		"current_password": {"correct-password"},
		"code":             {confResp.RecoveryCodes[1]},
	})
	rDisable.AddCookie(sessAfter2FA)
	wDisable := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wDisable, rDisable)
	if wDisable.Code != http.StatusSeeOther || wDisable.Header().Get("Location") != "/settings" {
		t.Fatalf("disable 2FA failed: %d %q", wDisable.Code, wDisable.Header().Get("Location"))
	}
	u, err := database.GetUserByID(uid)
	if err != nil || u.TOTPEnabled {
		t.Fatalf("expected TOTPEnabled=false after disable, err=%v", err)
	}
}

func TestPasskeyBeginAndDeleteEndpoints(t *testing.T) {
	srv, database, _ := newTestServer(t)

	hash, err := crypto.HashPassword("correct-password")
	if err != nil {
		t.Fatal(err)
	}
	uid, err := database.CreateInitialUser("admin", hash)
	if err != nil {
		t.Fatal(err)
	}

	rLogin := formRequest(http.MethodPost, "/login", url.Values{
		"username": {"admin"},
		"password": {"correct-password"},
	})
	wLogin := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wLogin, rLogin)
	sessCookie := cookieByName(wLogin.Result(), sessionCookieName)
	if sessCookie == nil {
		t.Fatalf("expected session cookie")
	}

	// Registration begin (authenticated, HTTPS host).
	rRegBegin := httptest.NewRequest(http.MethodPost, "https://stello.example.com/settings/passkeys/begin", nil)
	rRegBegin.Header.Set("Sec-Fetch-Site", "same-origin")
	rRegBegin.AddCookie(sessCookie)
	wRegBegin := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wRegBegin, rRegBegin)
	if wRegBegin.Code != http.StatusOK {
		t.Fatalf("passkey reg begin status = %d, body = %s", wRegBegin.Code, wRegBegin.Body.String())
	}
	if cookieByName(wRegBegin.Result(), webauthnCookieName) == nil {
		t.Fatalf("expected webauthn ceremony cookie on reg begin")
	}

	// Discoverable login begin (public).
	rLogBegin := httptest.NewRequest(http.MethodPost, "https://stello.example.com/login/passkey/begin", nil)
	rLogBegin.Header.Set("Sec-Fetch-Site", "same-origin")
	wLogBegin := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wLogBegin, rLogBegin)
	if wLogBegin.Code != http.StatusOK {
		t.Fatalf("passkey login begin status = %d, body = %s", wLogBegin.Code, wLogBegin.Body.String())
	}
	if cookieByName(wLogBegin.Result(), webauthnCookieName) == nil {
		t.Fatalf("expected webauthn ceremony cookie on login begin")
	}

	// Persist and delete passkey via DB + handler.
	pkID, err := database.CreatePasskey(&db.Passkey{
		UserID:       uid,
		Name:         "Test Key",
		CredentialID: []byte("cred-123"),
		PublicKey:    []byte("pk-123"),
	})
	if err != nil {
		t.Fatal(err)
	}
	rDel := formRequest(http.MethodPost, "/settings/passkeys/"+strconv.FormatInt(pkID, 10)+"/delete", url.Values{})
	rDel.AddCookie(sessCookie)
	wDel := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wDel, rDel)
	if wDel.Code != http.StatusSeeOther || wDel.Header().Get("Location") != "/settings" {
		t.Fatalf("delete passkey failed: %d %q", wDel.Code, wDel.Header().Get("Location"))
	}
	pks, err := database.ListPasskeysByUser(uid)
	if err != nil || len(pks) != 0 {
		t.Fatalf("expected 0 passkeys after delete, got %d (err=%v)", len(pks), err)
	}
}
