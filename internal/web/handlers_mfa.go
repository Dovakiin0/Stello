package web

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/pquerna/otp/totp"
	qrcode "github.com/skip2/go-qrcode"

	"github.com/Dovakiin0/Stello/v2/internal/crypto"
	"github.com/Dovakiin0/Stello/v2/internal/db"
)

const (
	pending2FACookieName     = "stello_2fa_pending"
	webauthnCookieName       = "stello_webauthn_ceremony"
	mfaChallengeTTL          = 5 * time.Minute
	totpSetupTTL             = 10 * time.Minute
	recoveryCodeCount        = 8
	recoveryAlphabet         = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	maxMFAChallengeEntries   = 512
)

type pending2FAEntry struct {
	userID    int64
	expiresAt time.Time
}

type totpSetupEntry struct {
	userID    int64
	secret    string
	expiresAt time.Time
}

type webauthnEntry struct {
	userID    int64 // 0 for discoverable login
	session   *webauthn.SessionData
	expiresAt time.Time
}

type mfaChallengeStore struct {
	mu         sync.Mutex
	pending2FA map[string]pending2FAEntry
	totpSetup  map[string]totpSetupEntry
	webauthn   map[string]webauthnEntry
}

func newMFAChallengeStore() *mfaChallengeStore {
	return &mfaChallengeStore{
		pending2FA: make(map[string]pending2FAEntry),
		totpSetup:  make(map[string]totpSetupEntry),
		webauthn:   make(map[string]webauthnEntry),
	}
}

