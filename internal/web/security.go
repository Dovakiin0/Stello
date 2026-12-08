package web

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const contentSecurityPolicy = "default-src 'self'; " +
	"script-src 'self' 'unsafe-inline'; " +
	"style-src 'self' 'unsafe-inline' https://fonts.googleapis.com; " +
	"font-src 'self' https://fonts.gstatic.com; " +
	"img-src 'self' data:; " +
	"connect-src 'self'; " +
	"frame-ancestors 'none'; " +
	"base-uri 'self'; " +
	"form-action 'self'"

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		if s.isHTTPS(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

func limitBody(maxBytes int64, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
		}
		next.ServeHTTP(w, r)
	})
}

type rateLimiter struct {
	mu     sync.Mutex
	window time.Duration
	max    int
	hits   map[string][]time.Time
}

func newRateLimiter(max int, window time.Duration) *rateLimiter {
	return &rateLimiter{
		window: window,
		max:    max,
		hits:   make(map[string][]time.Time),
	}
}

func (rl *rateLimiter) Allow(key string) (bool, time.Duration) {
	now := time.Now()
	cutoff := now.Add(-rl.window)

	rl.mu.Lock()
	defer rl.mu.Unlock()

	var valid []time.Time
	for _, ts := range rl.hits[key] {
		if ts.After(cutoff) {
			valid = append(valid, ts)
		}
	}
	if len(valid) >= rl.max {
		rl.hits[key] = valid
		retry := valid[0].Add(rl.window).Sub(now)
		if retry < time.Second {
			retry = time.Second
		}
		return false, retry
	}

	if len(rl.hits) > 2048 {
		for k, stamps := range rl.hits {
			if len(stamps) == 0 || !stamps[len(stamps)-1].After(cutoff) {
				delete(rl.hits, k)
			}
		}
	}

	rl.hits[key] = append(valid, now)
	return true, 0
}

func (rl *rateLimiter) Reset(key string) {
	rl.mu.Lock()
	delete(rl.hits, key)
	rl.mu.Unlock()
}

type replayCache struct {
	mu         sync.Mutex
	ttl        time.Duration
	maxEntries int
	seen       map[string]time.Time
}

func newReplayCache(ttl time.Duration, maxEntries int) *replayCache {
	return &replayCache{
		ttl:        ttl,
		maxEntries: maxEntries,
		seen:       make(map[string]time.Time),
	}
}

// CheckAndMark returns true if id was already seen and has not expired.
func (rc *replayCache) CheckAndMark(id string) bool {
	now := time.Now()

	rc.mu.Lock()
	defer rc.mu.Unlock()

	if exp, ok := rc.seen[id]; ok && exp.After(now) {
		return true
	}

	for k, exp := range rc.seen {
		if !exp.After(now) {
			delete(rc.seen, k)
		}
	}

	if len(rc.seen) >= rc.maxEntries {
		var oldestKey string
		var oldestExp time.Time
		first := true
		for k, exp := range rc.seen {
			if first || exp.Before(oldestExp) {
				oldestKey = k
				oldestExp = exp
				first = false
			}
		}
		if oldestKey != "" {
			delete(rc.seen, oldestKey)
		}
	}

	rc.seen[id] = now.Add(rc.ttl)
	return false
}

func (s *Server) isTrustedProxy(r *http.Request) bool {
	if s.cfg.TrustProxy || r.RemoteAddr == "@" {
		return true
	}
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && ip.IsLoopback()
}

func (s *Server) isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if s.isTrustedProxy(r) && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		return true
	}
	return false
}

func (s *Server) clientIP(r *http.Request) string {
	host := strings.TrimSpace(r.RemoteAddr)
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		host = h
	}
	if s.isTrustedProxy(r) {
		// Scan right-to-left so client-supplied left-hand entries cannot spoof the peer appended by the trusted proxy.
		xffHeaders := r.Header.Values("X-Forwarded-For")
		for h := len(xffHeaders) - 1; h >= 0; h-- {
			parts := strings.Split(xffHeaders[h], ",")
			for i := len(parts) - 1; i >= 0; i-- {
				cand := strings.TrimSpace(parts[i])
				if ip := net.ParseIP(cand); ip != nil {
					return ip.String()
				}
			}
		}
		if xrip := strings.TrimSpace(r.Header.Get("X-Real-IP")); xrip != "" {
			if ip := net.ParseIP(xrip); ip != nil {
				return ip.String()
			}
		}
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return host
}
