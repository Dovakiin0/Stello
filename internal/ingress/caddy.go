package ingress

import (
	"context"
	"fmt"
	"net/mail"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/Dovakiin0/Stello/v2/internal/db"
)

const (
	NetworkName         = "stello_ingress"
	ContainerName       = "stello-caddy"
	CaddyImage          = "caddy:2-alpine"
	SocketFilename      = "stello.sock"
	containerSocketPath = "/run/stello/stello.sock"
)

var domainLabelRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

type Status struct {
	State  string // running | stopped | not_created | unknown
	Detail string
}

type Manager struct {
	dataDir string
	db      *db.DB
	mu      sync.Mutex
}

func New(dataDir string, d *db.DB) *Manager {
	return &Manager{dataDir: dataDir, db: d}
}

func (m *Manager) CaddyDir() string {
	return filepath.Join(m.dataDir, "caddy")
}

func (m *Manager) ConfDir() string {
	return filepath.Join(m.CaddyDir(), "conf")
}

func (m *Manager) RunDir() string {
	return filepath.Join(m.CaddyDir(), "run")
}

func (m *Manager) WWWDir() string {
	return filepath.Join(m.CaddyDir(), "www")
}

func (m *Manager) SocketPath() string {
	return filepath.Join(m.RunDir(), SocketFilename)
}

// ServiceAlias returns a deterministic DNS hostname on stello_ingress for a Compose service.
func ServiceAlias(projectSlug, serviceName string) string {
	return "stello-" + sanitizeToken(projectSlug) + "-" + sanitizeToken(serviceName)
}

func sanitizeToken(raw string) string {
	var b strings.Builder
	prevDash := false
	for _, ch := range strings.ToLower(strings.TrimSpace(raw)) {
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
		return "svc"
	}
	return s
}

// ValidateDomain checks a site address for safe inclusion in a Caddyfile block header.
func ValidateDomain(domain string) error {
	d := strings.ToLower(strings.TrimSpace(domain))
	if d == "" {
		return fmt.Errorf("domain is required")
	}
	if strings.Contains(d, "://") || strings.ContainsAny(d, " \t\r\n/{}#$;") {
		return fmt.Errorf("domain %q contains unsupported characters (enter hostname only, without http:// or path)", domain)
	}
	host := d
	if idx := strings.LastIndexByte(d, ':'); idx > 0 {
		portStr := d[idx+1:]
		p, err := strconv.Atoi(portStr)
		if err != nil || p < 1 || p > 65535 {
			return fmt.Errorf("invalid port in domain %q", domain)
		}
		host = d[:idx]
	}
	host = strings.TrimPrefix(host, "*.")
	if host == "localhost" {
		return nil
	}
	parts := strings.Split(host, ".")
	if len(parts) < 2 {
		return fmt.Errorf("domain %q must be a valid hostname (e.g. app.example.com)", domain)
	}
	for _, part := range parts {
		if !domainLabelRe.MatchString(part) {
			return fmt.Errorf("invalid DNS label %q in domain %q", part, domain)
		}
	}
	return nil
}

// ValidateACMEEmail checks that an optional ACME email cannot inject Caddyfile directives.
func ValidateACMEEmail(email string) error {
	e := strings.TrimSpace(email)
	if e == "" {
		return nil
	}
	if strings.ContainsAny(e, " \t\r\n{}#;\"'`") {
		return fmt.Errorf("ACME email contains invalid characters")
	}
	addr, err := mail.ParseAddress(e)
	if err != nil || addr.Address != e || !strings.Contains(addr.Address, "@") {
		return fmt.Errorf("invalid ACME email %q", email)
	}
	return nil
}