func randomHexToken(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (m *mfaChallengeStore) pruneLocked(now time.Time) {
	for k, v := range m.pending2FA {
		if now.After(v.expiresAt) {
			delete(m.pending2FA, k)
		}
	}
	for k, v := range m.totpSetup {
		if now.After(v.expiresAt) {
			delete(m.totpSetup, k)
		}
	}
	for k, v := range m.webauthn {
		if now.After(v.expiresAt) {
			delete(m.webauthn, k)
		}
	}
}

func (m *mfaChallengeStore) putPending2FA(userID int64) (string, error) {
	tok, err := randomHexToken(32)
	if err != nil {
		return "", err
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	if len(m.pending2FA) >= maxMFAChallengeEntries {
		return "", errors.New("too many pending 2FA challenges")
	}
	m.pending2FA[tok] = pending2FAEntry{userID: userID, expiresAt: now.Add(mfaChallengeTTL)}
	return tok, nil
}

func (m *mfaChallengeStore) peekPending2FA(tok string) (int64, bool) {
	if tok == "" {
		return 0, false
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.pending2FA[tok]
	if !ok || now.After(e.expiresAt) {
		delete(m.pending2FA, tok)
		return 0, false
	}
	return e.userID, true
}

func (m *mfaChallengeStore) popPending2FA(tok string) (int64, bool) {
	if tok == "" {
		return 0, false
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.pending2FA[tok]
	delete(m.pending2FA, tok)
	if !ok || now.After(e.expiresAt) {
		return 0, false
	}
	return e.userID, true
}

func (m *mfaChallengeStore) putTOTPSetup(userID int64, secret string) (string, error) {
	tok, err := randomHexToken(24)
	if err != nil {
		return "", err
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	if len(m.totpSetup) >= maxMFAChallengeEntries {
		return "", errors.New("too many pending TOTP setups")
	}
	m.totpSetup[tok] = totpSetupEntry{userID: userID, secret: secret, expiresAt: now.Add(totpSetupTTL)}
	return tok, nil
}

func (m *mfaChallengeStore) popTOTPSetup(tok string, userID int64) (string, bool) {
	if tok == "" {
		return "", false
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.totpSetup[tok]
	if !ok || now.After(e.expiresAt) || e.userID != userID {
		if ok && now.After(e.expiresAt) {
			delete(m.totpSetup, tok)
		}
		return "", false
	}
	delete(m.totpSetup, tok)
	return e.secret, true
}

func (m *mfaChallengeStore) putWebAuthn(userID int64, session *webauthn.SessionData) (string, error) {
	tok, err := randomHexToken(32)
	if err != nil {
		return "", err
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	if len(m.webauthn) >= maxMFAChallengeEntries {
		return "", errors.New("too many pending webauthn ceremonies")
	}
	m.webauthn[tok] = webauthnEntry{userID: userID, session: session, expiresAt: now.Add(mfaChallengeTTL)}
	return tok, nil
}

func (m *mfaChallengeStore) popWebAuthn(tok string) (webauthnEntry, bool) {
	if tok == "" {
		return webauthnEntry{}, false
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.webauthn[tok]
	delete(m.webauthn, tok)
	if !ok || now.After(e.expiresAt) || e.session == nil {
		return webauthnEntry{}, false
	}
	return e, true
}

func (s *Server) startPending2FA(w http.ResponseWriter, r *http.Request, userID int64) error {
	tok, err := s.mfaStore.putPending2FA(userID)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     pending2FACookieName,
		Value:    tok,
		Path:     "/",
		MaxAge:   int(mfaChallengeTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.isHTTPS(r),
	})
	return nil
}

func (s *Server) clearPending2FACookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     pending2FACookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.isHTTPS(r),
	})
}

func (s *Server) handleLogin2FAPage(w http.ResponseWriter, r *http.Request) {
	if s.currentUser(r) != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	c, err := r.Cookie(pending2FACookieName)
	if err != nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if _, ok := s.mfaStore.peekPending2FA(c.Value); !ok {
		s.clearPending2FACookie(w, r)
		s.redirectWithFlash(w, r, "/login", "err", "Your sign-in session expired. Please sign in again.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, "auth.html", map[string]any{
		"Title": "Two-Factor Verification — Stello",
		"Mode":  "2fa",
	})
}

func (s *Server) handleLogin2FASubmit(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if allowed, retryAfter := s.loginLimiter.Allow("2fa:" + ip); !allowed {
		secs := int(math.Ceil(retryAfter.Seconds()))
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		s.renderStatus(w, r, http.StatusTooManyRequests, "auth.html", map[string]any{
			"Title": "Two-Factor Verification — Stello",
			"Mode":  "2fa",
			"Flash": &Flash{Kind: "err", Text: "Too many 2FA attempts. Please wait a few minutes and try again."},
		})
		return
	}

	c, err := r.Cookie(pending2FACookieName)
	if err != nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	userID, ok := s.mfaStore.peekPending2FA(c.Value)
	if !ok {
		s.clearPending2FACookie(w, r)
		s.redirectWithFlash(w, r, "/login", "err", "Your sign-in session expired. Please sign in again.")
		return
	}
	user, err := s.db.GetUserByID(userID)
	if err != nil || !user.TOTPEnabled {
		s.mfaStore.popPending2FA(c.Value)
		s.clearPending2FACookie(w, r)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}

	code := strings.TrimSpace(r.FormValue("code"))
	valid, usedRecovery, err := s.verifyUser2FACode(user, code)
	if err != nil || !valid {
		log.Printf("audit: 2FA verification failed for user %q from %s", user.Username, ip)
		s.redirectWithFlash(w, r, "/login/2fa", "err", "Invalid authentication or recovery code.")
		return
	}

	s.mfaStore.popPending2FA(c.Value)
	s.clearPending2FACookie(w, r)
	s.loginLimiter.Reset("2fa:" + ip)
	if usedRecovery {
		log.Printf("audit: login succeeded with recovery code for user %q from %s", user.Username, ip)
	} else {
		log.Printf("audit: login succeeded with 2FA for user %q from %s", user.Username, ip)
	}
	if err := s.issueSessionCookie(w, r, user.ID); err != nil {
		s.redirectWithFlash(w, r, "/login", "err", "Could not create session.")
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) verifyUser2FACode(user *db.User, rawCode string) (valid bool, usedRecovery bool, err error) {
	if rawCode == "" || user == nil || !user.TOTPEnabled {
		return false, false, nil
	}
	secret, err := s.vault.Decrypt(user.TOTPSecretEnc)
	if err != nil {
		return false, false, err
	}
	cleanTOTP := strings.ReplaceAll(strings.TrimSpace(rawCode), " ", "")
	if len(cleanTOTP) == 6 && totp.Validate(cleanTOTP, secret) {
		return true, false, nil
	}
	normRec := normalizeRecoveryCode(rawCode)
	if len(normRec) == 8 {
		consumed, cerr := s.db.ConsumeRecoveryCode(user.ID, hashToken(normRec))
		if cerr != nil {
			return false, false, cerr
		}
		if consumed {
			return true, true, nil
		}
	}
	return false, false, nil
}

func normalizeRecoveryCode(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, " ", "")
	return s
}

func generateRecoveryCodes() (plain []string, hashes []string, err error) {
	plain = make([]string, recoveryCodeCount)
	hashes = make([]string, recoveryCodeCount)
	buf := make([]byte, 8)
	for i := 0; i < recoveryCodeCount; i++ {
		if _, err := io.ReadFull(rand.Reader, buf); err != nil {
			return nil, nil, err
		}
		var raw [8]byte
		for j := 0; j < 8; j++ {
			raw[j] = recoveryAlphabet[int(buf[j])%len(recoveryAlphabet)]
		}
		norm := string(raw[:])
		plain[i] = norm[:4] + "-" + norm[4:]
		hashes[i] = hashToken(norm)
	}
	return plain, hashes, nil
}

func (s *Server) handleTOTPSetupBegin(w http.ResponseWriter, r *http.Request) {
	user := s.currentUser(r)
	if user.TOTPEnabled {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "2FA is already enabled."})
		return
	}
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      "Stello",
		AccountName: user.Username,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Failed to generate TOTP secret."})
		return
	}
	png, err := qrcode.Encode(key.URL(), qrcode.Medium, 220)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Failed to generate QR code."})
		return
	}
	setupTok, err := s.mfaStore.putTOTPSetup(user.ID, key.Secret())
	if err != nil {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many pending setups. Try again shortly."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"setup_token": setupTok,
		"secret":      key.Secret(),
		"qr_data_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
	})
}

