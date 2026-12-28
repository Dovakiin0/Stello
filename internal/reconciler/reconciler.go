package reconciler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Dovakiin0/Stello/v2/internal/compose"
	"github.com/Dovakiin0/Stello/v2/internal/crypto"
	"github.com/Dovakiin0/Stello/v2/internal/db"
	"github.com/Dovakiin0/Stello/v2/internal/git"
	"github.com/Dovakiin0/Stello/v2/internal/ingress"
	"github.com/Dovakiin0/Stello/v2/internal/notify"
)

type Trigger struct {
	Type   string // git_webhook | git_poll | secret_changed | manual
	Detail string
}

type LogBroadcaster struct {
	mu      sync.Mutex
	streams map[int64]*logStream
}

type logStream struct {
	buf  bytes.Buffer
	subs map[chan string]struct{}
	done bool
}

func NewLogBroadcaster() *LogBroadcaster {
	return &LogBroadcaster{streams: make(map[int64]*logStream)}
}

func (b *LogBroadcaster) Start(depID int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.streams[depID] = &logStream{subs: make(map[chan string]struct{})}
}

func (b *LogBroadcaster) Append(depID int64, chunk string) {
	b.mu.Lock()
	st, ok := b.streams[depID]
	if !ok {
		b.mu.Unlock()
		return
	}
	st.buf.WriteString(chunk)
	for ch := range st.subs {
		select {
		case ch <- chunk:
		default:
		}
	}
	b.mu.Unlock()
}

func (b *LogBroadcaster) Finish(depID int64) string {
	b.mu.Lock()
	st, ok := b.streams[depID]
	if !ok {
		b.mu.Unlock()
		return ""
	}
	st.done = true
	full := st.buf.String()
	for ch := range st.subs {
		close(ch)
		delete(st.subs, ch)
	}
	delete(b.streams, depID)
	b.mu.Unlock()
	return full
}

func (b *LogBroadcaster) Subscribe(depID int64) (initial string, ch <-chan string, active bool, unsub func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.streams[depID]
	if !ok {
		return "", nil, false, func() {}
	}
	sub := make(chan string, 64)
	st.subs[sub] = struct{}{}
	return st.buf.String(), sub, !st.done, func() {
		b.mu.Lock()
		if cur, exists := b.streams[depID]; exists {
			if _, has := cur.subs[sub]; has {
				delete(cur.subs, sub)
				close(sub)
			}
		}
		b.mu.Unlock()
	}
}

type streamWriter struct {
	depID int64
	b     *LogBroadcaster
}

func (w *streamWriter) Write(p []byte) (int, error) {
	w.b.Append(w.depID, string(p))
	return len(p), nil
}

type SyncResult struct {
	Discovered int
	Pruned     int
}

type Reconciler struct {
	dataDir  string
	db       *db.DB
	vault    *crypto.Vault
	notifier *notify.Notifier
	ingress  *ingress.Manager
	logs     *LogBroadcaster
	deployFn func(context.Context, compose.DeployOptions, io.Writer) error
	downFn   func(context.Context, string, string) error

	repoMu sync.Map // repoID -> *sync.Mutex

	syncMu      sync.Mutex
	syncRunning map[int64]bool
	syncPending map[int64]string

	qMu     sync.Mutex
	running map[int64]bool
	pending map[int64]Trigger
}

func New(dataDir string, d *db.DB, v *crypto.Vault, n *notify.Notifier) *Reconciler {
	return &Reconciler{
		dataDir:     dataDir,
		db:          d,
		vault:       v,
		notifier:    n,
		logs:        NewLogBroadcaster(),
		deployFn:    compose.Deploy,
		downFn:      compose.Down,
		syncRunning: make(map[int64]bool),
		syncPending: make(map[int64]string),
		running:     make(map[int64]bool),
		pending:     make(map[int64]Trigger),
	}
}

func (r *Reconciler) SetIngress(m *ingress.Manager) {
	r.ingress = m
}

func (r *Reconciler) Logs() *LogBroadcaster {
	return r.logs
}

func (r *Reconciler) RepoDir(repoID int64) string {
	return filepath.Join(r.dataDir, "repos", strconv.FormatInt(repoID, 10))
}

func (r *Reconciler) lockRepo(repoID int64) *sync.Mutex {
	m, _ := r.repoMu.LoadOrStore(repoID, &sync.Mutex{})
	return m.(*sync.Mutex)
}

func (r *Reconciler) StartPoller(ctx context.Context) {
	r.reconcileOnStartup(ctx)
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.pollDueRepos(ctx)
		}
	}
}

