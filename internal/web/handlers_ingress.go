package web

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Dovakiin0/Stello/v2/internal/db"
	"github.com/Dovakiin0/Stello/v2/internal/ingress"
	"github.com/Dovakiin0/Stello/v2/internal/reconciler"
)

var routeServiceRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func (s *Server) handleDomainsPage(w http.ResponseWriter, r *http.Request) {
	baseDomains, _ := s.db.ListBaseDomains()
	routes, _ := s.db.ListAllRoutes()
	ingCfg, _ := s.db.GetIngressConfig()
	if ingCfg == nil {
		ingCfg = &db.IngressConfig{}
	}
	ingStatus := ingress.Status{State: "not_created"}
	if s.ingress != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		ingStatus = s.ingress.Status(ctx)
	}
	s.render(w, r, "domains.html", s.withShellData(r, "domains", "Domains — Stello", map[string]any{
		"BaseDomains":   baseDomains,
		"Routes":        routes,
		"Ingress":       ingCfg,
		"IngressStatus": ingStatus,
	}))
}

func (s *Server) handleCreateBaseDomain(w http.ResponseWriter, r *http.Request) {
	domain := strings.ToLower(strings.TrimSpace(r.FormValue("domain")))
	provider := strings.TrimSpace(r.FormValue("provider"))
	if provider != "cloudflare" {
		provider = "manual"
	}
	if err := ingress.ValidateDomain(domain); err != nil {
		s.redirectWithFlash(w, r, "/domains", "err", err.Error())
		return
	}

	var tokenEnc, zoneID, targetIP string
	proxied := r.FormValue("proxied") == "on"
	if provider == "cloudflare" {
		token := strings.TrimSpace(r.FormValue("cf_api_token"))
		if token == "" {
			s.redirectWithFlash(w, r, "/domains", "err", "Cloudflare API token is required for Cloudflare DNS.")
			return
		}
		targetIP = strings.TrimSpace(r.FormValue("target_ip"))
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()

		var err error
		zoneID, err = ingress.LookupZoneID(ctx, token, domain)
		if err != nil {
			s.redirectWithFlash(w, r, "/domains", "err", err.Error())
			return
		}
		if targetIP != "" {
			parsed := net.ParseIP(targetIP)
			if parsed == nil || parsed.To4() == nil {
				s.redirectWithFlash(w, r, "/domains", "err", "Target IP must be a valid IPv4 address (or leave blank to auto-detect).")
				return
			}
			targetIP = parsed.To4().String()
		} else {
			ip, err := ingress.DetectPublicIP(ctx)
			if err != nil {
				s.redirectWithFlash(w, r, "/domains", "err", err.Error())
				return
			}
			targetIP = ip
		}
		tokenEnc, err = s.vault.Encrypt(token)
		if err != nil {
			s.redirectWithFlash(w, r, "/domains", "err", "Failed to encrypt Cloudflare API token.")
			return
		}
	}

	bd := &db.BaseDomain{
		Domain:        domain,
		Provider:      provider,
		CFAPITokenEnc: tokenEnc,
		CFZoneID:      zoneID,
		TargetIP:      targetIP,
		Proxied:       proxied,
	}
	if _, err := s.db.CreateBaseDomain(bd); err != nil {
		s.redirectWithFlash(w, r, "/domains", "err", "Failed to save base domain: "+err.Error())
		return
	}
	if provider == "cloudflare" {
		s.redirectWithFlash(w, r, "/domains", "ok", fmt.Sprintf("Added %s with Cloudflare auto-DNS (IP %s).", domain, targetIP))
		return
	}
	s.redirectWithFlash(w, r, "/domains", "ok", fmt.Sprintf("Added base domain %s.", domain))
}

func (s *Server) handleDeleteBaseDomain(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.db.DeleteBaseDomain(id); err != nil {
		s.redirectWithFlash(w, r, "/domains", "err", err.Error())
		return
	}
	s.redirectWithFlash(w, r, "/domains", "ok", "Base domain removed.")
}