func (s *Server) handleTOTPSetupConfirm(w http.ResponseWriter, r *http.Request) {
	user := s.currentUser(r)
	var req struct {
		SetupToken string `json:"setup_token"`
		Code       string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid request body."})
		return
	}
	secret, ok := s.mfaStore.popTOTPSetup(strings.TrimSpace(req.SetupToken), user.ID)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Setup expired. Please generate a new QR code."})
		return
	}
	code := strings.ReplaceAll(strings.TrimSpace(req.Code), " ", "")
	if !totp.Validate(code, secret) {
		// Re-store so user can retry without regenerating QR if they mistyped.
		newTok, err := s.mfaStore.putTOTPSetup(user.ID, secret)
		resp := map[string]string{"error": "Invalid 6-digit code. Check your authenticator app and try again."}
		if err == nil {
			resp["setup_token"] = newTok
		}
		writeJSON(w, http.StatusBadRequest, resp)
		return
	}
	enc, err := s.vault.Encrypt(secret)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Failed to encrypt TOTP secret."})
		return
	}
	plainCodes, hashes, err := generateRecoveryCodes()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Failed to generate recovery codes."})
		return
	}
	if err := s.db.SetUserTOTP(user.ID, enc, true); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Failed to enable 2FA."})
		return
	}
	if err := s.db.ReplaceRecoveryCodes(user.ID, hashes); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Failed to save recovery codes."})
		return
	}
	log.Printf("audit: 2FA enabled for user %q from %s", user.Username, s.clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"recovery_codes": plainCodes,
	})
}

func (s *Server) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	user := s.currentUser(r)
	curPass := r.FormValue("current_password")
	code := strings.TrimSpace(r.FormValue("code"))
	if len(curPass) > maxPasswordBytes {
		s.redirectWithFlash(w, r, "/settings", "err", "Current password is incorrect.")
		return
	}
	release, ok := s.acquireAuthSlot(r.Context())
	if !ok {
		s.redirectWithFlash(w, r, "/settings", "err", "Server busy. Please try again.")
		return
	}
	validPass := crypto.VerifyPassword(curPass, user.PasswordHash)
	release()
	if !validPass {
		s.redirectWithFlash(w, r, "/settings", "err", "Current password is incorrect.")
		return
	}
	validCode, _, err := s.verifyUser2FACode(user, code)
	if err != nil || !validCode {
		s.redirectWithFlash(w, r, "/settings", "err", "Invalid 2FA or recovery code.")
		return
	}
	if err := s.db.SetUserTOTP(user.ID, "", false); err != nil {
		s.redirectWithFlash(w, r, "/settings", "err", "Failed to disable 2FA.")
		return
	}
	_ = s.db.DeleteRecoveryCodes(user.ID)
	log.Printf("audit: 2FA disabled for user %q from %s", user.Username, s.clientIP(r))
	s.redirectWithFlash(w, r, "/settings", "ok", "Two-factor authentication disabled.")
}

