package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"stello/internal/crypto"
	"stello/internal/db"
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
