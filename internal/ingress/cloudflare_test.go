package ingress

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCloudflareClientOperations(t *testing.T) {
	existing := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer cf-tok" {
			http.Error(w, `{"success":false,"errors":[{"message":"unauthorized"}]}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/zones":
			_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"zone123","name":"example.com"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone123/dns_records":
			if !existing {
				_, _ = w.Write([]byte(`{"success":true,"result":[]}`))
			} else {
				_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"rec456"}]}`))
			}
		case r.Method == http.MethodPost && r.URL.Path == "/zones/zone123/dns_records":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["name"] != "api.example.com" || body["content"] != "203.0.113.10" {
				t.Fatalf("unexpected POST payload: %+v", body)
			}
			existing = true
			_, _ = w.Write([]byte(`{"success":true,"result":{"id":"rec456"}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/zones/zone123/dns_records/rec456":
			_, _ = w.Write([]byte(`{"success":true,"result":{"id":"rec456"}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/zones/zone123/dns_records/rec456":
			_, _ = w.Write([]byte(`{"success":true,"result":{"id":"rec456"}}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer ts.Close()

	origBase := cloudflareAPIBase
	cloudflareAPIBase = ts.URL
	defer func() { cloudflareAPIBase = origBase }()

	ctx := context.Background()
	zoneID, err := LookupZoneID(ctx, "cf-tok", "example.com")
	if err != nil || zoneID != "zone123" {
		t.Fatalf("LookupZoneID: zone=%q err=%v", zoneID, err)
	}

	recID, created, err := UpsertARecord(ctx, "cf-tok", zoneID, "api.example.com", "203.0.113.10", false)
	if err != nil || !created || recID != "rec456" {
		t.Fatalf("UpsertARecord create: id=%q created=%v err=%v", recID, created, err)
	}

	recID2, created2, err := UpsertARecord(ctx, "cf-tok", zoneID, "api.example.com", "203.0.113.10", true)
	if err != nil || created2 || recID2 != "rec456" {
		t.Fatalf("UpsertARecord update: id=%q created=%v err=%v", recID2, created2, err)
	}

	if err := DeleteRecord(ctx, "cf-tok", zoneID, recID); err != nil {
		t.Fatalf("DeleteRecord: %v", err)
	}
}
