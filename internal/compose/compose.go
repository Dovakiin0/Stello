package compose

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

var serviceNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

type RegistryAuth struct {
	Server   string
	Username string
	Password string
}

type IngressService struct {
	Service string
	Alias   string
}

type DeployOptions struct {
	Slug            string
	CommitSHA       string
	ComposeAbsPath  string
	PullImages      bool
	Secrets         map[string]string // decrypted KEY=VALUE pairs
	Registries      []RegistryAuth
	IngressNetwork  string
	IngressServices []IngressService
}

type ContainerStatus struct {
	Service string `json:"Service"`
	Name    string `json:"Name"`
	Image   string `json:"Image"`
	State   string `json:"State"`
	Health  string `json:"Health"`
	Status  string `json:"Status"`
	Ports   string `json:"Ports"`
}

type HealthResult struct {
	Overall    string            `json:"overall"` // healthy | degraded | stopped | unknown
	Containers []ContainerStatus `json:"containers"`
	Error      string            `json:"error,omitempty"`
}

// ParseServices extracts sorted top-level service names from a compose YAML.
func ParseServices(composeYAML []byte) ([]string, error) {
	var doc struct {
		Services map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal(composeYAML, &doc); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(doc.Services))
	for k := range doc.Services {
		names = append(names, k)
	}
	sort.Strings(names)
	return names, nil
}

