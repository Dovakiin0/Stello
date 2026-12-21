package web

import (
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Dovakiin0/Stello/v2/internal/config"
	"github.com/Dovakiin0/Stello/v2/internal/crypto"
	"github.com/Dovakiin0/Stello/v2/internal/db"
	"github.com/Dovakiin0/Stello/v2/internal/ingress"
	"github.com/Dovakiin0/Stello/v2/internal/notify"
	"github.com/Dovakiin0/Stello/v2/internal/reconciler"
)

//go:embed templates/*.html static/*
var assetsFS embed.FS

const sessionCookieName = "stello_session"
const flashCookieName = "stello_flash"

type Server struct {
	cfg            config.Config
	db             *db.DB
	vault          *crypto.Vault
	reconciler     *reconciler.Reconciler
	notifier       *notify.Notifier
	ingress        *ingress.Manager
	pages          map[string]*template.Template
	handler        http.Handler
	assetVer       string
	loginLimiter   *rateLimiter
	webhookLimiter *rateLimiter
	webhookReplays *replayCache
	mfaStore       *mfaChallengeStore
	authSem        chan struct{}
	setupMu        sync.Mutex
	setupToken     string
	setupTokenPath string
	relMu          sync.Mutex
	relCache       releaseCheck
	relFetching    bool
	releaseAPIURL  string
}

type Flash struct {
	Kind string `json:"kind"` // ok | err
	Text string `json:"text"`
}

func NewServer(cfg config.Config, d *db.DB, v *crypto.Vault, rec *reconciler.Reconciler, not *notify.Notifier) (*Server, error) {
	funcs := template.FuncMap{
		"shortSHA": func(s string) string {
			if len(s) > 7 {
				return s[:7]
			}
			if s == "" {
				return "—"
			}
			return s
		},
		"fmtTime": func(t *time.Time) string {
			if t == nil {
				return "never"
			}
			return t.Local().Format("2006-01-02 15:04:05")
		},
		"timeAgo": func(t *time.Time) string {
			if t == nil {
				return "never"
			}
			d := time.Since(*t)
			switch {
			case d < time.Minute:
				return fmt.Sprintf("%ds ago", int(d.Seconds()))
			case d < time.Hour:
				return fmt.Sprintf("%dm ago", int(d.Minutes()))
			case d < 24*time.Hour:
				return fmt.Sprintf("%dh ago", int(d.Hours()))
			default:
				return fmt.Sprintf("%dd ago", int(d.Hours()/24))
			}
		},
		"durStr": func(start time.Time, end *time.Time) string {
			if end == nil {
				return time.Since(start).Round(100 * time.Millisecond).String()
			}
			return end.Sub(start).Round(100 * time.Millisecond).String()
		},
		"statusLabel": func(s string) string {
			switch s {
			case "synced":
				return "Synced"
			case "out_of_sync":
				return "OutOfSync"
			case "syncing":
				return "Syncing"
			case "failed":
				return "Failed"
			default:
				return s
			}
		},
		"hasEvent": func(csv, ev string) bool {
			for _, p := range strings.Split(csv, ",") {
				if strings.TrimSpace(p) == ev {
					return true
				}
			}
			return false
		},
	}

	pageNames := []string{
		"auth.html",
		"dashboard.html",
		"project.html",
		"domains.html",
		"repos.html",
		"notifications.html",
		"settings.html",
	}
	pages := make(map[string]*template.Template, len(pageNames))
	for _, name := range pageNames {
		t, err := template.New("layout.html").Funcs(funcs).ParseFS(assetsFS, "templates/layout.html", "templates/"+name)
		if err != nil {
			return nil, fmt.Errorf("parse template %s: %w", name, err)
		}
		pages[name] = t
	}

	s := &Server{
		cfg:            cfg,
		db:             d,
		vault:          v,
		reconciler:     rec,
		notifier:       not,
		pages:          pages,
		assetVer:       computeAssetVersion(),
		loginLimiter:   newRateLimiter(8, 5*time.Minute),
		webhookLimiter: newRateLimiter(60, time.Minute),
		webhookReplays: newReplayCache(10*time.Minute, 4096),
		mfaStore:       newMFAChallengeStore(),
		authSem:        make(chan struct{}, 4),
		releaseAPIURL:  githubReleaseAPI,
	}
	if err := s.initSetupToken(); err != nil {
		return nil, fmt.Errorf("init setup token: %w", err)
	}
	s.routes()
	return s, nil
}

func computeAssetVersion() string {
	h := sha256.New()
	for _, name := range []string{"static/app.css", "static/app.js", "static/icon.png", "static/favicon.png"} {
		b, _ := assetsFS.ReadFile(name)
		_, _ = h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))[:8]
}

func (s *Server) SetIngress(m *ingress.Manager) {
	s.ingress = m
}

func (s *Server) Handler() http.Handler {
	return s.handler
}