// RenderCaddyfile renders a deterministic Caddyfile from IngressConfig and managed Routes.
func RenderCaddyfile(cfg *db.IngressConfig, routes []db.Route) string {
	var b strings.Builder
	b.WriteString("# Managed by Stello. Global and custom sections can be edited in Settings -> Ingress.\n\n")

	globalLines := buildGlobalLines(cfg)
	if len(globalLines) > 0 {
		b.WriteString("{\n")
		for _, line := range globalLines {
			b.WriteString("\t")
			b.WriteString(line)
			b.WriteByte('\n')
		}
		b.WriteString("}\n\n")
	}

	wroteBlock := false
	dash := strings.TrimSpace(cfg.DashboardDomain)
	if dash != "" {
		b.WriteString("# Stello dashboard\n")
		b.WriteString(dash)
		b.WriteString(" {\n\treverse_proxy unix/")
		b.WriteString(containerSocketPath)
		b.WriteString("\n}\n\n")
		wroteBlock = true
	}

	for _, rt := range routes {
		alias := ServiceAlias(rt.ProjectSlug, rt.ServiceName)
		b.WriteString(fmt.Sprintf("# Project: %s (%s:%d)\n", rt.ProjectSlug, rt.ServiceName, rt.TargetPort))
		b.WriteString(strings.TrimSpace(rt.Domain))
		b.WriteString(" {\n")
		b.WriteString(fmt.Sprintf("\treverse_proxy %s:%d\n", alias, rt.TargetPort))
		for _, line := range nonEmptyLines(rt.CustomDirectives) {
			b.WriteString("\t")
			b.WriteString(line)
			b.WriteByte('\n')
		}
		b.WriteString("}\n\n")
		wroteBlock = true
	}

	rawBlocks := strings.TrimSpace(cfg.CustomRaw)
	if rawBlocks != "" {
		b.WriteString("# Custom Caddyfile blocks\n")
		b.WriteString(rawBlocks)
		b.WriteString("\n\n")
		wroteBlock = true
	}

	if !wroteBlock {
		b.WriteString(":80 {\n\trespond \"Stello ingress active — add domains in the dashboard.\" 200\n}\n")
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

func buildGlobalLines(cfg *db.IngressConfig) []string {
	var lines []string
	if email := strings.TrimSpace(cfg.ACMEEmail); email != "" && ValidateACMEEmail(email) == nil {
		lines = append(lines, "email "+email)
	}
	lines = append(lines, nonEmptyLines(cfg.CustomGlobal)...)
	return lines
}

func nonEmptyLines(raw string) []string {
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		out = append(out, strings.TrimRight(line, " \t"))
	}
	return out
}

func (m *Manager) EnsureNetwork(ctx context.Context) error {
	if err := exec.CommandContext(ctx, "docker", "network", "inspect", NetworkName).Run(); err == nil {
		return nil
	}
	out, err := exec.CommandContext(ctx, "docker", "network", "create", NetworkName).CombinedOutput()
	if err != nil {
		return fmt.Errorf("create network %s: %s", NetworkName, strings.TrimSpace(string(out)))
	}
	return nil
}

// Apply writes, validates, and loads/reloads Caddyfile when enabled, or stops Caddy when disabled.
func (m *Manager) Apply(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	cfg, err := m.db.GetIngressConfig()
	if err != nil {
		return err
	}
	if !cfg.Enabled {
		return m.stopLocked(ctx)
	}

	routes, err := m.db.ListAllRoutes()
	if err != nil {
		return err
	}

	caddyDir := m.CaddyDir()
	confSub := m.ConfDir()
	runSub := m.RunDir()
	wwwSub := m.WWWDir()
	dataSub := filepath.Join(caddyDir, "data")
	cfgSub := filepath.Join(caddyDir, "config")
	for _, dir := range []string{caddyDir, confSub, runSub, wwwSub, dataSub, cfgSub} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create caddy dir %s: %w", dir, err)
		}
		_ = os.Chmod(dir, 0o755)
	}

	if err := m.EnsureNetwork(ctx); err != nil {
		return err
	}

	rendered := RenderCaddyfile(cfg, routes)
	tmpPath := filepath.Join(confSub, "Caddyfile.tmp")
	finalPath := filepath.Join(confSub, "Caddyfile")
	if err := os.WriteFile(tmpPath, []byte(rendered), 0o644); err != nil {
		return fmt.Errorf("write Caddyfile: %w", err)
	}
	_ = os.Chmod(tmpPath, 0o644)
	defer func() { _ = os.Remove(tmpPath) }()

	running := m.isRunning(ctx)
	isolatedMounts := running && m.hasMount(ctx, "/run/stello")
	var valOut []byte
	var valErr error
	if isolatedMounts {
		valOut, valErr = exec.CommandContext(ctx, "docker", "exec", ContainerName,
			"caddy", "validate", "--adapter", "caddyfile", "--config", "/etc/caddy/Caddyfile.tmp").CombinedOutput()
	} else {
		valOut, valErr = exec.CommandContext(ctx, "docker", "run", "--rm",
			"-v", confSub+":/etc/caddy:ro",
			"-v", wwwSub+":/srv/www:ro",
			CaddyImage, "caddy", "validate", "--adapter", "caddyfile", "--config", "/etc/caddy/Caddyfile.tmp").CombinedOutput()
	}
	if valErr != nil {
		msg := strings.TrimSpace(string(valOut))
		if msg == "" {
			msg = valErr.Error()
		}
		return fmt.Errorf("Caddyfile validation failed: %s", msg)
	}

	if err := os.Rename(tmpPath, finalPath); err != nil {
		return fmt.Errorf("activate Caddyfile: %w", err)
	}
	_ = os.Chmod(finalPath, 0o644)

	if isolatedMounts {
		out, err := exec.CommandContext(ctx, "docker", "exec", ContainerName,
			"caddy", "reload", "--adapter", "caddyfile", "--config", "/etc/caddy/Caddyfile").CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if msg == "" {
				msg = err.Error()
			}
			return fmt.Errorf("caddy reload failed: %s", msg)
		}
		return nil
	}

	// Remove any stopped stale container or pre-isolation container before starting fresh.
	_ = exec.CommandContext(ctx, "docker", "rm", "-f", ContainerName).Run()
	runArgs := []string{
		"run", "-d",
		"--name", ContainerName,
		"--restart", "unless-stopped",
		"--network", NetworkName,
		"--add-host", "host.docker.internal:host-gateway",
		"-p", "80:80",
		"-p", "443:443",
		"-p", "443:443/udp",
		"-v", confSub + ":/etc/caddy:ro",
		"-v", runSub + ":/run/stello",
		"-v", wwwSub + ":/srv/www:ro",
		"-v", dataSub + ":/data",
		"-v", cfgSub + ":/config",
		"--label", "stello.managed=true",
		"--label", "stello.role=ingress",
		CaddyImage,
		"caddy", "run", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile",
	}
	if out, err := exec.CommandContext(ctx, "docker", runArgs...).CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("start %s failed (ensure ports 80/443 are free): %s", ContainerName, msg)
	}
	return nil
}

