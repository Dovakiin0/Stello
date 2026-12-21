package web

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Dovakiin0/Stello/v2/internal/compose"
	"github.com/Dovakiin0/Stello/v2/internal/db"
	"github.com/Dovakiin0/Stello/v2/internal/git"
	"github.com/Dovakiin0/Stello/v2/internal/reconciler"
)

var secretKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	p, err := s.db.GetProject(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	composePath := filepath.ToSlash(strings.TrimSpace(r.FormValue("compose_path")))
	watchDir := filepath.ToSlash(strings.TrimSpace(r.FormValue("watch_dir")))
	if name == "" || composePath == "" {
		s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=settings", id), "err", "Name and Compose path are required.")
		return
	}

	repoDir := s.reconciler.RepoDir(p.RepoID)
	if _, err := git.SafePath(repoDir, composePath); err != nil {
		s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=settings", id), "err", err.Error())
		return
	}
	if watchDir != "" {
		if _, err := git.SafePath(repoDir, watchDir); err != nil {
			s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=settings", id), "err", err.Error())
			return
		}
	}

	p.Name = name
	p.ComposePath = composePath
	p.WatchDir = watchDir
	p.AutoSync = r.FormValue("auto_sync") == "on"
	p.PullImages = r.FormValue("pull_images") == "on"

	if err := s.db.UpdateProject(p); err != nil {
		s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=settings", id), "err", err.Error())
		return
	}
	if h, err := s.reconciler.ComputeProjectHash(p); err == nil {
		status := "synced"
		if h != p.LastDeployedHash {
			status = "out_of_sync"
		}
		_ = s.db.UpdateProjectDesiredAndStatus(p.ID, h, status)
	}
	s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=settings", id), "ok", "Project settings saved.")
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	p, err := s.db.GetProject(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	routes, _ := s.db.ListRoutesByProject(id)
	stopContainers := r.FormValue("stop_containers") == "on"
	if stopContainers {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		_ = compose.Down(ctx, p.Slug, "")
	}
	if err := s.db.DeleteProject(id); err != nil {
		s.redirectWithFlash(w, r, "/", "err", "Delete failed: "+err.Error())
		return
	}
	s.cleanupRoutesCFDNS(r.Context(), routes)
	if s.ingress != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		_ = s.ingress.ApplyIfEnabled(ctx)
		cancel()
	}
	log.Printf("audit: project %q (%d) deleted (stop_containers=%v) from %s", p.Slug, id, stopContainers, s.clientIP(r))
	if stopContainers {
		s.redirectWithFlash(w, r, "/", "ok", "Project deleted and containers stopped.")
		return
	}
	s.redirectWithFlash(w, r, "/", "ok", "Project removed from Stello (running containers were left untouched).")
}

func (s *Server) handleSyncProject(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if _, err := s.db.GetProject(id); err != nil {
		http.NotFound(w, r)
		return
	}
	s.reconciler.EnqueueDeploy(id, reconciler.Trigger{Type: "manual", Detail: "dashboard sync"})
	s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=deployments", id), "ok", "Deployment queued.")
}

func (s *Server) handleUpsertSecret(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	key := strings.TrimSpace(r.FormValue("key"))
	val := r.FormValue("value")
	if !secretKeyRe.MatchString(key) {
		s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=secrets", id), "err", "Secret key must match [A-Za-z_][A-Za-z0-9_]*.")
		return
	}

	enc, err := s.vault.Encrypt(val)
	if err != nil {
		s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=secrets", id), "err", "Encryption failed.")
		return
	}
	if err := s.db.UpsertSecret(id, key, enc); err != nil {
		s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=secrets", id), "err", err.Error())
		return
	}

	deployNow := r.FormValue("redeploy") == "on"
	_ = s.reconciler.OnSecretsChanged(r.Context(), id, key+" updated", deployNow)
	log.Printf("audit: secret %q upserted on project %d from %s", key, id, s.clientIP(r))
	msg := fmt.Sprintf("Secret %s saved.", key)
	if deployNow {
		msg += " Redeploy queued."
	}
	s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=secrets", id), "ok", msg)
}