func (r *Reconciler) reconcileOnStartup(ctx context.Context) {
	repos, err := r.db.ListRepositories()
	if err != nil {
		log.Printf("startup reconcile: list repos: %v", err)
		return
	}
	for _, repo := range repos {
		repoID := repo.ID
		go func() {
			pCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			if _, err := r.SyncRepository(pCtx, repoID, "startup", false); err != nil {
				log.Printf("startup reconcile: repo %d: %v", repoID, err)
			}
		}()
	}
}

func hasLocalGitRepo(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

func (r *Reconciler) pollDueRepos(ctx context.Context) {
	repos, err := r.db.ListRepositories()
	if err != nil {
		log.Printf("poller: list repos: %v", err)
		return
	}
	now := time.Now().UTC()
	for _, repo := range repos {
		if repo.PollIntervalSec <= 0 {
			continue
		}
		if repo.LastPolledAt != nil && now.Sub(*repo.LastPolledAt) < time.Duration(repo.PollIntervalSec)*time.Second {
			continue
		}
		repoID := repo.ID
		go func() {
			pCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			if _, err := r.SyncRepository(pCtx, repoID, "git_poll", false); err != nil {
				log.Printf("poller: repo %d: %v", repoID, err)
			}
		}()
	}
}

func (r *Reconciler) repoAuth(repo *db.Repository) (git.Auth, error) {
	secret, err := r.vault.Decrypt(repo.AuthSecretEnc)
	if err != nil {
		return git.Auth{}, err
	}
	return git.Auth{Type: repo.AuthType, Secret: secret}, nil
}

// SyncRepository checks remote HEAD (unless forceFetch), pulls changes if needed,
// prunes projects whose compose files were removed, auto-discovers new Compose projects,
// and selectively marks/deploys ONLY projects whose desired_hash changed.
func (r *Reconciler) SyncRepository(ctx context.Context, repoID int64, triggerType string, forceFetch bool) (SyncResult, error) {
	mu := r.lockRepo(repoID)
	mu.Lock()
	defer mu.Unlock()

	var result SyncResult
	repo, err := r.db.GetRepository(repoID)
	if err != nil {
		return result, err
	}
	auth, err := r.repoAuth(repo)
	if err != nil {
		_ = r.db.UpdateRepositorySyncState(repo.ID, repo.LastCommitSHA, repo.LastCommitMsg, err.Error(), time.Now())
		return result, err
	}

	repoDir := r.RepoDir(repo.ID)
	sha := repo.LastCommitSHA
	msg := repo.LastCommitMsg

	needFetch := forceFetch || sha == "" || !hasLocalGitRepo(repoDir)
	remoteErr := ""
	if !needFetch {
		remoteSHA, err := git.LSRemote(ctx, repo.URL, repo.Branch, auth)
		if err != nil {
			if triggerType == "startup" && hasLocalGitRepo(repoDir) {
				log.Printf("startup reconcile: remote check failed for repo %d (continuing with local clone): %v", repo.ID, err)
				remoteErr = err.Error()
			} else {
				_ = r.db.UpdateRepositorySyncState(repo.ID, sha, msg, err.Error(), time.Now())
				return result, err
			}
		} else if remoteSHA != sha {
			needFetch = true
		}
	}

	if needFetch {
		newSHA, newMsg, err := git.SyncRepo(ctx, repoDir, repo.URL, repo.Branch, auth)
		if err != nil {
			_ = r.db.UpdateRepositorySyncState(repo.ID, sha, msg, err.Error(), time.Now())
			return result, err
		}
		sha = newSHA
		msg = newMsg
	}

	if err := r.db.UpdateRepositorySyncState(repo.ID, sha, msg, remoteErr, time.Now()); err != nil {
		return result, err
	}

	// Prune deleted compose stacks BEFORE auto-discovering & deploying replacements,
	// so split/moved services with fixed container_names don't collide.
	pruned, err := r.pruneDeletedProjects(ctx, repo)
	if err != nil {
		return result, err
	}
	result.Pruned = pruned

	discovered, err := r.discoverProjects(repo)
	if err != nil {
		return result, err
	}
	result.Discovered = discovered

	projects, err := r.db.ListProjectsByRepo(repo.ID)
	if err != nil {
		return result, err
	}
	for i := range projects {
		p := &projects[i]
		hash, err := r.ComputeProjectHash(p)
		if err != nil {
			_ = r.db.UpdateProjectStatus(p.ID, "failed", err.Error())
			continue
		}
		if hash == p.LastDeployedHash && p.LastDeployedHash != "" {
			if p.DesiredHash != hash || p.SyncStatus != "synced" {
				_ = r.db.UpdateProjectDesiredAndStatus(p.ID, hash, "synced")
			}
			continue
		}

		alreadyOut := p.SyncStatus == "out_of_sync" && p.DesiredHash == hash
		_ = r.db.UpdateProjectDesiredAndStatus(p.ID, hash, "out_of_sync")

		if p.AutoSync {
			if triggerType == "poll" && !needFetch && p.LastDeployedHash != "" && p.SyncStatus == "out_of_sync" {
				// Avoid auto-deploying staged secret edits during idle poll ticks.
				continue
			}
			detail := shortSHA(sha)
			if msg != "" {
				detail += " " + msg
			}
			r.EnqueueDeploy(p.ID, Trigger{Type: triggerType, Detail: strings.TrimSpace(detail)})
		} else if !alreadyOut && r.notifier != nil {
			r.notifier.Dispatch(ctx, notify.Event{
				Type:          "drift_detected",
				ProjectName:   p.Name,
				ProjectSlug:   p.Slug,
				TriggerType:   triggerType,
				TriggerDetail: msg,
				CommitSHA:     sha,
			})
		}
	}
	return result, nil
}

func (r *Reconciler) pruneDeletedProjects(ctx context.Context, repo *db.Repository) (int, error) {
	projects, err := r.db.ListProjectsByRepo(repo.ID)
	if err != nil {
		return 0, err
	}
	repoDir := r.RepoDir(repo.ID)
	pruned := 0
	for _, p := range projects {
		composeAbs, err := git.SafePath(repoDir, p.ComposePath)
		if err == nil {
			_, statErr := os.Stat(composeAbs)
			if statErr == nil || !errors.Is(statErr, os.ErrNotExist) {
				continue
			}
		}
		if r.downFn != nil {
			if downErr := r.downFn(ctx, p.Slug, ""); downErr != nil {
				log.Printf("prune project %s (%s): docker down: %v", p.Name, p.Slug, downErr)
			}
		}
		if delErr := r.db.DeleteProject(p.ID); delErr != nil {
			return pruned, delErr
		}
		pruned++
	}
	if pruned > 0 && r.ingress != nil {
		_ = r.ingress.ApplyIfEnabled(ctx)
	}
	return pruned, nil
}

func (r *Reconciler) discoverProjects(repo *db.Repository) (int, error) {
	files, err := git.ListComposeFiles(r.RepoDir(repo.ID))
	if err != nil {
		return 0, err
	}
	existing, err := r.db.ListProjectsByRepo(repo.ID)
	if err != nil {
		return 0, err
	}
	allProjects, err := r.db.ListProjects()
	if err != nil {
		return 0, err
	}

	knownPaths := make(map[string]bool, len(existing))
	for _, p := range existing {
		knownPaths[filepath.ToSlash(filepath.Clean(p.ComposePath))] = true
	}
	usedSlugs := make(map[string]bool, len(allProjects))
	for _, p := range allProjects {
		usedSlugs[p.Slug] = true
	}

	created := 0
	for _, cf := range files {
		norm := filepath.ToSlash(filepath.Clean(cf))
		if knownPaths[norm] {
			continue
		}

		dir := filepath.ToSlash(filepath.Dir(norm))
		var watchDir, name string
		if dir != "." {
			watchDir = dir
			name = filepath.Base(dir)
		} else {
			stem := strings.TrimSuffix(filepath.Base(norm), filepath.Ext(norm))
			if stem == "docker-compose" || stem == "compose" {
				name = repo.Name
			} else {
				name = stem
			}
		}

		slug := MakeSlug(name)
		if usedSlugs[slug] {
			alt := MakeSlug(strings.TrimSuffix(norm, filepath.Ext(norm)))
			if !usedSlugs[alt] {
				slug = alt
			} else {
				for n := 2; ; n++ {
					cand := fmt.Sprintf("%s-%d", slug, n)
					if !usedSlugs[cand] {
						slug = cand
						break
					}
				}
			}
		}
		usedSlugs[slug] = true
		knownPaths[norm] = true

		p := &db.Project{
			RepoID:      repo.ID,
			Name:        name,
			Slug:        slug,
			ComposePath: norm,
			WatchDir:    watchDir,
			AutoSync:    true,
			PullImages:  true,
			SyncStatus:  "out_of_sync",
		}
		if _, err := r.db.CreateProject(p); err != nil {
			return created, err
		}
		created++
	}
	return created, nil
}

func MakeSlug(name string) string {
	var b strings.Builder
	prevDash := false
	for _, ch := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9'):
			b.WriteRune(ch)
			prevDash = false
		case !prevDash && b.Len() > 0:
			b.WriteByte('-')
			prevDash = true
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		return "app"
	}
	return s
}

