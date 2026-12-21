package notify

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Dovakiin0/Stello/v2/internal/crypto"
	"github.com/Dovakiin0/Stello/v2/internal/db"
)

type Event struct {
	Type          string // deploy_succeeded | deploy_failed | drift_detected
	ProjectName   string
	ProjectSlug   string
	TriggerType   string
	TriggerDetail string
	CommitSHA     string
	Duration      time.Duration
	ErrorSnippet  string
}

type DiscordConfig struct {
	WebhookURL string `json:"webhook_url"`
}

type TelegramConfig struct {
	BotToken string `json:"bot_token"`
	ChatID   string `json:"chat_id"`
}

type EmailConfig struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
	From     string `json:"from"`
	To       string `json:"to"`
	TLS      bool   `json:"tls"` // implicit TLS (e.g., port 465); false uses STARTTLS if supported
}

type Notifier struct {
	db                *db.DB
	vault             *crypto.Vault
	httpClient        *http.Client
	telegramBaseURL   string
	skipURLValidation bool
}

var (
	telegramTokenRe = regexp.MustCompile(`^[0-9]{1,15}:[A-Za-z0-9_-]{3,128}$`)
	discordHosts    = map[string]bool{
		"discord.com":        true,
		"discordapp.com":     true,
		"ptb.discord.com":    true,
		"canary.discord.com": true,
	}
)

// ValidateDiscordWebhookURL enforces HTTPS and official Discord webhook hosts to block SSRF.
func ValidateDiscordWebhookURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("invalid Discord webhook URL")
	}
	if !strings.EqualFold(u.Scheme, "https") || u.User != nil {
		return fmt.Errorf("Discord webhook URL must use https:// without userinfo")
	}
	host := strings.ToLower(u.Hostname())
	if !discordHosts[host] || (u.Port() != "" && u.Port() != "443") {
		return fmt.Errorf("Discord webhook host must be discord.com or discordapp.com")
	}
	if !strings.HasPrefix(u.Path, "/api/webhooks/") {
		return fmt.Errorf("Discord webhook URL must target /api/webhooks/")
	}
	return nil
}

// ValidateTelegramToken verifies bot_id:secret format and rejects URL/path separators.
func ValidateTelegramToken(token string) error {
	if !telegramTokenRe.MatchString(strings.TrimSpace(token)) {
		return fmt.Errorf("invalid Telegram bot token format")
	}
	return nil
}

func sanitizeHeaderValue(s string) string {
	r := strings.NewReplacer("\r", "", "\n", "")
	return strings.TrimSpace(r.Replace(s))
}

func NewNotifier(d *db.DB, v *crypto.Vault) *Notifier {
	return &Notifier{
		db:              d,
		vault:           v,
		httpClient:      &http.Client{Timeout: 10 * time.Second},
		telegramBaseURL: "https://api.telegram.org",
	}
}

func (n *Notifier) Dispatch(ctx context.Context, ev Event) {
	channels, err := n.db.ListNotificationChannels()
	if err != nil {
		log.Printf("notify: list channels: %v", err)
		return
	}
	for _, ch := range channels {
		if !ch.Enabled || !eventSubscribed(ch.Events, ev.Type) {
			continue
		}
		ch := ch
		go func() {
			sendCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			cfgJSON, err := n.vault.Decrypt(ch.ConfigEnc)
			if err != nil {
				log.Printf("notify: decrypt channel %d (%s): %v", ch.ID, ch.Name, err)
				return
			}
			if err := n.send(sendCtx, ch.Type, cfgJSON, ev); err != nil {
				log.Printf("notify: send %s (%s): %v", ch.Type, ch.Name, err)
			}
		}()
	}
}

func (n *Notifier) SendTest(ctx context.Context, chType, cfgJSON string) error {
	ev := Event{
		Type:          "deploy_succeeded",
		ProjectName:   "stello-test",
		ProjectSlug:   "stello-test",
		TriggerType:   "manual",
		TriggerDetail: "test notification from Stello dashboard",
		CommitSHA:     "0000000",
		Duration:      1200 * time.Millisecond,
	}
	return n.send(ctx, chType, cfgJSON, ev)
}