func (s *Server) handleTOTPRegenRecovery(w http.ResponseWriter, r *http.Request) {
	user := s.currentUser(r)
	if !user.TOTPEnabled {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "2FA is not enabled."})
		return
	}
	var req struct {
		CurrentPassword string `json:"current_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid request body."})
		return
	}
	if len(req.CurrentPassword) > maxPasswordBytes {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Current password is incorrect."})
		return
	}
	release, ok := s.acquireAuthSlot(r.Context())
	if !ok {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Server busy. Try again."})
		return
	}
	valid := crypto.VerifyPassword(req.CurrentPassword, user.PasswordHash)
	release()
	if !valid {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Current password is incorrect."})
		return
	}
	plainCodes, hashes, err := generateRecoveryCodes()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Failed to generate recovery codes."})
		return
	}
	if err := s.db.ReplaceRecoveryCodes(user.ID, hashes); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Failed to save recovery codes."})
		return
	}
	log.Printf("audit: recovery codes regenerated for user %q from %s", user.Username, s.clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"recovery_codes": plainCodes,
	})
}

// --- WebAuthn / Passkeys ---

type webauthnUser struct {
	user  *db.User
	creds []webauthn.Credential
}

func userIDBytes(id int64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, uint64(id))
	return b
}

func parseUserIDBytes(b []byte) (int64, bool) {
	if len(b) != 8 {
		return 0, false
	}
	return int64(binary.BigEndian.Uint64(b)), true
}

func (u *webauthnUser) WebAuthnID() []byte                         { return userIDBytes(u.user.ID) }
func (u *webauthnUser) WebAuthnName() string                       { return u.user.Username }
func (u *webauthnUser) WebAuthnDisplayName() string                { return u.user.Username }
func (u *webauthnUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

func (s *Server) loadWebAuthnUser(user *db.User) (*webauthnUser, error) {
	pks, err := s.db.ListPasskeysByUser(user.ID)
	if err != nil {
		return nil, err
	}
	creds := make([]webauthn.Credential, 0, len(pks))
	for _, pk := range pks {
		var transports []protocol.AuthenticatorTransport
		if pk.Transports != "" {
			for _, t := range strings.Split(pk.Transports, ",") {
				t = strings.TrimSpace(t)
				if t != "" {
					transports = append(transports, protocol.AuthenticatorTransport(t))
				}
			}
		}
		creds = append(creds, webauthn.Credential{
			ID:              pk.CredentialID,
			PublicKey:       pk.PublicKey,
			AttestationType: pk.AttestationType,
			Transport:       transports,
			Flags: webauthn.CredentialFlags{
				BackupEligible: pk.BackupEligible,
				BackupState:    pk.BackupState,
			},
			Authenticator: webauthn.Authenticator{
				AAGUID:    pk.AAGUID,
				SignCount: pk.SignCount,
			},
		})
	}
	return &webauthnUser{user: user, creds: creds}, nil
}

func (s *Server) newWebAuthn(r *http.Request) (*webauthn.WebAuthn, error) {
	origin := ""
	if s.cfg.BaseURL != "" {
		origin = strings.TrimRight(s.cfg.BaseURL, "/")
	} else {
		scheme := "http"
		if s.isHTTPS(r) {
			scheme = "https"
		}
		origin = scheme + "://" + r.Host
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return nil, errors.New("invalid origin for WebAuthn")
	}
	rpID := u.Hostname()
	if rpID == "" {
		host, _, splitErr := net.SplitHostPort(u.Host)
		if splitErr == nil {
			rpID = host
		} else {
			rpID = u.Host
		}
	}
	return webauthn.New(&webauthn.Config{
		RPDisplayName: "Stello",
		RPID:          rpID,
		RPOrigins:     []string{origin},
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:      protocol.ResidentKeyRequirementPreferred,
			UserVerification: protocol.VerificationPreferred,
		},
	})
}

func (s *Server) setWebAuthnCookie(w http.ResponseWriter, r *http.Request, tok string) {
	http.SetCookie(w, &http.Cookie{
		Name:     webauthnCookieName,
		Value:    tok,
		Path:     "/",
		MaxAge:   int(mfaChallengeTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.isHTTPS(r),
	})
}

func (s *Server) clearWebAuthnCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     webauthnCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.isHTTPS(r),
	})
}

func (s *Server) handlePasskeyRegisterBegin(w http.ResponseWriter, r *http.Request) {
	user := s.currentUser(r)
	wa, err := s.newWebAuthn(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	waUser, err := s.loadWebAuthnUser(user)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Failed to load passkeys."})
		return
	}
	exclusions := make([]protocol.CredentialDescriptor, 0, len(waUser.creds))
	for _, c := range waUser.creds {
		exclusions = append(exclusions, c.Descriptor())
	}
	options, session, err := wa.BeginRegistration(waUser, webauthn.WithExclusions(exclusions))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Failed to start passkey registration."})
		return
	}
	tok, err := s.mfaStore.putWebAuthn(user.ID, session)
	if err != nil {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many pending passkey ceremonies."})
		return
	}
	s.setWebAuthnCookie(w, r, tok)
	writeJSON(w, http.StatusOK, options)
}

func (s *Server) handlePasskeyRegisterFinish(w http.ResponseWriter, r *http.Request) {
	user := s.currentUser(r)
	c, err := r.Cookie(webauthnCookieName)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Missing passkey ceremony session."})
		return
	}
	entry, ok := s.mfaStore.popWebAuthn(c.Value)
	s.clearWebAuthnCookie(w, r)
	if !ok || entry.userID != user.ID {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Passkey registration session expired."})
		return
	}
	wa, err := s.newWebAuthn(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	waUser, err := s.loadWebAuthnUser(user)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Failed to load user."})
		return
	}
	cred, err := wa.FinishRegistration(waUser, *entry.session, r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Passkey verification failed: " + err.Error()})
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		name = "Passkey"
	}
	if len(name) > 64 {
		name = name[:64]
	}
	transports := make([]string, 0, len(cred.Transport))
	for _, t := range cred.Transport {
		transports = append(transports, string(t))
	}
	id, err := s.db.CreatePasskey(&db.Passkey{
		UserID:          user.ID,
		Name:            name,
		CredentialID:    cred.ID,
		PublicKey:       cred.PublicKey,
		AttestationType: cred.AttestationType,
		AAGUID:          cred.Authenticator.AAGUID,
		SignCount:       cred.Authenticator.SignCount,
		Transports:      strings.Join(transports, ","),
		BackupEligible:  cred.Flags.BackupEligible,
		BackupState:     cred.Flags.BackupState,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Failed to save passkey."})
		return
	}
	log.Printf("audit: passkey %q registered for user %q from %s", name, user.Username, s.clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "name": name})
}

func (s *Server) handlePasskeyDelete(w http.ResponseWriter, r *http.Request) {
	user := s.currentUser(r)
	id, err := parseID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.db.DeletePasskey(user.ID, id); err != nil {
		s.redirectWithFlash(w, r, "/settings", "err", "Failed to remove passkey.")
		return
	}
	log.Printf("audit: passkey %d deleted for user %q from %s", id, user.Username, s.clientIP(r))
	s.redirectWithFlash(w, r, "/settings", "ok", "Passkey removed.")
}

func (s *Server) handlePasskeyLoginBegin(w http.ResponseWriter, r *http.Request) {
	wa, err := s.newWebAuthn(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	options, session, err := wa.BeginDiscoverableLogin()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Failed to start passkey sign-in."})
		return
	}
	tok, err := s.mfaStore.putWebAuthn(0, session)
	if err != nil {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many pending passkey sign-ins."})
		return
	}
	s.setWebAuthnCookie(w, r, tok)
	writeJSON(w, http.StatusOK, options)
}

func (s *Server) handlePasskeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if allowed, retryAfter := s.loginLimiter.Allow(ip); !allowed {
		secs := int(math.Ceil(retryAfter.Seconds()))
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many login attempts. Please wait and try again."})
		return
	}

	c, err := r.Cookie(webauthnCookieName)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Missing passkey ceremony session."})
		return
	}
	entry, ok := s.mfaStore.popWebAuthn(c.Value)
	s.clearWebAuthnCookie(w, r)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Passkey sign-in session expired."})
		return
	}
	wa, err := s.newWebAuthn(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	var loggedInUser *db.User
	cred, err := wa.FinishDiscoverableLogin(func(rawID, userHandle []byte) (webauthn.User, error) {
		uid, ok := parseUserIDBytes(userHandle)
		if !ok {
			pk, err := s.db.GetPasskeyByCredentialID(rawID)
			if err != nil {
				return nil, err
			}
			uid = pk.UserID
		}
		u, err := s.db.GetUserByID(uid)
		if err != nil {
			return nil, err
		}
		loggedInUser = u
		return s.loadWebAuthnUser(u)
	}, *entry.session, r)
	if err != nil || loggedInUser == nil {
		log.Printf("audit: passkey login failed from %s: %v", ip, err)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Passkey sign-in failed."})
		return
	}

	_ = s.db.UpdatePasskeyUsage(cred.ID, cred.Authenticator.SignCount, cred.Flags.BackupEligible, cred.Flags.BackupState)
	s.loginLimiter.Reset(ip)
	log.Printf("audit: passkey login succeeded for user %q from %s", loggedInUser.Username, ip)
	if err := s.issueSessionCookie(w, r, loggedInUser.ID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Could not create session."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "redirect": "/"})
}
