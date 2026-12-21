package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Dovakiin0/Stello/v2/internal/db"
	"github.com/Dovakiin0/Stello/v2/internal/notify"
)

func (s *Server) handleNotificationsPage(w http.ResponseWriter, r *http.Request) {
	channels, err := s.db.ListNotificationChannels()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.render(w, r, "notifications.html", s.withShellData(r, "notifications", "Notifications — Stello", map[string]any{
		"Channels": channels,
	}))
}

func (s *Server) handleCreateNotification(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	chType := strings.TrimSpace(r.FormValue("type"))
	if name == "" {
		s.redirectWithFlash(w, r, "/notifications", "err", "Channel name is required.")
		return
	}

	var cfgBytes []byte
	switch chType {
	case "discord":
		url := strings.TrimSpace(r.FormValue("discord_webhook_url"))
		if url == "" {
			s.redirectWithFlash(w, r, "/notifications", "err", "Discord webhook URL is required.")
			return
		}
		if err := notify.ValidateDiscordWebhookURL(url); err != nil {
			s.redirectWithFlash(w, r, "/notifications", "err", err.Error())
			return
		}
		cfgBytes, _ = json.Marshal(notify.DiscordConfig{WebhookURL: url})
	case "telegram":
		token := strings.TrimSpace(r.FormValue("telegram_bot_token"))
		chatID := strings.TrimSpace(r.FormValue("telegram_chat_id"))
		if token == "" || chatID == "" {
			s.redirectWithFlash(w, r, "/notifications", "err", "Telegram bot token and chat ID are required.")
			return
		}
		if err := notify.ValidateTelegramToken(token); err != nil {
			s.redirectWithFlash(w, r, "/notifications", "err", err.Error())
			return
		}
		cfgBytes, _ = json.Marshal(notify.TelegramConfig{BotToken: token, ChatID: chatID})
	case "email":
		port, _ := strconv.Atoi(r.FormValue("smtp_port"))
		if port <= 0 {
			port = 587
		}
		cfg := notify.EmailConfig{
			Host:     strings.TrimSpace(r.FormValue("smtp_host")),
			Port:     port,
			Username: strings.TrimSpace(r.FormValue("smtp_username")),
			Password: r.FormValue("smtp_password"),
			From:     strings.TrimSpace(r.FormValue("smtp_from")),
			To:       strings.TrimSpace(r.FormValue("smtp_to")),
			TLS:      r.FormValue("smtp_tls") == "on",
		}
		if cfg.Host == "" || cfg.From == "" || cfg.To == "" || strings.ContainsAny(cfg.Host+cfg.From+cfg.To, "\r\n") {
			s.redirectWithFlash(w, r, "/notifications", "err", "Valid SMTP host, from, and to are required.")
			return
		}
		cfgBytes, _ = json.Marshal(cfg)
	default:
		s.redirectWithFlash(w, r, "/notifications", "err", "Unsupported channel type (choose Discord, Telegram, or Email).")
		return
	}

	if err := r.ParseForm(); err != nil {
		s.redirectWithFlash(w, r, "/notifications", "err", "Invalid form submission.")
		return
	}
	events := r.Form["events"]
	if len(events) == 0 {
		events = []string{"deploy_succeeded", "deploy_failed"}
	}

	enc, err := s.vault.Encrypt(string(cfgBytes))
	if err != nil {
		s.redirectWithFlash(w, r, "/notifications", "err", "Failed to encrypt channel config.")
		return
	}

	ch := &db.NotificationChannel{
		Name:      name,
		Type:      chType,
		ConfigEnc: enc,
		Events:    strings.Join(events, ","),
		Enabled:   true,
	}
	if _, err := s.db.CreateNotificationChannel(ch); err != nil {
		s.redirectWithFlash(w, r, "/notifications", "err", err.Error())
		return
	}
	s.redirectWithFlash(w, r, "/notifications", "ok", "Notification channel added.")
}

func (s *Server) handleToggleNotification(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.db.ToggleNotificationChannel(id); err != nil {
		s.redirectWithFlash(w, r, "/notifications", "err", err.Error())
		return
	}
	s.redirectWithFlash(w, r, "/notifications", "ok", "Channel updated.")
}

func (s *Server) handleDeleteNotification(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.db.DeleteNotificationChannel(id); err != nil {
		s.redirectWithFlash(w, r, "/notifications", "err", err.Error())
		return
	}
	s.redirectWithFlash(w, r, "/notifications", "ok", "Channel deleted.")
}

func (s *Server) handleTestNotification(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ch, err := s.db.GetNotificationChannel(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	cfgJSON, err := s.vault.Decrypt(ch.ConfigEnc)
	if err != nil {
		s.redirectWithFlash(w, r, "/notifications", "err", "Failed to decrypt config.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	if err := s.notifier.SendTest(ctx, ch.Type, cfgJSON); err != nil {
		s.redirectWithFlash(w, r, "/notifications", "err", "Test failed: "+err.Error())
		return
	}
	s.redirectWithFlash(w, r, "/notifications", "ok", "Test notification sent to "+ch.Name+".")
}