func (n *Notifier) send(ctx context.Context, chType, cfgJSON string, ev Event) error {
	switch chType {
	case "discord":
		var cfg DiscordConfig
		if err := json.Unmarshal([]byte(cfgJSON), &cfg); err != nil {
			return err
		}
		return n.sendDiscord(ctx, cfg, ev)
	case "telegram":
		var cfg TelegramConfig
		if err := json.Unmarshal([]byte(cfgJSON), &cfg); err != nil {
			return err
		}
		return n.sendTelegram(ctx, cfg, ev)
	case "email":
		var cfg EmailConfig
		if err := json.Unmarshal([]byte(cfgJSON), &cfg); err != nil {
			return err
		}
		return sendEmail(cfg, ev)
	default:
		return fmt.Errorf("unsupported notification channel type %q", chType)
	}
}

func (n *Notifier) sendDiscord(ctx context.Context, cfg DiscordConfig, ev Event) error {
	if strings.TrimSpace(cfg.WebhookURL) == "" {
		return fmt.Errorf("discord webhook_url is required")
	}
	if !n.skipURLValidation {
		if err := ValidateDiscordWebhookURL(cfg.WebhookURL); err != nil {
			return err
		}
	}
	title, color := eventTitleAndColor(ev.Type)
	fields := []map[string]any{
		{"name": "Project", "value": ev.ProjectName, "inline": true},
		{"name": "Trigger", "value": formatTrigger(ev), "inline": true},
	}
	if ev.CommitSHA != "" {
		fields = append(fields, map[string]any{"name": "Commit", "value": shortSHA(ev.CommitSHA), "inline": true})
	}
	if ev.Duration > 0 {
		fields = append(fields, map[string]any{"name": "Duration", "value": ev.Duration.Round(100 * time.Millisecond).String(), "inline": true})
	}
	desc := ""
	if ev.ErrorSnippet != "" {
		desc = "```\n" + truncate(ev.ErrorSnippet, 1200) + "\n```"
	}

	payload := map[string]any{
		"username": "Stello",
		"embeds": []map[string]any{{
			"title":       title,
			"description": desc,
			"color":       color,
			"fields":      fields,
			"timestamp":   time.Now().UTC().Format(time.RFC3339),
		}},
	}
	return n.postJSON(ctx, cfg.WebhookURL, payload)
}

func (n *Notifier) sendTelegram(ctx context.Context, cfg TelegramConfig, ev Event) error {
	if strings.TrimSpace(cfg.BotToken) == "" || strings.TrimSpace(cfg.ChatID) == "" {
		return fmt.Errorf("telegram bot_token and chat_id are required")
	}
	if err := ValidateTelegramToken(cfg.BotToken); err != nil {
		return err
	}
	title, _ := eventTitleAndColor(ev.Type)
	var sb strings.Builder
	fmt.Fprintf(&sb, "<b>%s</b>\n", html.EscapeString(title))
	fmt.Fprintf(&sb, "<b>Project:</b> <code>%s</code>\n", html.EscapeString(ev.ProjectName))
	fmt.Fprintf(&sb, "<b>Trigger:</b> %s\n", html.EscapeString(formatTrigger(ev)))
	if ev.CommitSHA != "" {
		fmt.Fprintf(&sb, "<b>Commit:</b> <code>%s</code>\n", html.EscapeString(shortSHA(ev.CommitSHA)))
	}
	if ev.Duration > 0 {
		fmt.Fprintf(&sb, "<b>Duration:</b> %s\n", html.EscapeString(ev.Duration.Round(100*time.Millisecond).String()))
	}
	if ev.ErrorSnippet != "" {
		fmt.Fprintf(&sb, "<pre>%s</pre>", html.EscapeString(truncate(ev.ErrorSnippet, 1200)))
	}

	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", strings.TrimRight(n.telegramBaseURL, "/"), cfg.BotToken)
	payload := map[string]any{
		"chat_id":    cfg.ChatID,
		"text":       sb.String(),
		"parse_mode": "HTML",
	}
	return n.postJSON(ctx, endpoint, payload)
}