func (s *Server) routes() {
	uiMux := http.NewServeMux()
	staticSub, _ := fs.Sub(assetsFS, "static")
	staticFS := http.StripPrefix("/static/", http.FileServer(http.FS(staticSub)))
	uiMux.Handle("GET /static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("v") != "" {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		staticFS.ServeHTTP(w, r)
	}))
	uiMux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		data, err := assetsFS.ReadFile("static/favicon.png")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(data)
	})

	// Auth & setup (public)
	uiMux.HandleFunc("GET /setup", s.handleSetupPage)
	uiMux.HandleFunc("POST /setup", s.handleSetupSubmit)
	uiMux.HandleFunc("GET /login", s.handleLoginPage)
	uiMux.HandleFunc("POST /login", s.handleLoginSubmit)
	uiMux.HandleFunc("GET /login/2fa", s.handleLogin2FAPage)
	uiMux.HandleFunc("POST /login/2fa", s.handleLogin2FASubmit)
	uiMux.HandleFunc("POST /login/passkey/begin", s.handlePasskeyLoginBegin)
	uiMux.HandleFunc("POST /login/passkey/finish", s.handlePasskeyLoginFinish)
	uiMux.HandleFunc("POST /logout", s.handleLogout)

	// Authenticated UI & API
	uiMux.HandleFunc("GET /", s.requireAuth(s.handleDashboard))
	uiMux.HandleFunc("GET /api/projects/health", s.requireAuth(s.handleProjectsHealth))

	uiMux.HandleFunc("GET /projects/{id}", s.requireAuth(s.handleProjectDetail))
	uiMux.HandleFunc("POST /projects/{id}/update", s.requireAuth(s.handleUpdateProject))
	uiMux.HandleFunc("POST /projects/{id}/delete", s.requireAuth(s.handleDeleteProject))
	uiMux.HandleFunc("POST /projects/{id}/sync", s.requireAuth(s.handleSyncProject))
	uiMux.HandleFunc("GET /projects/{id}/deployments/{depId}/stream", s.requireAuth(s.handleDeploymentStream))
	uiMux.HandleFunc("GET /projects/{id}/services/{svc}/logs", s.requireAuth(s.handleServiceLogs))

	uiMux.HandleFunc("POST /projects/{id}/secrets", s.requireAuth(s.handleUpsertSecret))
	uiMux.HandleFunc("POST /projects/{id}/secrets/bulk", s.requireAuth(s.handleBulkSecrets))
	uiMux.HandleFunc("GET /api/projects/{id}/secrets/json", s.requireAuth(s.handleSecretsJSONGet))
	uiMux.HandleFunc("POST /projects/{id}/secrets/json", s.requireAuth(s.handleSecretsJSONSave))
	uiMux.HandleFunc("POST /projects/{id}/secrets/{secretId}/delete", s.requireAuth(s.handleDeleteSecret))
	uiMux.HandleFunc("GET /api/projects/{id}/secrets/{secretId}/reveal", s.requireAuth(s.handleRevealSecret))

	uiMux.HandleFunc("POST /projects/{id}/routes", s.requireAuth(s.handleCreateRoute))
	uiMux.HandleFunc("POST /projects/{id}/routes/{routeId}/update", s.requireAuth(s.handleUpdateRoute))
	uiMux.HandleFunc("POST /projects/{id}/routes/{routeId}/delete", s.requireAuth(s.handleDeleteRoute))

	uiMux.HandleFunc("GET /domains", s.requireAuth(s.handleDomainsPage))
	uiMux.HandleFunc("POST /domains/zones", s.requireAuth(s.handleCreateBaseDomain))
	uiMux.HandleFunc("POST /domains/zones/{id}/delete", s.requireAuth(s.handleDeleteBaseDomain))

	uiMux.HandleFunc("GET /repo", s.requireAuth(s.handleRepoPage))
	uiMux.HandleFunc("GET /api/repo/webhook-secret", s.requireAuth(s.handleRepoWebhookSecret))
	uiMux.HandleFunc("POST /repo", s.requireAuth(s.handleSaveRepo))
	uiMux.HandleFunc("POST /repo/sync-mode", s.requireAuth(s.handleRepoSyncMode))
	uiMux.HandleFunc("POST /repo/sync", s.requireAuth(s.handleSyncRepo))
	uiMux.HandleFunc("POST /repo/delete", s.requireAuth(s.handleDeleteRepo))
	uiMux.HandleFunc("GET /repos", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/repo", http.StatusSeeOther)
	}))

	uiMux.HandleFunc("GET /notifications", s.requireAuth(s.handleNotificationsPage))
	uiMux.HandleFunc("POST /notifications", s.requireAuth(s.handleCreateNotification))
	uiMux.HandleFunc("POST /notifications/{id}/toggle", s.requireAuth(s.handleToggleNotification))
	uiMux.HandleFunc("POST /notifications/{id}/delete", s.requireAuth(s.handleDeleteNotification))
	uiMux.HandleFunc("POST /notifications/{id}/test", s.requireAuth(s.handleTestNotification))

	uiMux.HandleFunc("GET /settings", s.requireAuth(s.handleSettingsPage))
	uiMux.HandleFunc("POST /settings/ingress", s.requireAuth(s.handleSaveIngress))
	uiMux.HandleFunc("GET /settings/ingress/logs", s.requireAuth(s.handleIngressLogs))
	uiMux.HandleFunc("POST /settings/password", s.requireAuth(s.handleChangePassword))
	uiMux.HandleFunc("POST /settings/2fa/begin", s.requireAuth(s.handleTOTPSetupBegin))
	uiMux.HandleFunc("POST /settings/2fa/confirm", s.requireAuth(s.handleTOTPSetupConfirm))
	uiMux.HandleFunc("POST /settings/2fa/disable", s.requireAuth(s.handleTOTPDisable))
	uiMux.HandleFunc("POST /settings/2fa/recovery", s.requireAuth(s.handleTOTPRegenRecovery))
	uiMux.HandleFunc("POST /settings/passkeys/begin", s.requireAuth(s.handlePasskeyRegisterBegin))
	uiMux.HandleFunc("POST /settings/passkeys/finish", s.requireAuth(s.handlePasskeyRegisterFinish))
	uiMux.HandleFunc("POST /settings/passkeys/{id}/delete", s.requireAuth(s.handlePasskeyDelete))
	uiMux.HandleFunc("POST /settings/registries", s.requireAuth(s.handleSaveRegistry))
	uiMux.HandleFunc("POST /settings/registries/{id}/delete", s.requireAuth(s.handleDeleteRegistry))

	csrf := http.NewCrossOriginProtection()
	rootMux := http.NewServeMux()
	// Webhooks sit outside CrossOriginProtection because external Git hosts POST without browser Origin/Sec-Fetch-Site.
	rootMux.HandleFunc("POST /webhooks/git", s.handleGitWebhook)
	rootMux.HandleFunc("POST /webhooks/git/{id}", s.handleGitWebhook)
	rootMux.Handle("/", limitBody(2<<20, csrf.Handler(uiMux)))
	s.handler = s.securityHeaders(rootMux)
}