func (r *Reconciler) DecryptProjectSecrets(projectID int64) (map[string]string, error) {
	rows, err := r.db.ListSecrets(projectID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, s := range rows {
		val, err := r.vault.Decrypt(s.ValueEnc)
		if err != nil {
			return nil, fmt.Errorf("decrypt secret %s: %w", s.Key, err)
		}
		out[s.Key] = val
	}
	return out, nil
}

func (r *Reconciler) ComputeProjectHash(p *db.Project) (string, error) {
	repoDir := r.RepoDir(p.RepoID)
	filesHash, err := git.HashProjectFiles(repoDir, p.ComposePath, p.WatchDir)
	if err != nil {
		return "", err
	}
	secrets, err := r.DecryptProjectSecrets(p.ID)
	if err != nil {
		return "", err
	}

	keys := make([]string, 0, len(secrets))
	for k := range secrets {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	sh := sha256.New()
	for _, k := range keys {
		_, _ = fmt.Fprintf(sh, "%s=%s\n", k, secrets[k])
	}
	secretsHash := hex.EncodeToString(sh.Sum(nil))

	total := sha256.Sum256([]byte(filesHash + ":" + secretsHash))
	return hex.EncodeToString(total[:]), nil
}

func (r *Reconciler) OnSecretsChanged(ctx context.Context, projectID int64, detail string, deployNow bool) error {
	p, err := r.db.GetProject(projectID)
	if err != nil {
		return err
	}
	hash, err := r.ComputeProjectHash(p)
	if err != nil {
		return err
	}
	if hash == p.LastDeployedHash && p.LastDeployedHash != "" {
		if p.DesiredHash != hash || p.SyncStatus != "synced" {
			_ = r.db.UpdateProjectDesiredAndStatus(p.ID, hash, "synced")
		}
	} else {
		_ = r.db.UpdateProjectDesiredAndStatus(p.ID, hash, "out_of_sync")
	}
	if deployNow {
		r.EnqueueDeploy(p.ID, Trigger{Type: "secret_changed", Detail: detail})
	}
	return nil
}

// EnqueueRepoSync guarantees at most one active forced repo sync per repository
// with single-slot coalescing, preventing unbounded goroutines on repeated webhooks.
func (r *Reconciler) EnqueueRepoSync(repoID int64, triggerType string) {
	r.syncMu.Lock()
	if r.syncRunning[repoID] {
		r.syncPending[repoID] = triggerType
		r.syncMu.Unlock()
		return
	}
	r.syncRunning[repoID] = true
	r.syncMu.Unlock()

	go func() {
		curTrigger := triggerType
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			if _, err := r.SyncRepository(ctx, repoID, curTrigger, true); err != nil {
				log.Printf("webhook sync repo %d: %v", repoID, err)
			}
			cancel()

			r.syncMu.Lock()
			next, hasNext := r.syncPending[repoID]
			if !hasNext {
				delete(r.syncRunning, repoID)
				r.syncMu.Unlock()
				return
			}
			delete(r.syncPending, repoID)
			curTrigger = next
			r.syncMu.Unlock()
		}
	}()
}

// EnqueueDeploy guarantees at most one active deploy per project with single-slot coalescing.
func (r *Reconciler) EnqueueDeploy(projectID int64, trig Trigger) {
	r.qMu.Lock()
	if r.running[projectID] {
		r.pending[projectID] = trig
		r.qMu.Unlock()
		return
	}
	r.running[projectID] = true
	r.qMu.Unlock()

	go func() {
		curTrig := trig
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			_ = r.runDeploy(ctx, projectID, curTrig)
			cancel()

			r.qMu.Lock()
			next, hasNext := r.pending[projectID]
			if !hasNext {
				delete(r.running, projectID)
				r.qMu.Unlock()
				return
			}
			delete(r.pending, projectID)
			curTrig = next
			r.qMu.Unlock()
		}
	}()
}