func (s *Server) handleBulkSecrets(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	raw := r.FormValue("env_text")
	pairs, err := parseEnvBlock(raw)
	if err != nil {
		s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=secrets", id), "err", err.Error())
		return
	}
	if len(pairs) == 0 {
		s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=secrets", id), "err", "No valid KEY=VALUE entries found.")
		return
	}

	items := make([]db.Secret, 0, len(pairs))
	for k, v := range pairs {
		enc, err := s.vault.Encrypt(v)
		if err != nil {
			s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=secrets", id), "err", "Encryption failed.")
			return
		}
		items = append(items, db.Secret{Key: k, ValueEnc: enc})
	}
	if err := s.db.UpsertSecretsBulk(id, items); err != nil {
		s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=secrets", id), "err", err.Error())
		return
	}

	deployNow := r.FormValue("redeploy") == "on"
	_ = s.reconciler.OnSecretsChanged(r.Context(), id, fmt.Sprintf("%d secrets imported", len(items)), deployNow)
	log.Printf("audit: %d secret(s) bulk-imported on project %d from %s", len(items), id, s.clientIP(r))
	s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=secrets", id), "ok", fmt.Sprintf("Imported %d secrets.", len(items)))
}

func (s *Server) handleDeleteSecret(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	secID, err := parseID(r, "secretId")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	sec, err := s.db.GetSecret(id, secID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.db.DeleteSecret(id, secID); err != nil {
		s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=secrets", id), "err", err.Error())
		return
	}
	_ = s.reconciler.OnSecretsChanged(r.Context(), id, sec.Key+" deleted", false)
	log.Printf("audit: secret %q deleted on project %d from %s", sec.Key, id, s.clientIP(r))
	s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=secrets", id), "ok", fmt.Sprintf("Secret %s deleted.", sec.Key))
}

func (s *Server) handleRevealSecret(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, err := parseID(r, "id")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid project id"})
		return
	}
	secID, err := parseID(r, "secretId")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid secret id"})
		return
	}
	sec, err := s.db.GetSecret(id, secID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "secret not found"})
		return
	}
	val, err := s.vault.Decrypt(sec.ValueEnc)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "decrypt failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"key": sec.Key, "value": val})
}

func (s *Server) handleSecretsJSONGet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, err := parseID(r, "id")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid project id"})
		return
	}
	if _, err := s.db.GetProject(id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "project not found"})
		return
	}
	secrets, err := s.reconciler.DecryptProjectSecrets(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, secrets)
}

func (s *Server) handleSecretsJSONSave(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if _, err := s.db.GetProject(id); err != nil {
		http.NotFound(w, r)
		return
	}

	raw := strings.TrimSpace(r.FormValue("json_text"))
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()

	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=secrets", id), "err", "Invalid JSON object: must be { \"KEY\": \"value\" }.")
		return
	}

	items := make([]db.Secret, 0, len(obj))
	for k, v := range obj {
		if !secretKeyRe.MatchString(k) {
			s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=secrets", id), "err", fmt.Sprintf("Invalid secret key %q (must match [A-Za-z_][A-Za-z0-9_]*).", k))
			return
		}
		var strVal string
		switch val := v.(type) {
		case string:
			strVal = val
		case json.Number:
			strVal = val.String()
		case bool:
			if val {
				strVal = "true"
			} else {
				strVal = "false"
			}
		default:
			s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=secrets", id), "err", fmt.Sprintf("Secret %q must be a string, number, or boolean.", k))
			return
		}
		enc, err := s.vault.Encrypt(strVal)
		if err != nil {
			s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=secrets", id), "err", "Encryption failed.")
			return
		}
		items = append(items, db.Secret{Key: k, ValueEnc: enc})
	}

	if err := s.db.ReplaceSecrets(id, items); err != nil {
		s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=secrets", id), "err", err.Error())
		return
	}

	deployNow := r.FormValue("redeploy") == "on"
	_ = s.reconciler.OnSecretsChanged(r.Context(), id, fmt.Sprintf("JSON updated (%d keys)", len(items)), deployNow)
	log.Printf("audit: %d secret(s) replaced via JSON on project %d from %s", len(items), id, s.clientIP(r))
	msg := fmt.Sprintf("Saved %d secret(s) from JSON.", len(items))
	if deployNow {
		msg += " Redeploy queued."
	}
	s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=secrets", id), "ok", msg)
}

func parseEnvBlock(raw string) (map[string]string, error) {
	out := make(map[string]string)
	for i, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			return nil, fmt.Errorf("line %d is missing '='", i+1)
		}
		key := strings.TrimSpace(line[:idx])
		if !secretKeyRe.MatchString(key) {
			return nil, fmt.Errorf("line %d has invalid key %q", i+1, key)
		}
		val := strings.TrimSpace(line[idx+1:])
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		out[key] = val
	}
	return out, nil
}
