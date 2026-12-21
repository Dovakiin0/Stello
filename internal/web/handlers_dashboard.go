package web

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Dovakiin0/Stello/v2/internal/compose"
	"github.com/Dovakiin0/Stello/v2/internal/db"
	"github.com/Dovakiin0/Stello/v2/internal/git"
	"github.com/Dovakiin0/Stello/v2/internal/ingress"
)

type routeView struct {
	db.Route
	Alias string
}

type projectCardView struct {
	db.Project
	MissingVars []string
}

func (s *Server) projectMissingVars(repoID int64, composePath string, secrets []db.Secret) []string {
	abs, err := git.SafePath(s.reconciler.RepoDir(repoID), composePath)
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return nil
	}
	refs := compose.ExtractEnvRefs(raw)
	if len(refs) == 0 {
		return nil
	}
	saved := make(map[string]bool, len(secrets))
	for _, sec := range secrets {
		saved[sec.Key] = true
	}
	var missing []string
	for _, ref := range refs {
		if !saved[ref] {
			missing = append(missing, ref)
		}
	}
	return missing
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	projects, err := s.db.ListProjects()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	repo, err := s.db.GetPrimaryRepository()
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	cards := make([]projectCardView, 0, len(projects))
	var syncedCount, outOfSyncCount, failedCount, totalSecrets, totalMissingVars int
	for _, p := range projects {
		secrets, _ := s.db.ListSecrets(p.ID)
		missing := s.projectMissingVars(p.RepoID, p.ComposePath, secrets)
		totalSecrets += len(secrets)
		totalMissingVars += len(missing)
		switch p.SyncStatus {
		case "synced":
			syncedCount++
		case "failed":
			failedCount++
		default:
			outOfSyncCount++
		}
		cards = append(cards, projectCardView{
			Project:     p,
			MissingVars: missing,
		})
	}

	onboardExplicit := r.URL.Query().Get("onboard") == "1"
	showSecretsGuide := repo != nil && len(projects) > 0 && (onboardExplicit || totalMissingVars > 0 || totalSecrets == 0)

	s.render(w, r, "dashboard.html", s.withShellData(r, "apps", "Applications — Stello", map[string]any{
		"Projects":         cards,
		"Repo":             repo,
		"SyncedCount":      syncedCount,
		"OutOfSyncCount":   outOfSyncCount,
		"FailedCount":      failedCount,
		"TotalSecrets":     totalSecrets,
		"TotalMissingVars": totalMissingVars,
		"ShowSecretsGuide": showSecretsGuide,
		"OnboardExplicit":  onboardExplicit,
	}))
}

func (s *Server) handleProjectsHealth(w http.ResponseWriter, r *http.Request) {
	projects, err := s.db.ListProjects()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	type item struct {
		SyncStatus string `json:"sync_status"`
		Health     string `json:"health"`
		Containers int    `json:"containers"`
	}
	res := make(map[int64]item, len(projects))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, p := range projects {
		p := p
		wg.Add(1)
		go func() {
			defer wg.Done()
			h := compose.InspectProject(ctx, p.Slug)
			mu.Lock()
			res[p.ID] = item{
				SyncStatus: p.SyncStatus,
				Health:     h.Overall,
				Containers: len(h.Containers),
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleProjectDetail(w http.ResponseWriter, r *http.Request) {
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
	repo, err := s.db.GetRepository(p.RepoID)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	tab := r.URL.Query().Get("tab")
	if tab == "" {
		tab = "services"
	}

	secrets, _ := s.db.ListSecrets(p.ID)
	deployments, _ := s.db.ListDeployments(p.ID, db.MaxDeploymentsPerProject)
	rawRoutes, _ := s.db.ListRoutesByProject(p.ID)
	routes := make([]routeView, 0, len(rawRoutes))
	for _, rt := range rawRoutes {
		routes = append(routes, routeView{
			Route: rt,
			Alias: ingress.ServiceAlias(p.Slug, rt.ServiceName),
		})
	}
	ingCfg, _ := s.db.GetIngressConfig()
	ingEnabled := ingCfg != nil && ingCfg.Enabled
	baseDomains, _ := s.db.ListBaseDomains()

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	health := compose.InspectProject(ctx, p.Slug)

	var composeYAML string
	var composeServices []string
	if abs, err := git.SafePath(s.reconciler.RepoDir(p.RepoID), p.ComposePath); err == nil {
		if raw, err := os.ReadFile(abs); err == nil {
			composeYAML = string(raw)
			composeServices, _ = compose.ParseServices(raw)
		}
	}
	missingVars := s.projectMissingVars(p.RepoID, p.ComposePath, secrets)

	var activeDep *db.Deployment
	if depIDStr := r.URL.Query().Get("dep"); depIDStr != "" {
		for i := range deployments {
			if fmt.Sprintf("%d", deployments[i].ID) == depIDStr {
				activeDep = &deployments[i]
				break
			}
		}
	}
	if activeDep == nil && len(deployments) > 0 {
		activeDep = &deployments[0]
	}

	s.render(w, r, "project.html", s.withShellData(r, "apps", p.Name+" — Stello", map[string]any{
		"Project":         p,
		"Repo":            repo,
		"Tab":             tab,
		"Health":          health,
		"Secrets":         secrets,
		"MissingVars":     missingVars,
		"Deployments":     deployments,
		"ActiveDep":       activeDep,
		"ComposeYAML":     composeYAML,
		"ComposeServices": composeServices,
		"Routes":          routes,
		"BaseDomains":     baseDomains,
		"IngressEnabled":  ingEnabled,
	}))
}

func (s *Server) handleDeploymentStream(w http.ResponseWriter, r *http.Request) {
	depID, err := parseID(r, "depId")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	projID, err := parseID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	dep, err := s.db.GetDeployment(depID)
	if err != nil || dep.ProjectID != projID {
		http.NotFound(w, r)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	writeSSE := func(eventName, data string) {
		lines := strings.Split(data, "\n")
		_, _ = fmt.Fprintf(w, "event: %s\n", eventName)
		for _, line := range lines {
			_, _ = fmt.Fprintf(w, "data: %s\n", line)
		}
		_, _ = fmt.Fprint(w, "\n")
		flusher.Flush()
	}

	initial, ch, active, unsub := s.reconciler.Logs().Subscribe(depID)
	defer unsub()

	if !active {
		// Deployment already finished; replay persisted DB log and emit done.
		if dep.LogOutput != "" {
			writeSSE("log", dep.LogOutput)
		}
		writeSSE("done", dep.Status)
		return
	}

	if initial != "" {
		writeSSE("log", initial)
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case chunk, ok := <-ch:
			if !ok {
				finalDep, err := s.db.GetDeployment(depID)
				st := "done"
				if err == nil {
					st = finalDep.Status
				}
				writeSSE("done", st)
				return
			}
			writeSSE("log", chunk)
		}
	}
}

func (s *Server) handleServiceLogs(w http.ResponseWriter, r *http.Request) {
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
	svc := r.PathValue("svc")
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	logs, err := compose.ServiceLogs(ctx, p.Slug, svc, 150)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if secrets, serr := s.reconciler.DecryptProjectSecrets(p.ID); serr == nil && len(secrets) > 0 {
		var scrubbed bytes.Buffer
		scrubber := compose.NewSecretScrubber(&scrubbed, secrets)
		_, _ = scrubber.Write([]byte(logs))
		_ = scrubber.Flush()
		logs = scrubbed.String()
	}
	writeJSON(w, http.StatusOK, map[string]string{"logs": logs})
}
