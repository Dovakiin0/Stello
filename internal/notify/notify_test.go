package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dovakiin0/Stello/v2/internal/crypto"
	"github.com/Dovakiin0/Stello/v2/internal/db"
)

func TestDiscordAndTelegramSend(t *testing.T) {
	var discordBody string
	discordSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		discordBody = string(b)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer discordSrv.Close()

	var tgPath, tgBody string
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tgPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		tgBody = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer tgSrv.Close()

	d, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	v, err := crypto.LoadOrCreateVault(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}

	n := NewNotifier(d, v)
	n.telegramBaseURL = tgSrv.URL
	n.skipURLValidation = true

	dcCfg, _ := json.Marshal(DiscordConfig{WebhookURL: discordSrv.URL})
	if err := n.SendTest(context.Background(), "discord", string(dcCfg)); err != nil {
		t.Fatalf("discord SendTest: %v", err)
	}
	if !strings.Contains(discordBody, "Deployment Succeeded") || !strings.Contains(discordBody, "stello-test") {
		t.Fatalf("unexpected discord payload: %s", discordBody)
	}

	tgCfg, _ := json.Marshal(TelegramConfig{BotToken: "123:ABC", ChatID: "-100999"})
	if err := n.SendTest(context.Background(), "telegram", string(tgCfg)); err != nil {
		t.Fatalf("telegram SendTest: %v", err)
	}
	if tgPath != "/bot123:ABC/sendMessage" || !strings.Contains(tgBody, "-100999") {
		t.Fatalf("unexpected telegram request path=%q body=%s", tgPath, tgBody)
	}
}

func TestNotificationValidationAndRedaction(t *testing.T) {
	if err := ValidateDiscordWebhookURL("https://discord.com/api/webhooks/123456/secret-tok"); err != nil {
		t.Fatalf("expected valid discord webhook URL, got %v", err)
	}
	for _, bad := range []string{
		"http://discord.com/api/webhooks/1/2",
		"http://169.254.169.254/latest/meta-data",
		"https://evil.com/api/webhooks/1/2",
		"https://discord.com/api/v10/users/@me",
	} {
		if err := ValidateDiscordWebhookURL(bad); err == nil {
			t.Errorf("expected ValidateDiscordWebhookURL to reject %q", bad)
		}
	}

	if err := ValidateTelegramToken("123456:AAH_test-token"); err != nil {
		t.Fatalf("expected valid telegram token, got %v", err)
	}
	for _, bad := range []string{"../admin", "123:abc?foo=bar", "123:abc#frag", "badtoken"} {
		if err := ValidateTelegramToken(bad); err == nil {
			t.Errorf("expected ValidateTelegramToken to reject %q", bad)
		}
	}

	n := NewNotifier(nil, nil)
	err := n.postJSON(context.Background(), "http://127.0.0.1:1/bot999:SUPER_SECRET_BOT_TOKEN/sendMessage", map[string]string{"ok": "1"})
	if err == nil {
		t.Fatal("expected dial error")
	}
	if strings.Contains(err.Error(), "SUPER_SECRET_BOT_TOKEN") {
		t.Fatalf("postJSON leaked bot token in error: %v", err)
	}
}