func (s *Server) handleSaveIngress(w http.ResponseWriter, r *http.Request) {
	if s.ingress == nil {
		s.redirectWithFlash(w, r, "/settings#ingress", "err", "Ingress manager is not configured.")
		return
	}

	prev, err := s.db.GetIngressConfig()
	if err != nil {
		s.redirectWithFlash(w, r, "/settings#ingress", "err", err.Error())
		return
	}

	dashDomain := strings.ToLower(strings.TrimSpace(r.FormValue("dashboard_domain")))
	if dashDomain != "" {
		if err := ingress.ValidateDomain(dashDomain); err != nil {
			s.redirectWithFlash(w, r, "/settings#ingress", "err", err.Error())
			return
		}
	}

	acmeEmail := strings.TrimSpace(r.FormValue("acme_email"))
	if err := ingress.ValidateACMEEmail(acmeEmail); err != nil {
		s.redirectWithFlash(w, r, "/settings#ingress", "err", err.Error())
		return
	}

	next := &db.IngressConfig{
		Enabled:         r.FormValue("enabled") == "on",
		DashboardDomain: dashDomain,
		ACMEEmail:       acmeEmail,
		CustomGlobal:    r.FormValue("custom_global"),
		CustomRaw:       r.FormValue("custom_raw"),
	}
	if err := s.db.SaveIngressConfig(next); err != nil {
		s.redirectWithFlash(w, r, "/settings#ingress", "err", "Failed to save ingress config: "+err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	if err := s.ingress.Apply(ctx); err != nil {
		_ = s.db.SaveIngressConfig(prev)
		s.redirectWithFlash(w, r, "/settings#ingress", "err", err.Error())
		return
	}

	if next.Enabled {
		// If Caddy was just turned on while projects already have routes, attach them on deploy.
		if !prev.Enabled {
			if routes, err := s.db.ListAllRoutes(); err == nil {
				seenProj := make(map[int64]bool)
				for _, rt := range routes {
					if !seenProj[rt.ProjectID] {
						seenProj[rt.ProjectID] = true
						s.reconciler.EnqueueDeploy(rt.ProjectID, reconciler.Trigger{Type: "ingress", Detail: "caddy ingress enabled"})
					}
				}
			}
		}
		s.redirectWithFlash(w, r, "/settings#ingress", "ok", "Caddy ingress applied and reloaded.")
		return
	}
	s.redirectWithFlash(w, r, "/settings#ingress", "ok", "Caddy ingress stopped and disabled.")
}

func (s *Server) handleIngressLogs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.ingress == nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": "Ingress manager not configured."})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	out, err := s.ingress.Logs(ctx, 150)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"logs": out})
}

func (s *Server) handleCreateRoute(w http.ResponseWriter, r *http.Request) {
	projID, err := parseID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	p, err := s.db.GetProject(projID)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	baseID, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue("base_domain_id")), 10, 64)
	var base *db.BaseDomain
	var domain string
	if baseID > 0 {
		base, err = s.db.GetBaseDomain(baseID)
		if err != nil {
			s.redirectWithFlash(w, r, fmt.Sprintf("/projects/%d?tab=domains", projID), "err", "Selected base domain not found.")
			return
		}
		sub := strings.ToLower(strings.TrimSpace(r.FormValue("subdomain")))
		sub = strings.TrimSuffix(sub, ".")
		if sub == "" || sub == "@" {
			domain = base.Domain
		} else {
			domain = sub + "." + base.Domain
		}
	} else {
		domain = strings.ToLower(strings.TrimSpace(r.FormValue("domain")))
	}

	svc := strings.TrimSpace(r.FormValue("service_name"))
	port, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("target_port")))
	customDir := r.FormValue("custom_directives")
	redirectURL := fmt.Sprintf("/projects/%d?tab=domains", projID)

	if err := ingress.ValidateDomain(domain); err != nil {
		s.redirectWithFlash(w, r, redirectURL, "err", err.Error())
		return
	}
	if !routeServiceRe.MatchString(svc) {
		s.redirectWithFlash(w, r, redirectURL, "err", "Invalid service name.")
		return
	}
	if port < 1 || port > 65535 {
		s.redirectWithFlash(w, r, redirectURL, "err", "Target port must be between 1 and 65535.")
		return
	}

	var cfZoneID, cfRecordID, cfToken string
	var cfCreated, cfProxied bool
	if base != nil && base.Provider == "cloudflare" && r.FormValue("auto_dns") == "on" {
		tok, derr := s.vault.Decrypt(base.CFAPITokenEnc)
		if derr != nil || tok == "" {
			s.redirectWithFlash(w, r, redirectURL, "err", "Failed to decrypt Cloudflare API token.")
			return
		}
		cfToken = tok
		cfProxied = r.FormValue("cf_proxied") == "on"
		dnsCtx, dnsCancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer dnsCancel()

		targetIP := base.TargetIP
		if targetIP == "" {
			ip, ierr := ingress.DetectPublicIP(dnsCtx)
			if ierr != nil {
				s.redirectWithFlash(w, r, redirectURL, "err", ierr.Error())
				return
			}
			targetIP = ip
		}
		recID, created, cerr := ingress.UpsertARecord(dnsCtx, cfToken, base.CFZoneID, domain, targetIP, cfProxied)
		if cerr != nil {
			s.redirectWithFlash(w, r, redirectURL, "err", "Cloudflare DNS error: "+cerr.Error())
			return
		}
		cfZoneID = base.CFZoneID
		cfRecordID = recID
		cfCreated = created
	}

	rt := &db.Route{
		ProjectID:        p.ID,
		Domain:           domain,
		ServiceName:      svc,
		TargetPort:       port,
		CustomDirectives: customDir,
		BaseDomainID:     baseID,
		CFZoneID:         cfZoneID,
		CFRecordID:       cfRecordID,
		CFProxied:        cfProxied,
	}
	if _, err := s.db.CreateRoute(rt); err != nil {
		if cfCreated && cfToken != "" {
			rbCtx, rbCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = ingress.DeleteRecord(rbCtx, cfToken, cfZoneID, cfRecordID)
			rbCancel()
		}
		s.redirectWithFlash(w, r, redirectURL, "err", "Failed to save domain: "+err.Error())
		return
	}

	if s.ingress != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		if err := s.ingress.ApplyIfEnabled(ctx); err != nil {
			_ = s.db.DeleteRoute(p.ID, rt.ID)
			if cfCreated && cfToken != "" {
				rbCtx, rbCancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = ingress.DeleteRecord(rbCtx, cfToken, cfZoneID, cfRecordID)
				rbCancel()
			}
			s.redirectWithFlash(w, r, redirectURL, "err", err.Error())
			return
		}
		if ingCfg, cerr := s.db.GetIngressConfig(); cerr == nil && ingCfg.Enabled && r.FormValue("redeploy") == "on" {
			s.reconciler.EnqueueDeploy(p.ID, reconciler.Trigger{Type: "ingress", Detail: "domain " + domain})
		}
	}

	if cfRecordID != "" {
		s.redirectWithFlash(w, r, redirectURL, "ok", fmt.Sprintf("Created Cloudflare DNS A record and routed %s to %s:%d.", domain, svc, port))
		return
	}
	s.redirectWithFlash(w, r, redirectURL, "ok", fmt.Sprintf("Domain %s routed to %s:%d.", domain, svc, port))
}