func sendEmail(cfg EmailConfig, ev Event) error {
	from := sanitizeHeaderValue(cfg.From)
	if strings.ContainsAny(cfg.Host, "\r\n") || cfg.Host == "" || cfg.Port <= 0 || from == "" || cfg.To == "" {
		return fmt.Errorf("email host, port, from, and to are required")
	}
	title, _ := eventTitleAndColor(ev.Type)
	subject := sanitizeHeaderValue(fmt.Sprintf("[Stello] %s — %s", title, ev.ProjectName))

	var body strings.Builder
	fmt.Fprintf(&body, "Status:  %s\n", title)
	fmt.Fprintf(&body, "Project: %s\n", ev.ProjectName)
	fmt.Fprintf(&body, "Trigger: %s\n", formatTrigger(ev))
	if ev.CommitSHA != "" {
		fmt.Fprintf(&body, "Commit:  %s\n", shortSHA(ev.CommitSHA))
	}
	if ev.Duration > 0 {
		fmt.Fprintf(&body, "Duration: %s\n", ev.Duration.Round(100*time.Millisecond))
	}
	if ev.ErrorSnippet != "" {
		fmt.Fprintf(&body, "\nLog tail:\n%s\n", truncate(ev.ErrorSnippet, 2000))
	}

	rawRecipients := splitRecipients(cfg.To)
	recipients := make([]string, 0, len(rawRecipients))
	for _, rcpt := range rawRecipients {
		if cleaned := sanitizeHeaderValue(rcpt); cleaned != "" {
			recipients = append(recipients, cleaned)
		}
	}
	if len(recipients) == 0 {
		return fmt.Errorf("at least one recipient email is required")
	}
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s",
		from, strings.Join(recipients, ", "), subject, body.String())

	addr := net.JoinHostPort(cfg.Host, fmt.Sprintf("%d", cfg.Port))
	var auth smtp.Auth
	if cfg.Username != "" {
		auth = smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)
	}

	if cfg.TLS {
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 10 * time.Second}, "tcp", addr, &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12})
		if err != nil {
			return err
		}
		client, err := smtp.NewClient(conn, cfg.Host)
		if err != nil {
			_ = conn.Close()
			return err
		}
		defer func() { _ = client.Quit() }()
		if auth != nil {
			if err := client.Auth(auth); err != nil {
				return err
			}
		}
		if err := client.Mail(from); err != nil {
			return err
		}
		for _, r := range recipients {
			if err := client.Rcpt(r); err != nil {
				return err
			}
		}
		w, err := client.Data()
		if err != nil {
			return err
		}
		if _, err := io.WriteString(w, msg); err != nil {
			_ = w.Close()
			return err
		}
		return w.Close()
	}

	return smtp.SendMail(addr, auth, from, recipients, []byte(msg))
}

func (n *Notifier) postJSON(ctx context.Context, rawURL string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.httpClient.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			return fmt.Errorf("%s request failed: %w", ue.Op, ue.Err)
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

func eventSubscribed(eventsCSV, target string) bool {
	for _, part := range strings.Split(eventsCSV, ",") {
		if strings.TrimSpace(part) == target {
			return true
		}
	}
	return false
}

func eventTitleAndColor(evType string) (string, int) {
	switch evType {
	case "deploy_succeeded":
		return "Deployment Succeeded", 0x22c55e
	case "deploy_failed":
		return "Deployment Failed", 0xef4444
	case "drift_detected":
		return "OutOfSync Detected", 0xf59e0b
	default:
		return evType, 0x3b82f6
	}
}

func formatTrigger(ev Event) string {
	if ev.TriggerDetail != "" {
		return ev.TriggerType + " (" + ev.TriggerDetail + ")"
	}
	return ev.TriggerType
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return "...\n" + s[len(s)-max:]
}

func splitRecipients(csv string) []string {
	var out []string
	for _, part := range strings.Split(csv, ",") {
		if t := strings.TrimSpace(part); t != "" {
			out = append(out, t)
		}
	}
	return out
}