// ParseContainerServices extracts explicit container_name -> service_name mappings from a compose YAML.
func ParseContainerServices(composeYAML []byte) (map[string]string, error) {
	var doc struct {
		Services map[string]struct {
			ContainerName string `yaml:"container_name"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(composeYAML, &doc); err != nil {
		return nil, err
	}
	out := make(map[string]string)
	for svcName, svc := range doc.Services {
		cn := strings.TrimPrefix(strings.TrimSpace(svc.ContainerName), "/")
		if cn != "" {
			out[cn] = svcName
		}
	}
	return out, nil
}

// ParseContainerNames extracts sorted explicit container_name values from a compose YAML.
func ParseContainerNames(composeYAML []byte) ([]string, error) {
	m, err := ParseContainerServices(composeYAML)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(m))
	for cn := range m {
		names = append(names, cn)
	}
	sort.Strings(names)
	return names, nil
}

func imageRepo(ref string) string {
	s := strings.TrimSpace(ref)
	if s == "" || s == "<none>" || strings.HasPrefix(s, "sha256:") {
		return ""
	}
	if at := strings.IndexByte(s, '@'); at >= 0 {
		s = s[:at]
	}
	lastSlash := strings.LastIndexByte(s, '/')
	if colon := strings.IndexByte(s[lastSlash+1:], ':'); colon >= 0 {
		s = s[:lastSlash+1+colon]
	}
	s = strings.TrimSpace(s)
	if s == "" || s == "<none>" || strings.Contains(s, "$") {
		return ""
	}
	return s
}

// ParseImageRepos extracts sorted unique image repository names from a compose YAML.
func ParseImageRepos(composeYAML []byte) ([]string, error) {
	var doc struct {
		Services map[string]struct {
			Image string `yaml:"image"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(composeYAML, &doc); err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var repos []string
	for _, svc := range doc.Services {
		if repo := imageRepo(svc.Image); repo != "" && !seen[repo] {
			seen[repo] = true
			repos = append(repos, repo)
		}
	}
	sort.Strings(repos)
	return repos, nil
}

// ExtractEnvRefs scans composeYAML for ${VAR} / ${VAR:-default} references (ignoring $$ escapes)
// and returns sorted unique environment variable names.
func ExtractEnvRefs(composeYAML []byte) []string {
	seen := make(map[string]bool)
	s := string(composeYAML)
	for i := 0; i < len(s); i++ {
		if s[i] != '$' {
			continue
		}
		if i+1 < len(s) && s[i+1] == '$' {
			i++
			continue
		}
		if i+1 < len(s) && s[i+1] == '{' {
			end := strings.IndexByte(s[i+2:], '}')
			if end < 0 {
				continue
			}
			inner := s[i+2 : i+2+end]
			nameEnd := 0
			for nameEnd < len(inner) {
				c := inner[nameEnd]
				if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c == '_') || (nameEnd > 0 && c >= '0' && c <= '9') {
					nameEnd++
					continue
				}
				break
			}
			if nameEnd > 0 {
				rest := inner[nameEnd:]
				if rest == "" || strings.HasPrefix(rest, ":-") || strings.HasPrefix(rest, "-") ||
					strings.HasPrefix(rest, ":?") || strings.HasPrefix(rest, "?") ||
					strings.HasPrefix(rest, ":+") || strings.HasPrefix(rest, "+") {
					seen[inner[:nameEnd]] = true
				}
			}
			i += 2 + end
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// BuildOverrideYAML creates an in-memory Compose override YAML containing Stello tracking labels
// and secret KEY NAMES ONLY (never secret values) so Docker Compose pulls them from cmd.Env.
func BuildOverrideYAML(slug, commitSHA string, targetServices, secretKeys []string) ([]byte, error) {
	return BuildOverrideYAMLWithIngress(slug, commitSHA, targetServices, secretKeys, "", nil, nil)
}

// ParseServiceNetworks extracts declared network names per service from a compose YAML.
func ParseServiceNetworks(composeYAML []byte) (map[string][]string, error) {
	var doc struct {
		Services map[string]struct {
			Networks any `yaml:"networks"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(composeYAML, &doc); err != nil {
		return nil, err
	}
	out := make(map[string][]string, len(doc.Services))
	for svc, cfg := range doc.Services {
		switch v := cfg.Networks.(type) {
		case []any:
			var list []string
			for _, item := range v {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					list = append(list, strings.TrimSpace(s))
				}
			}
			out[svc] = list
		case map[string]any:
			var list []string
			for k := range v {
				if strings.TrimSpace(k) != "" {
					list = append(list, strings.TrimSpace(k))
				}
			}
			sort.Strings(list)
			out[svc] = list
		}
	}
	return out, nil
}

// BuildOverrideYAMLWithIngress builds the Compose override YAML including optional ingress network attachment.
func BuildOverrideYAMLWithIngress(slug, commitSHA string, targetServices, secretKeys []string, ingressNet string, ingressAliases map[string]string, svcNetworks map[string][]string) ([]byte, error) {
	sortedKeys := append([]string(nil), secretKeys...)
	sort.Strings(sortedKeys)

	servicesMap := make(map[string]map[string]any, len(targetServices))
	attachedIngress := false
	for _, svc := range targetServices {
		svc = strings.TrimSpace(svc)
		if svc == "" {
			continue
		}
		entry := map[string]any{
			"labels": map[string]string{
				"stello.managed": "true",
				"stello.project": slug,
				"stello.commit":  commitSHA,
			},
		}
		if len(sortedKeys) > 0 {
			entry["environment"] = sortedKeys
		}
		if alias := strings.TrimSpace(ingressAliases[svc]); ingressNet != "" && alias != "" {
			nets := make(map[string]any)
			existing := svcNetworks[svc]
			if len(existing) == 0 {
				nets["default"] = map[string]any{}
			} else {
				for _, n := range existing {
					nets[n] = map[string]any{}
				}
			}
			nets[ingressNet] = map[string]any{
				"aliases": []string{alias},
			}
			entry["networks"] = nets
			attachedIngress = true
		}
		servicesMap[svc] = entry
	}

	doc := map[string]any{
		"services": servicesMap,
	}
	if attachedIngress && ingressNet != "" {
		doc["networks"] = map[string]any{
			ingressNet: map[string]any{
				"external": true,
			},
		}
	}
	return yaml.Marshal(doc)
}

// SecretScrubber wraps an io.Writer and replaces secret values (len >= 4) with [REDACTED],
// buffering a short tail so secrets split across Write calls are still caught.
type SecretScrubber struct {
	mu     sync.Mutex
	dst    io.Writer
	values []string
	maxLen int
	tail   []byte
}

func NewSecretScrubber(dst io.Writer, secrets map[string]string) *SecretScrubber {
	seen := make(map[string]struct{})
	var vals []string
	maxLen := 0
	for _, v := range secrets {
		if len(v) < 4 {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		vals = append(vals, v)
		if len(v) > maxLen {
			maxLen = len(v)
		}
	}
	// Replace longest values first so substrings don't leave partial fragments.
	sort.Slice(vals, func(i, j int) bool {
		if len(vals[i]) != len(vals[j]) {
			return len(vals[i]) > len(vals[j])
		}
		return vals[i] < vals[j]
	})
	return &SecretScrubber{dst: dst, values: vals, maxLen: maxLen}
}

func (s *SecretScrubber) scrub(text string) string {
	for _, v := range s.values {
		text = strings.ReplaceAll(text, v, "[REDACTED]")
	}
	return text
}

func (s *SecretScrubber) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.values) == 0 {
		return s.dst.Write(p)
	}
	combined := append(s.tail, p...)
	scrubbed := s.scrub(string(combined))
	keep := s.maxLen - 1
	if keep <= 0 || len(scrubbed) <= keep {
		s.tail = []byte(scrubbed)
		return len(p), nil
	}
	emit := scrubbed[:len(scrubbed)-keep]
	s.tail = []byte(scrubbed[len(scrubbed)-keep:])
	if _, err := io.WriteString(s.dst, emit); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (s *SecretScrubber) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.tail) == 0 {
		return nil
	}
	scrubbed := s.scrub(string(s.tail))
	s.tail = nil
	_, err := io.WriteString(s.dst, scrubbed)
	return err
}

func sanitizedBaseEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "STELLO_") {
			continue
		}
		env = append(env, kv)
	}
	return env
}

func NormalizeRegistryServer(server string) string {
	s := strings.TrimSpace(server)
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimRight(s, "/")
	if idx := strings.IndexByte(s, '/'); idx > 0 {
		s = s[:idx]
	}
	switch strings.ToLower(s) {
	case "", "docker.io", "index.docker.io", "hub.docker.com", "registry-1.docker.io":
		return "https://index.docker.io/v1/"
	default:
		return strings.ToLower(s)
	}
}

func writeEphemeralDockerConfig(regs []RegistryAuth) (string, error) {
	tmpDir, err := os.MkdirTemp("", "stello-docker-*")
	if err != nil {
		return "", err
	}
	if err := os.Chmod(tmpDir, 0o700); err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", err
	}

	doc := make(map[string]any)
	baseDir := os.Getenv("DOCKER_CONFIG")
	if baseDir == "" {
		if home, herr := os.UserHomeDir(); herr == nil && home != "" {
			baseDir = filepath.Join(home, ".docker")
		}
	}
	if baseDir != "" {
		if raw, rerr := os.ReadFile(filepath.Join(baseDir, "config.json")); rerr == nil {
			_ = json.Unmarshal(raw, &doc)
		}
	}

	auths, _ := doc["auths"].(map[string]any)
	if auths == nil {
		auths = make(map[string]any)
	}
	for _, r := range regs {
		key := NormalizeRegistryServer(r.Server)
		tok := base64.StdEncoding.EncodeToString([]byte(r.Username + ":" + r.Password))
		auths[key] = map[string]string{"auth": tok}
	}
	doc["auths"] = auths

	out, err := json.Marshal(doc)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", err
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "config.json"), out, 0o600); err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", err
	}
	return tmpDir, nil
}

// Deploy runs `docker compose up -d` with secrets injected strictly via cmd.Env
// and key-name-only override YAML passed on stdin.
func Deploy(ctx context.Context, opts DeployOptions, logOut io.Writer) error {
	rawYAML, err := os.ReadFile(opts.ComposeAbsPath)
	if err != nil {
		return fmt.Errorf("read compose file: %w", err)
	}
	allServices, err := ParseServices(rawYAML)
	if err != nil {
		return fmt.Errorf("parse compose services: %w", err)
	}
	if len(allServices) == 0 {
		return fmt.Errorf("compose file %s defines no services", opts.ComposeAbsPath)
	}

	envKeys := make([]string, 0, len(opts.Secrets))
	for k := range opts.Secrets {
		envKeys = append(envKeys, k)
	}

	var ingressAliases map[string]string
	var svcNetworks map[string][]string
	if opts.IngressNetwork != "" && len(opts.IngressServices) > 0 {
		if err := ensureDockerNetwork(ctx, opts.IngressNetwork); err != nil {
			return fmt.Errorf("ensure ingress network: %w", err)
		}
		ingressAliases = make(map[string]string, len(opts.IngressServices))
		for _, isvc := range opts.IngressServices {
			if isvc.Service != "" && isvc.Alias != "" {
				ingressAliases[isvc.Service] = isvc.Alias
			}
		}
		svcNetworks, _ = ParseServiceNetworks(rawYAML)
	}

	overrideBytes, err := BuildOverrideYAMLWithIngress(opts.Slug, opts.CommitSHA, allServices, envKeys, opts.IngressNetwork, ingressAliases, svcNetworks)
	if err != nil {
		return fmt.Errorf("build override yaml: %w", err)
	}

	pullPolicy := "missing"
	if opts.PullImages {
		pullPolicy = "always"
	}

	composeDir := filepath.Dir(opts.ComposeAbsPath)
	args := []string{
		"compose",
		"-p", opts.Slug,
		"--project-directory", composeDir,
		"-f", opts.ComposeAbsPath,
		"-f", "-",
		"up", "-d", "--remove-orphans", "--pull", pullPolicy,
	}

	scrubMap := make(map[string]string, len(opts.Secrets)+len(opts.Registries))
	for k, v := range opts.Secrets {
		scrubMap[k] = v
	}
	for i, reg := range opts.Registries {
		if reg.Password != "" {
			scrubMap[fmt.Sprintf("_REG_%d", i)] = reg.Password
		}
	}

	scrubber := NewSecretScrubber(logOut, scrubMap)
	if containerSvcs, err := ParseContainerServices(rawYAML); err == nil && len(containerSvcs) > 0 {
		removeConflictingStelloContainers(ctx, opts.Slug, containerSvcs, scrubber)
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = composeDir
	cmd.Stdin = bytes.NewReader(overrideBytes)
	cmd.Stdout = scrubber
	cmd.Stderr = scrubber

	env := sanitizedBaseEnv()
	if len(opts.Registries) > 0 {
		dockerCfgDir, err := writeEphemeralDockerConfig(opts.Registries)
		if err != nil {
			return fmt.Errorf("prepare docker registry config: %w", err)
		}
		defer func() { _ = os.RemoveAll(dockerCfgDir) }()
		filtered := env[:0]
		for _, kv := range env {
			if !strings.HasPrefix(kv, "DOCKER_CONFIG=") {
				filtered = append(filtered, kv)
			}
		}
		env = append(filtered, "DOCKER_CONFIG="+dockerCfgDir)
	}
	for k, v := range opts.Secrets {
		env = append(env, k+"="+v)
	}
	cmd.Env = env

	_, _ = fmt.Fprintf(scrubber, "$ docker compose -p %s -f %s -f - up -d --remove-orphans --pull %s\n",
		opts.Slug, filepath.Base(opts.ComposeAbsPath), pullPolicy)

	runErr := cmd.Run()
	if runErr == nil {
		repos := collectProjectImageRepos(ctx, opts.Slug, rawYAML)
		cleanupUnusedProjectImages(ctx, repos, scrubber)
	}
	_ = scrubber.Flush()
	return runErr
}

func InspectProject(ctx context.Context, slug string) HealthResult {
	cmd := exec.CommandContext(ctx, "docker", "compose", "-p", slug, "ps", "--all", "--format", "json")
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errBuf.String())
		if msg == "" {
			msg = err.Error()
		}
		return HealthResult{Overall: "unknown", Error: msg}
	}

	containers, err := parseComposePSJSON(out.Bytes())
	if err != nil {
		return HealthResult{Overall: "unknown", Error: err.Error()}
	}
	if len(containers) == 0 {
		return HealthResult{Overall: "stopped", Containers: containers}
	}

	running := 0
	unhealthy := false
	for _, c := range containers {
		st := strings.ToLower(c.State)
		hl := strings.ToLower(c.Health)
		if st == "running" {
			running++
		}
		if hl == "unhealthy" || st == "restarting" || st == "dead" {
			unhealthy = true
		}
	}

	overall := "degraded"
	switch {
	case running == 0:
		overall = "stopped"
	case running == len(containers) && !unhealthy:
		overall = "healthy"
	}
	return HealthResult{Overall: overall, Containers: containers}
}

func parseComposePSJSON(raw []byte) ([]ContainerStatus, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	if trimmed[0] == '[' {
		var list []ContainerStatus
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, err
		}
		return list, nil
	}

	var list []ContainerStatus
	for _, line := range bytes.Split(trimmed, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var item ContainerStatus
		if err := json.Unmarshal(line, &item); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, nil
}

func ServiceLogs(ctx context.Context, slug, service string, tail int) (string, error) {
	if tail <= 0 || tail > 1000 {
		tail = 150
	}
	args := []string{"compose", "-p", slug, "logs", "--tail", strconv.Itoa(tail), "--no-color"}
	if service != "" {
		if strings.HasPrefix(service, "-") || !serviceNameRe.MatchString(service) {
			return "", fmt.Errorf("invalid service name")
		}
		args = append(args, "--", service)
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return "", err
	}
	return string(out), nil
}

func isConflictingStelloContainer(managed, existingProj, existingSvc, targetProj, targetSvc string) bool {
	if managed != "true" {
		return false
	}
	if existingProj != targetProj {
		return true
	}
	return existingSvc != "" && targetSvc != "" && existingSvc != targetSvc
}

func removeConflictingStelloContainers(ctx context.Context, slug string, containerServices map[string]string, logOut io.Writer) {
	names := make([]string, 0, len(containerServices))
	for name := range containerServices {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		targetSvc := containerServices[name]
		insp := exec.CommandContext(ctx, "docker", "inspect", "--format",
			`{{index .Config.Labels "stello.managed"}}|{{index .Config.Labels "stello.project"}}|{{index .Config.Labels "com.docker.compose.service"}}`, name)
		out, err := insp.Output()
		if err != nil {
			continue
		}
		parts := strings.SplitN(strings.TrimSpace(string(out)), "|", 3)
		if len(parts) != 3 || !isConflictingStelloContainer(parts[0], parts[1], parts[2], slug, targetSvc) {
			continue
		}
		_, _ = fmt.Fprintf(logOut, "[stello] removing stale container /%s (previously %s/%s)\n", name, parts[1], parts[2])
		rm := exec.CommandContext(ctx, "docker", "rm", "-f", name)
		if rmOut, rmErr := rm.CombinedOutput(); rmErr != nil {
			_, _ = fmt.Fprintf(logOut, "[stello] warning: failed to remove /%s: %s\n", name, strings.TrimSpace(string(rmOut)))
		}
	}
}

func ensureDockerNetwork(ctx context.Context, name string) error {
	if err := exec.CommandContext(ctx, "docker", "network", "inspect", name).Run(); err == nil {
		return nil
	}
	out, err := exec.CommandContext(ctx, "docker", "network", "create", name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker network create %s: %s", name, strings.TrimSpace(string(out)))
	}
	return nil
}

func projectContainerImageRepos(ctx context.Context, slug string) []string {
	ps := exec.CommandContext(ctx, "docker", "ps", "-aq", "--filter", "label=com.docker.compose.project="+slug)
	psOut, err := ps.Output()
	if err != nil {
		return nil
	}
	ids := strings.Fields(string(psOut))
	if len(ids) == 0 {
		return nil
	}
	args := append([]string{"inspect", "--format", "{{.Config.Image}}"}, ids...)
	inspOut, err := exec.CommandContext(ctx, "docker", args...).Output()
	if err != nil {
		return nil
	}
	seen := make(map[string]bool)
	var repos []string
	for _, line := range strings.Split(string(inspOut), "\n") {
		if repo := imageRepo(line); repo != "" && !seen[repo] {
			seen[repo] = true
			repos = append(repos, repo)
		}
	}
	sort.Strings(repos)
	return repos
}

func collectProjectImageRepos(ctx context.Context, slug string, rawYAML []byte) []string {
	seen := make(map[string]bool)
	var repos []string
	add := func(list []string) {
		for _, r := range list {
			if r != "" && !seen[r] {
				seen[r] = true
				repos = append(repos, r)
			}
		}
	}
	if yamlRepos, err := ParseImageRepos(rawYAML); err == nil {
		add(yamlRepos)
	}
	add(projectContainerImageRepos(ctx, slug))
	sort.Strings(repos)
	return repos
}

func selectUnusedImages(imagesOutput []byte, usedIDs map[string]bool) []string {
	seen := make(map[string]bool)
	var targets []string
	for _, rawLine := range strings.Split(string(imagesOutput), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		id, ref, ok := strings.Cut(line, "|")
		if !ok {
			continue
		}
		id = strings.TrimSpace(id)
		ref = strings.TrimSpace(ref)
		if id == "" || usedIDs[id] {
			continue
		}
		target := ref
		if ref == "" || strings.HasPrefix(ref, "<none>:") || strings.HasSuffix(ref, ":<none>") {
			target = id
		}
		if target != "" && !seen[target] {
			seen[target] = true
			targets = append(targets, target)
		}
	}
	return targets
}

func cleanupUnusedProjectImages(ctx context.Context, repos []string, logOut io.Writer) {
	removed := 0
	if len(repos) > 0 {
		psOut, err := exec.CommandContext(ctx, "docker", "ps", "-aq").Output()
		if err != nil {
			return
		}
		usedIDs := make(map[string]bool)
		if cids := strings.Fields(string(psOut)); len(cids) > 0 {
			inspArgs := append([]string{"inspect", "--format", "{{.Image}}"}, cids...)
			inspOut, err := exec.CommandContext(ctx, "docker", inspArgs...).Output()
			if err != nil {
				return
			}
			for _, id := range strings.Fields(string(inspOut)) {
				usedIDs[id] = true
			}
		}

		for _, repo := range repos {
			imgOut, err := exec.CommandContext(ctx, "docker", "images", "--no-trunc", "--format", "{{.ID}}|{{.Repository}}:{{.Tag}}", repo).Output()
			if err != nil {
				continue
			}
			targets := selectUnusedImages(imgOut, usedIDs)
			if len(targets) == 0 {
				continue
			}
			for _, target := range targets {
				if err := exec.CommandContext(ctx, "docker", "rmi", target).Run(); err == nil {
					removed++
				}
			}
		}
	}

	// Also clean dangling (<none>:<none>) layers left behind by mutable tags like :latest.
	if pruneOut, err := exec.CommandContext(ctx, "docker", "image", "prune", "-f").Output(); err == nil {
		if logOut != nil && removed == 0 && strings.Contains(string(pruneOut), "deleted:") {
			_, _ = fmt.Fprintf(logOut, "[stello] pruned dangling image layers\n")
		}
	}
	if logOut != nil && removed > 0 {
		_, _ = fmt.Fprintf(logOut, "[stello] cleaned up %d unused old image(s)\n", removed)
	}
}

func Down(ctx context.Context, slug, composeAbsPath string) error {
	repos := projectContainerImageRepos(ctx, slug)
	args := []string{"compose", "-p", slug}
	if composeAbsPath != "" {
		args = append(args, "--project-directory", filepath.Dir(composeAbsPath), "-f", composeAbsPath)
	}
	args = append(args, "down", "--remove-orphans")
	cmd := exec.CommandContext(ctx, "docker", args...)
	out, err := cmd.CombinedOutput()
	if composeAbsPath != "" && err != nil {
		return fmt.Errorf("docker compose down: %s", strings.TrimSpace(string(out)))
	}

	// Ensure containers & networks are cleaned up even when the compose file was deleted from Git.
	seen := make(map[string]bool)
	var ids []string
	for _, filter := range []string{"label=com.docker.compose.project=" + slug, "label=stello.project=" + slug} {
		ps := exec.CommandContext(ctx, "docker", "ps", "-aq", "--filter", filter)
		if psOut, psErr := ps.Output(); psErr == nil {
			for _, id := range strings.Fields(string(psOut)) {
				if !seen[id] {
					seen[id] = true
					ids = append(ids, id)
				}
			}
		}
	}
	if len(ids) > 0 {
		rmArgs := append([]string{"rm", "-f"}, ids...)
		if rmOut, rmErr := exec.CommandContext(ctx, "docker", rmArgs...).CombinedOutput(); rmErr != nil {
			return fmt.Errorf("docker rm: %s", strings.TrimSpace(string(rmOut)))
		}
	}

	netLs := exec.CommandContext(ctx, "docker", "network", "ls", "-q", "--filter", "label=com.docker.compose.project="+slug)
	if netOut, netErr := netLs.Output(); netErr == nil {
		if netIDs := strings.Fields(string(netOut)); len(netIDs) > 0 {
			rmNetArgs := append([]string{"network", "rm"}, netIDs...)
			_ = exec.CommandContext(ctx, "docker", rmNetArgs...).Run()
		}
	}
	cleanupUnusedProjectImages(ctx, repos, nil)
	return nil
}