func (s *Server) handleUpdateRoute(w http.ResponseWriter, r *http.Request) {
	projID, err := parseID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	routeID, err := parseID(r, "routeId")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	prev, err := s.db.GetRoute(routeID)
	if err != nil || prev.ProjectID != projID {
		http.NotFound(w, r)
		return
	}

	domain := strings.ToLower(strings.TrimSpace(r.FormValue("domain")))
	svc := strings.TrimSpace(r.FormValue("service_name"))
	port, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("target_port")))
	customDir := r.FormValue("custom_directives")
	redirectURL := fmt.Sprintf("/projects/%d?tab=domains", projID)

	if err := ingress.ValidateDomain(domain); err != nil {
		s.redirectWithFlash(w, r, redirectURL, "err", err.Error())
		return
	}
	if !routeServiceRe.MatchString(svc) {
		s.redirectWithFlash(w, r, redirectURL, "err", "Invalid service name.")
		return
	}
	if port < 1 || port > 65535 {
		s.redirectWithFlash(w, r, redirectURL, "err", "Target port must be between 1 and 65535.")
		return
	}

	updated := *prev
	updated.Domain = domain
	updated.ServiceName = svc
	updated.TargetPort = port
	updated.CustomDirectives = customDir
	if prev.CFRecordID != "" && prev.BaseDomainID > 0 {
		cfProxied := r.FormValue("cf_proxied") == "on"
		if cfProxied != prev.CFProxied || domain != prev.Domain {
			bd, berr := s.db.GetBaseDomain(prev.BaseDomainID)
			if berr != nil {
				s.redirectWithFlash(w, r, redirectURL, "err", "Cloudflare base domain not found.")
				return
			}
			tok, terr := s.vault.Decrypt(bd.CFAPITokenEnc)
			if terr != nil || tok == "" {
				s.redirectWithFlash(w, r, redirectURL, "err", "Failed to decrypt Cloudflare API token.")
				return
			}
			dnsCtx, dnsCancel := context.WithTimeout(r.Context(), 15*time.Second)
			defer dnsCancel()

			targetIP := bd.TargetIP
			if targetIP == "" {
				ip, ierr := ingress.DetectPublicIP(dnsCtx)
				if ierr != nil {
					s.redirectWithFlash(w, r, redirectURL, "err", ierr.Error())
					return
				}
				targetIP = ip
			}
			recID, _, cerr := ingress.UpsertARecord(dnsCtx, tok, prev.CFZoneID, domain, targetIP, cfProxied)
			if cerr != nil {
				s.redirectWithFlash(w, r, redirectURL, "err", "Cloudflare DNS error: "+cerr.Error())
				return
			}
			updated.CFRecordID = recID
		}
		updated.CFProxied = cfProxied
	}

	if err := s.db.UpdateRoute(&updated); err != nil {
		s.redirectWithFlash(w, r, redirectURL, "err", "Failed to update domain: "+err.Error())
		return
	}

	if s.ingress != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		if err := s.ingress.ApplyIfEnabled(ctx); err != nil {
			_ = s.db.UpdateRoute(prev)
			s.redirectWithFlash(w, r, redirectURL, "err", err.Error())
			return
		}
		if ingCfg, cerr := s.db.GetIngressConfig(); cerr == nil && ingCfg.Enabled && prev.ServiceName != svc {
			s.reconciler.EnqueueDeploy(projID, reconciler.Trigger{Type: "ingress", Detail: "updated service for " + domain})
		}
	}

	s.redirectWithFlash(w, r, redirectURL, "ok", fmt.Sprintf("Updated domain %s.", domain))
}

