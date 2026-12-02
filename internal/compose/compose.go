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

type DeployOptions struct {
	Slug           string
	CommitSHA      string
	ComposeAbsPath string
	PullImages     bool
	Secrets        map[string]string // decrypted KEY=VALUE pairs
	Registries     []RegistryAuth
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

// ParseContainerNames extracts sorted explicit container_name values from a compose YAML.
func ParseContainerNames(composeYAML []byte) ([]string, error) {
	var doc struct {
		Services map[string]struct {
			ContainerName string `yaml:"container_name"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(composeYAML, &doc); err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var names []string
	for _, svc := range doc.Services {
		cn := strings.TrimPrefix(strings.TrimSpace(svc.ContainerName), "/")
		if cn != "" && !seen[cn] {
			seen[cn] = true
			names = append(names, cn)
		}
	}
	sort.Strings(names)
	return names, nil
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
	sortedKeys := append([]string(nil), secretKeys...)
	sort.Strings(sortedKeys)

	servicesMap := make(map[string]map[string]any, len(targetServices))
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
		servicesMap[svc] = entry
	}

	doc := map[string]any{
		"services": servicesMap,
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

	overrideBytes, err := BuildOverrideYAML(opts.Slug, opts.CommitSHA, allServices, envKeys)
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
	if containerNames, err := ParseContainerNames(rawYAML); err == nil && len(containerNames) > 0 {
		removeConflictingStelloContainers(ctx, opts.Slug, containerNames, scrubber)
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

func removeConflictingStelloContainers(ctx context.Context, slug string, names []string, logOut io.Writer) {
	for _, name := range names {
		insp := exec.CommandContext(ctx, "docker", "inspect", "--format",
			`{{index .Config.Labels "stello.managed"}}|{{index .Config.Labels "stello.project"}}`, name)
		out, err := insp.Output()
		if err != nil {
			continue
		}
		parts := strings.SplitN(strings.TrimSpace(string(out)), "|", 2)
		if len(parts) != 2 || parts[0] != "true" || parts[1] == slug {
			continue
		}
		_, _ = fmt.Fprintf(logOut, "[stello] removing stale container /%s (previously owned by project %s)\n", name, parts[1])
		rm := exec.CommandContext(ctx, "docker", "rm", "-f", name)
		if rmOut, rmErr := rm.CombinedOutput(); rmErr != nil {
			_, _ = fmt.Fprintf(logOut, "[stello] warning: failed to remove /%s: %s\n", name, strings.TrimSpace(string(rmOut)))
		}
	}
}

func Down(ctx context.Context, slug, composeAbsPath string) error {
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
	return nil
}
