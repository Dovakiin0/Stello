package web

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Dovakiin0/Stello/v2/internal/db"
)

type repoView struct {
	db.Repository
	WebhookURL string
}

func (s *Server) handleRepoPage(w http.ResponseWriter, r *http.Request) {
	repo, err := s.db.GetPrimaryRepository()
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	var view *repoView
	if repo != nil {
		view = &repoView{
			Repository: *repo,
			WebhookURL: s.webhookBaseURL(r) + "/webhooks/git",
		}
	}

	s.render(w, r, "repos.html", s.withShellData(r, "repo", "Infra repository — Stello", map[string]any{
		"Repo": view,
	}))
}

func (s *Server) handleRepoWebhookSecret(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	repo, err := s.db.GetPrimaryRepository()
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no repository configured"})
		return
	}
	whSec, err := s.vault.Decrypt(repo.WebhookSecretEnc)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "decrypt failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"secret": whSec})
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = io.ReadFull(rand.Reader, b)
	return hex.EncodeToString(b)
}

func (s *Server) handleSaveRepo(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	url := strings.TrimSpace(r.FormValue("url"))
	branch := strings.TrimSpace(r.FormValue("branch"))
	if branch == "" {
		branch = "main"
	}
	authType := strings.TrimSpace(r.FormValue("auth_type"))
	if authType == "" {
		authType = "none"
	}
	authSecret := r.FormValue("auth_secret")
	whSecret := strings.TrimSpace(r.FormValue("webhook_secret"))
	pollSec, _ := strconv.Atoi(r.FormValue("poll_interval_sec"))
	switch strings.TrimSpace(r.FormValue("sync_mode")) {
	case "webhook":
		pollSec = 0
	case "polling":
		if pollSec <= 0 {
			pollSec = 60
		}
	default:
		if pollSec < 0 {
			pollSec = 0
		}
	}
	if name == "" || url == "" {
		s.redirectWithFlash(w, r, "/repo", "err", "Repository name and URL are required.")
		return
	}

	existing, err := s.db.GetPrimaryRepository()
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.redirectWithFlash(w, r, "/repo", "err", err.Error())
		return
	}

	if existing == nil {
		if whSecret == "" {
			whSecret = randomHex(20)
		}
		authEnc, err := s.vault.Encrypt(authSecret)
		if err != nil {
			s.redirectWithFlash(w, r, "/repo", "err", "Failed to encrypt credentials.")
			return
		}
		whEnc, err := s.vault.Encrypt(whSecret)
		if err != nil {
			s.redirectWithFlash(w, r, "/repo", "err", "Failed to encrypt webhook secret.")
			return
		}

		repo := &db.Repository{
			Name:             name,
			URL:              url,
			Branch:           branch,
			AuthType:         authType,
			AuthSecretEnc:    authEnc,
			WebhookSecretEnc: whEnc,
			PollIntervalSec:  pollSec,
		}
		id, err := s.db.CreateRepository(repo)
		if err != nil {
			s.redirectWithFlash(w, r, "/repo", "err", "Failed to save repository: "+err.Error())
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		res, err := s.reconciler.SyncRepository(ctx, id, "manual", true)
		if err != nil {
			s.redirectWithFlash(w, r, "/repo", "err", "Repository saved, but initial clone failed: "+err.Error())
			return
		}
		if res.Discovered > 0 {
			s.redirectWithFlash(w, r, "/?onboard=1", "ok", fmt.Sprintf("Infra repository connected — auto-created %d application(s). Add any required secrets next.", res.Discovered))
			return
		}
		s.redirectWithFlash(w, r, "/repo", "ok", "Infra repository connected (no compose files detected yet).")
		return
	}

	// Update existing singleton infra repo.
	authEnc := existing.AuthSecretEnc
	if authType == "none" {
		authEnc = ""
	} else if strings.TrimSpace(authSecret) != "" {
		authEnc, err = s.vault.Encrypt(authSecret)
		if err != nil {
			s.redirectWithFlash(w, r, "/repo", "err", "Failed to encrypt credentials.")
			return
		}
	}

	whEnc := existing.WebhookSecretEnc
	if whSecret != "" {
		whEnc, err = s.vault.Encrypt(whSecret)
		if err != nil {
			s.redirectWithFlash(w, r, "/repo", "err", "Failed to encrypt webhook secret.")
			return
		}
	}

	urlOrBranchChanged := existing.URL != url || existing.Branch != branch
	existing.Name = name
	existing.URL = url
	existing.Branch = branch
	existing.AuthType = authType
	existing.AuthSecretEnc = authEnc
	existing.WebhookSecretEnc = whEnc
	existing.PollIntervalSec = pollSec

	if err := s.db.UpdateRepository(existing); err != nil {
		s.redirectWithFlash(w, r, "/repo", "err", "Failed to update repository: "+err.Error())
		return
	}
	if urlOrBranchChanged {
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		if _, err := s.reconciler.SyncRepository(ctx, existing.ID, "manual", true); err != nil {
			s.redirectWithFlash(w, r, "/repo", "err", "Settings saved, but sync failed: "+err.Error())
			return
		}
	}
	s.redirectWithFlash(w, r, "/repo", "ok", "Infra repository updated.")
}