func (m *Manager) ApplyIfEnabled(ctx context.Context) error {
	cfg, err := m.db.GetIngressConfig()
	if err != nil || !cfg.Enabled {
		return err
	}
	return m.Apply(ctx)
}

func (m *Manager) stopLocked(ctx context.Context) error {
	out, err := exec.CommandContext(ctx, "docker", "rm", "-f", ContainerName).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(strings.ToLower(msg), "no such container") {
			return nil
		}
		if msg == "" {
			return err
		}
		return fmt.Errorf("stop %s: %s", ContainerName, msg)
	}
	return nil
}

func (m *Manager) isRunning(ctx context.Context) bool {
	out, err := exec.CommandContext(ctx, "docker", "inspect", "--format", "{{.State.Running}}", ContainerName).Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

func (m *Manager) hasMount(ctx context.Context, dst string) bool {
	out, err := exec.CommandContext(ctx, "docker", "inspect", "--format", "{{range .Mounts}}{{.Destination}}\n{{end}}", ContainerName).Output()
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) == dst {
			return true
		}
	}
	return false
}

func (m *Manager) Status(ctx context.Context) Status {
	out, err := exec.CommandContext(ctx, "docker", "inspect", "--format", "{{.State.Status}}|{{.State.Error}}", ContainerName).CombinedOutput()
	if err != nil {
		msg := strings.ToLower(string(out))
		if strings.Contains(msg, "no such") {
			return Status{State: "not_created"}
		}
		return Status{State: "unknown", Detail: strings.TrimSpace(string(out))}
	}
	state, errMsg, _ := strings.Cut(strings.TrimSpace(string(out)), "|")
	switch state {
	case "running":
		return Status{State: "running", Detail: "running"}
	case "exited", "dead", "created", "paused":
		return Status{State: "stopped", Detail: errMsg}
	default:
		return Status{State: "unknown", Detail: state}
	}
}

func (m *Manager) Logs(ctx context.Context, tail int) (string, error) {
	if tail <= 0 || tail > 1000 {
		tail = 120
	}
	out, err := exec.CommandContext(ctx, "docker", "logs", "--tail", strconv.Itoa(tail), ContainerName).CombinedOutput()
	if err != nil && len(out) == 0 {
		return "", err
	}
	return string(out), nil
}