func (r *Reconciler) runDeploy(ctx context.Context, projectID int64, trig Trigger) error {
	p, err := r.db.GetProject(projectID)
	if err != nil {
		return err
	}
	repo, err := r.db.GetRepository(p.RepoID)
	if err != nil {
		return err
	}

	started := time.Now().UTC()
	dep := &db.Deployment{
		ProjectID:     p.ID,
		TriggerType:   trig.Type,
		TriggerDetail: trig.Detail,
		CommitSHA:     repo.LastCommitSHA,
		Status:        "running",
		StartedAt:     started,
	}
	depID, err := r.db.CreateDeployment(dep)
	if err != nil {
		return err
	}
	r.logs.Start(depID)
	_ = r.db.UpdateProjectStatus(p.ID, "syncing", "")

	lw := &streamWriter{depID: depID, b: r.logs}

	desiredHash, hashErr := r.ComputeProjectHash(p)
	secrets, secErr := r.DecryptProjectSecrets(p.ID)
	registries, regErr := r.decryptRegistries()
	composeAbs, pathErr := git.SafePath(r.RepoDir(p.RepoID), p.ComposePath)

	var ingNet string
	var ingSvcs []compose.IngressService
	if r.ingress != nil {
		if ingCfg, cerr := r.db.GetIngressConfig(); cerr == nil && ingCfg.Enabled {
			if routes, rerr := r.db.ListRoutesByProject(p.ID); rerr == nil && len(routes) > 0 {
				ingNet = ingress.NetworkName
				seenSvc := make(map[string]bool, len(routes))
				for _, rt := range routes {
					if !seenSvc[rt.ServiceName] {
						seenSvc[rt.ServiceName] = true
						ingSvcs = append(ingSvcs, compose.IngressService{
							Service: rt.ServiceName,
							Alias:   ingress.ServiceAlias(p.Slug, rt.ServiceName),
						})
					}
				}
			}
		}
	}

	var deployErr error
	switch {
	case hashErr != nil:
		deployErr = hashErr
	case secErr != nil:
		deployErr = secErr
	case regErr != nil:
		deployErr = regErr
	case pathErr != nil:
		deployErr = pathErr
	default:
		deployErr = r.deployFn(ctx, compose.DeployOptions{
			Slug:            p.Slug,
			CommitSHA:       repo.LastCommitSHA,
			ComposeAbsPath:  composeAbs,
			PullImages:      p.PullImages,
			Secrets:         secrets,
			Registries:      registries,
			IngressNetwork:  ingNet,
			IngressServices: ingSvcs,
		}, lw)
	}

	if deployErr != nil {
		_, _ = fmt.Fprintf(lw, "\n[stello] deploy failed: %v\n", deployErr)
	} else {
		_, _ = fmt.Fprintf(lw, "\n[stello] deployment succeeded (%s)\n", time.Since(started).Round(100*time.Millisecond))
	}

	fullLog := r.logs.Finish(depID)
	finished := time.Now().UTC()

	if deployErr != nil {
		_ = r.db.FinishDeployment(depID, p.ID, "failed", fullLog, finished)
		_ = r.db.UpdateProjectStatus(p.ID, "failed", deployErr.Error())
		if r.notifier != nil {
			r.notifier.Dispatch(ctx, notify.Event{
				Type:          "deploy_failed",
				ProjectName:   p.Name,
				ProjectSlug:   p.Slug,
				TriggerType:   trig.Type,
				TriggerDetail: trig.Detail,
				CommitSHA:     repo.LastCommitSHA,
				Duration:      finished.Sub(started),
				ErrorSnippet:  tailLines(fullLog, 25),
			})
		}
		return deployErr
	}

	_ = r.db.FinishDeployment(depID, p.ID, "succeeded", fullLog, finished)
	_ = r.db.UpdateProjectSyncState(p.ID, desiredHash, desiredHash, repo.LastCommitSHA, "synced", "", &finished)
	if r.notifier != nil {
		r.notifier.Dispatch(ctx, notify.Event{
			Type:          "deploy_succeeded",
			ProjectName:   p.Name,
			ProjectSlug:   p.Slug,
			TriggerType:   trig.Type,
			TriggerDetail: trig.Detail,
			CommitSHA:     repo.LastCommitSHA,
			Duration:      finished.Sub(started),
		})
	}
	return nil
}

func (r *Reconciler) decryptRegistries() ([]compose.RegistryAuth, error) {
	rows, err := r.db.ListRegistries()
	if err != nil {
		return nil, err
	}
	out := make([]compose.RegistryAuth, 0, len(rows))
	for _, reg := range rows {
		pass, err := r.vault.Decrypt(reg.PasswordEnc)
		if err != nil {
			return nil, fmt.Errorf("decrypt registry %s: %w", reg.Server, err)
		}
		out = append(out, compose.RegistryAuth{
			Server:   reg.Server,
			Username: reg.Username,
			Password: pass,
		})
	}
	return out, nil
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func tailLines(s string, maxLines int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) <= maxLines {
		return strings.Join(lines, "\n")
	}
	return strings.Join(lines[len(lines)-maxLines:], "\n")
}
