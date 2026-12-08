package ingress

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var cloudflareAPIBase = "https://api.cloudflare.com/client/v4"

type cfResponse struct {
	Success bool      `json:"success"`
	Errors  []cfError `json:"errors"`
}

type cfError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (r cfResponse) errString() string {
	var parts []string
	for _, e := range r.Errors {
		if e.Message != "" {
			parts = append(parts, e.Message)
		}
	}
	if len(parts) == 0 {
		return "unknown Cloudflare API error"
	}
	return strings.Join(parts, "; ")
}

func cfDoJSON(ctx context.Context, method, path, token string, body any, dst any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, method, strings.TrimRight(cloudflareAPIBase, "/")+path, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	req.Header.Set("Content-Type", "application/json")

	resp, err := (&http.Client{Timeout: 12 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	var status cfResponse
	_ = json.Unmarshal(raw, &status)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !status.Success {
		return fmt.Errorf("cloudflare %s %s (HTTP %d): %s", method, path, resp.StatusCode, status.errString())
	}
	if dst != nil {
		if err := json.Unmarshal(raw, dst); err != nil {
			return fmt.Errorf("decode cloudflare response: %w", err)
		}
	}
	return nil
}

// LookupZoneID resolves the Cloudflare Zone ID for a root domain (e.g. example.com).
func LookupZoneID(ctx context.Context, token, domain string) (string, error) {
	q := url.Values{}
	q.Set("name", strings.ToLower(strings.TrimSpace(domain)))
	q.Set("status", "active")

	var out struct {
		Result []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"result"`
	}
	if err := cfDoJSON(ctx, http.MethodGet, "/zones?"+q.Encode(), token, nil, &out); err != nil {
		return "", err
	}
	if len(out.Result) == 0 {
		return "", fmt.Errorf("no active Cloudflare zone found for %q (check domain spelling and API token Zone:Read / Zone:DNS:Edit permissions)", domain)
	}
	return out.Result[0].ID, nil
}

// UpsertARecord creates or updates an A record for fqdn -> ip inside zoneID.
func UpsertARecord(ctx context.Context, token, zoneID, fqdn, ip string, proxied bool) (recordID string, created bool, err error) {
	fqdn = strings.ToLower(strings.TrimSpace(fqdn))
	q := url.Values{}
	q.Set("type", "A")
	q.Set("name", fqdn)

	var listOut struct {
		Result []struct {
			ID string `json:"id"`
		} `json:"result"`
	}
	if err := cfDoJSON(ctx, http.MethodGet, "/zones/"+url.PathEscape(zoneID)+"/dns_records?"+q.Encode(), token, nil, &listOut); err != nil {
		return "", false, err
	}

	payload := map[string]any{
		"type":    "A",
		"name":    fqdn,
		"content": ip,
		"ttl":     1,
		"proxied": proxied,
	}

	var saveOut struct {
		Result struct {
			ID string `json:"id"`
		} `json:"result"`
	}
	if len(listOut.Result) > 0 {
		recID := listOut.Result[0].ID
		if err := cfDoJSON(ctx, http.MethodPut, "/zones/"+url.PathEscape(zoneID)+"/dns_records/"+url.PathEscape(recID), token, payload, &saveOut); err != nil {
			return "", false, err
		}
		if saveOut.Result.ID == "" {
			saveOut.Result.ID = recID
		}
		return saveOut.Result.ID, false, nil
	}

	if err := cfDoJSON(ctx, http.MethodPost, "/zones/"+url.PathEscape(zoneID)+"/dns_records", token, payload, &saveOut); err != nil {
		return "", false, err
	}
	return saveOut.Result.ID, true, nil
}

// DeleteRecord removes a DNS record by ID from a Cloudflare zone.
func DeleteRecord(ctx context.Context, token, zoneID, recordID string) error {
	if zoneID == "" || recordID == "" {
		return nil
	}
	return cfDoJSON(ctx, http.MethodDelete, "/zones/"+url.PathEscape(zoneID)+"/dns_records/"+url.PathEscape(recordID), token, nil, nil)
}

// DetectPublicIP discovers the server's public IPv4 address for automatic A-record creation.
func DetectPublicIP(ctx context.Context) (string, error) {
	endpoints := []string{
		"https://api.ipify.org",
		"https://ifconfig.me/ip",
	}
	client := &http.Client{Timeout: 3 * time.Second}
	for _, ep := range endpoints {
		reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, ep, nil)
		if err != nil {
			cancel()
			continue
		}
		req.Header.Set("User-Agent", "stello-dns-check")
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 128))
		_ = resp.Body.Close()
		cancel()

		s := strings.TrimSpace(string(raw))
		if ip := net.ParseIP(s); ip != nil && ip.To4() != nil {
			return ip.To4().String(), nil
		}
	}
	return "", fmt.Errorf("could not auto-detect server IPv4 address; enter Target IP manually")
}
