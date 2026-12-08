package web

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"stello/internal/db"
	"stello/internal/ingress"
	"stello/internal/reconciler"
)

var routeServiceRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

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

	next := &db.IngressConfig{
		Enabled:         r.FormValue("enabled") == "on",
		DashboardDomain: dashDomain,
		ACMEEmail:       strings.TrimSpace(r.FormValue("acme_email")),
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

	rt := &db.Route{
		ProjectID:        p.ID,
		Domain:           domain,
		ServiceName:      svc,
		TargetPort:       port,
		CustomDirectives: customDir,
	}
	if _, err := s.db.CreateRoute(rt); err != nil {
		s.redirectWithFlash(w, r, redirectURL, "err", "Failed to save domain: "+err.Error())
		return
	}

	if s.ingress != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		if err := s.ingress.ApplyIfEnabled(ctx); err != nil {
			_ = s.db.DeleteRoute(p.ID, rt.ID)
			s.redirectWithFlash(w, r, redirectURL, "err", err.Error())
			return
		}
		if ingCfg, cerr := s.db.GetIngressConfig(); cerr == nil && ingCfg.Enabled && r.FormValue("redeploy") == "on" {
			s.reconciler.EnqueueDeploy(p.ID, reconciler.Trigger{Type: "ingress", Detail: "domain " + domain})
		}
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