func (s *Server) handleRepoSyncMode(w http.ResponseWriter, r *http.Request) {
	repo, err := s.db.GetPrimaryRepository()
	if err != nil {
		s.redirectWithFlash(w, r, "/repo", "err", "No repository configured.")
		return
	}
	mode := strings.TrimSpace(r.FormValue("mode"))
	var msg string
	switch mode {
	case "webhook":
		repo.PollIntervalSec = 0
		msg = "Switched to Webhook mode — background polling disabled."
	case "polling":
		pollSec, _ := strconv.Atoi(r.FormValue("poll_interval_sec"))
		if pollSec <= 0 {
			pollSec = 60
		}
		repo.PollIntervalSec = pollSec
		msg = fmt.Sprintf("Switched to Polling mode (every %ds).", pollSec)
	default:
		s.redirectWithFlash(w, r, "/repo", "err", "Invalid sync mode.")
		return
	}
	if err := s.db.UpdateRepository(repo); err != nil {
		s.redirectWithFlash(w, r, "/repo", "err", "Failed to update sync mode: "+err.Error())
		return
	}
	s.redirectWithFlash(w, r, "/repo", "ok", msg)
}

func (s *Server) handleDeleteRepo(w http.ResponseWriter, r *http.Request) {
	repo, err := s.db.GetPrimaryRepository()
	if err != nil {
		s.redirectWithFlash(w, r, "/repo", "err", "No repository configured.")
		return
	}
	routes, _ := s.db.ListAllRoutes()
	if err := s.db.DeleteAllRepositories(); err != nil {
		s.redirectWithFlash(w, r, "/repo", "err", "Failed to disconnect repository.")
		return
	}
	s.cleanupRoutesCFDNS(r.Context(), routes)
	if s.ingress != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		_ = s.ingress.ApplyIfEnabled(ctx)
		cancel()
	}
	_ = os.RemoveAll(filepath.Dir(s.reconciler.RepoDir(repo.ID)))
	log.Printf("audit: infra repository %q disconnected from %s", repo.Name, s.clientIP(r))
	s.redirectWithFlash(w, r, "/repo", "ok", "Infra repository disconnected.")
}

func (s *Server) handleSyncRepo(w http.ResponseWriter, r *http.Request) {
	repo, err := s.db.GetPrimaryRepository()
	if err != nil {
		s.redirectWithFlash(w, r, "/repo", "err", "No infra repository configured yet.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	res, err := s.reconciler.SyncRepository(ctx, repo.ID, "manual", true)
	target := "/repo"
	if r.FormValue("redirect") == "/" {
		target = "/"
	}
	if err != nil {
		s.redirectWithFlash(w, r, target, "err", "Sync failed: "+err.Error())
		return
	}
	msg := "Repository synced and applications checked."
	if res.Discovered > 0 || res.Pruned > 0 {
		msg = fmt.Sprintf("Repository synced — %d discovered, %d pruned.", res.Discovered, res.Pruned)
	}
	s.redirectWithFlash(w, r, target, "ok", msg)
}

func (s *Server) handleGitWebhook(w http.ResponseWriter, r *http.Request) {
	if allowed, retryAfter := s.webhookLimiter.Allow(s.clientIP(r)); !allowed {
		secs := int(math.Ceil(retryAfter.Seconds()))
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
		return
	}

	repo, err := s.db.GetPrimaryRepository()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	secret, err := s.vault.Decrypt(repo.WebhookSecretEnc)
	if err != nil {
		http.Error(w, "vault error", http.StatusInternalServerError)
		return
	}
	if secret == "" {
		http.Error(w, "webhook secret not configured", http.StatusUnauthorized)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}

	if !verifyWebhookAuth(r, body, secret) {
		http.Error(w, "invalid webhook signature", http.StatusUnauthorized)
		return
	}

	if deliveryID := webhookDeliveryID(r); deliveryID != "" {
		if s.webhookReplays.CheckAndMark(deliveryID) {
			writeJSON(w, http.StatusConflict, map[string]string{"status": "duplicate"})
			return
		}
	}

	s.reconciler.EnqueueRepoSync(repo.ID, "git_webhook")

	writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
}

func webhookDeliveryID(r *http.Request) string {
	for _, hdr := range []string{"X-GitHub-Delivery", "X-Gitea-Delivery", "X-Gitlab-Event-UUID"} {
		if v := strings.TrimSpace(r.Header.Get(hdr)); v != "" {
			return hdr + ":" + v
		}
	}
	return ""
}

func verifyWebhookAuth(r *http.Request, body []byte, secret string) bool {
	if sig := r.Header.Get("X-Hub-Signature-256"); sig != "" {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		expected := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		return subtle.ConstantTimeCompare([]byte(strings.ToLower(sig)), []byte(expected)) == 1
	}
	if sig := r.Header.Get("X-Gitea-Signature"); sig != "" {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		expected := hex.EncodeToString(mac.Sum(nil))
		return subtle.ConstantTimeCompare([]byte(strings.ToLower(sig)), []byte(expected)) == 1
	}
	if tok := r.Header.Get("X-Gitlab-Token"); tok != "" {
		return subtle.ConstantTimeCompare([]byte(tok), []byte(secret)) == 1
	}
	return false
}
