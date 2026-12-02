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
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"stello/internal/db"
)

type repoView struct {
	db.Repository
	WebhookURL    string
	WebhookSecret string
}

func (s *Server) handleRepoPage(w http.ResponseWriter, r *http.Request) {
	repo, err := s.db.GetPrimaryRepository()
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	var view *repoView
	if repo != nil {
		whSec, _ := s.vault.Decrypt(repo.WebhookSecretEnc)
		view = &repoView{
			Repository:    *repo,
			WebhookURL:    s.webhookBaseURL(r) + "/webhooks/git",
			WebhookSecret: whSec,
		}
	}

	s.render(w, r, "repos.html", s.withShellData(r, "repo", "Infra repository — Stello", map[string]any{
		"Repo": view,
	}))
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
	if err := s.db.DeleteAllRepositories(); err != nil {
		s.redirectWithFlash(w, r, "/repo", "err", "Failed to disconnect repository.")
		return
	}
	_ = os.RemoveAll(filepath.Dir(s.reconciler.RepoDir(repo.ID)))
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

	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}

	if secret != "" {
		if !verifyWebhookAuth(r, body, secret) {
			http.Error(w, "invalid webhook signature", http.StatusUnauthorized)
			return
		}
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := s.reconciler.SyncRepository(ctx, repo.ID, "git_webhook", true); err != nil {
			log.Printf("webhook sync repo %d: %v", repo.ID, err)
		}
	}()

	writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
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