func (s *Server) withShellData(r *http.Request, nav, title string, extra map[string]any) map[string]any {
	data := map[string]any{
		"Title":           title,
		"Nav":             nav,
		"User":            s.currentUser(r),
		"UpdateAvailable": s.cachedUpdateAvailable(),
	}
	if projs, err := s.db.ListProjects(); err == nil {
		data["AppCount"] = len(projs)
	}
	if rts, err := s.db.ListAllRoutes(); err == nil {
		data["RouteCount"] = len(rts)
	}
	if repo, err := s.db.GetPrimaryRepository(); err == nil && repo != nil {
		data["RepoConnected"] = true
		data["RepoName"] = repo.Name
	}
	for k, v := range extra {
		data[k] = v
	}
	return data
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, page string, data map[string]any) {
	s.renderStatus(w, r, http.StatusOK, page, data)
}

func (s *Server) renderStatus(w http.ResponseWriter, r *http.Request, status int, page string, data map[string]any) {
	tmpl, ok := s.pages[page]
	if !ok {
		http.Error(w, "template not found", http.StatusInternalServerError)
		return
	}
	if data == nil {
		data = map[string]any{}
	}
	data["AssetVer"] = s.assetVer
	if _, hasFlash := data["Flash"]; !hasFlash {
		if flash := s.popFlash(w, r); flash != nil {
			data["Flash"] = flash
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := tmpl.ExecuteTemplate(w, "layout.html", data); err != nil {
		log.Printf("template %s execute: %v", page, err)
	}
}

func (s *Server) setFlash(w http.ResponseWriter, r *http.Request, kind, text string) {
	b, _ := json.Marshal(Flash{Kind: kind, Text: text})
	http.SetCookie(w, &http.Cookie{
		Name:     flashCookieName,
		Value:    base64.RawURLEncoding.EncodeToString(b),
		Path:     "/",
		MaxAge:   30,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.isHTTPS(r),
	})
}

func (s *Server) popFlash(w http.ResponseWriter, r *http.Request) *Flash {
	c, err := r.Cookie(flashCookieName)
	if err != nil || c.Value == "" {
		return nil
	}
	http.SetCookie(w, &http.Cookie{
		Name:     flashCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.isHTTPS(r),
	})
	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return nil
	}
	var f Flash
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil
	}
	return &f
}

func (s *Server) redirectWithFlash(w http.ResponseWriter, r *http.Request, target, kind, msg string) {
	s.setFlash(w, r, kind, msg)
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (s *Server) currentUser(r *http.Request) *db.User {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return nil
	}
	u, err := s.db.GetSessionUser(hashToken(c.Value))
	if err != nil {
		return nil
	}
	return u
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		count, err := s.db.UserCount()
		if err != nil {
			http.Error(w, "database error", http.StatusInternalServerError)
			return
		}
		if count == 0 {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				http.Error(w, "setup required", http.StatusUnauthorized)
				return
			}
			http.Redirect(w, r, "/setup", http.StatusSeeOther)
			return
		}
		if s.currentUser(r) == nil {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next(w, r)
	}
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func parseID(r *http.Request, name string) (int64, error) {
	return strconv.ParseInt(r.PathValue(name), 10, 64)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) webhookBaseURL(r *http.Request) string {
	if s.cfg.BaseURL != "" {
		return s.cfg.BaseURL
	}
	scheme := "http"
	if s.isHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}