func (s *Server) cleanupRoutesCFDNS(ctx context.Context, routes []db.Route) {
	for _, rt := range routes {
		if rt.CFRecordID == "" || rt.BaseDomainID <= 0 {
			continue
		}
		bd, berr := s.db.GetBaseDomain(rt.BaseDomainID)
		if berr != nil || bd.Provider != "cloudflare" {
			continue
		}
		tok, terr := s.vault.Decrypt(bd.CFAPITokenEnc)
		if terr != nil || tok == "" {
			continue
		}
		cfCtx, cfCancel := context.WithTimeout(ctx, 10*time.Second)
		_ = ingress.DeleteRecord(cfCtx, tok, rt.CFZoneID, rt.CFRecordID)
		cfCancel()
	}
}

func (s *Server) handleDeleteRoute(w http.ResponseWriter, r *http.Request) {
	projID, err := parseID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	routeID, err := parseID(r, "routeId")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	rt, err := s.db.GetRoute(routeID)
	if err != nil || rt.ProjectID != projID {
		http.NotFound(w, r)
		return
	}
	redirectURL := fmt.Sprintf("/projects/%d?tab=domains", projID)
	if err := s.db.DeleteRoute(projID, routeID); err != nil {
		s.redirectWithFlash(w, r, redirectURL, "err", err.Error())
		return
	}
	s.cleanupRoutesCFDNS(r.Context(), []db.Route{*rt})
	if s.ingress != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		if err := s.ingress.ApplyIfEnabled(ctx); err != nil {
			s.redirectWithFlash(w, r, redirectURL, "err", "Domain deleted, but Caddy reload failed: "+err.Error())
			return
		}
	}
	s.redirectWithFlash(w, r, redirectURL, "ok", fmt.Sprintf("Removed domain %s.", rt.Domain))
}
