package db

import (
	"errors"
	"testing"
	"time"
)

func TestDBLifecycleAndCascades(t *testing.T) {
	d, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer d.Close()

	if n, err := d.UserCount(); err != nil || n != 0 {
		t.Fatalf("expected 0 users, got %d err=%v", n, err)
	}

	uid, err := d.CreateInitialUser("admin", "hash")
	if err != nil {
		t.Fatalf("CreateInitialUser: %v", err)
	}
	if _, err := d.CreateInitialUser("admin2", "hash2"); !errors.Is(err, ErrAdminAlreadyExists) {
		t.Fatalf("expected ErrAdminAlreadyExists on second CreateInitialUser, got %v", err)
	}
	if err := d.CreateSession("tok1", uid, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := d.CreateSession("tok2", uid, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("CreateSession 2: %v", err)
	}
	if u, err := d.GetSessionUser("tok1"); err != nil || u.Username != "admin" {
		t.Fatalf("GetSessionUser: %+v err=%v", u, err)
	}
	if err := d.DeleteUserSessions(uid); err != nil {
		t.Fatalf("DeleteUserSessions: %v", err)
	}
	if _, err := d.GetSessionUser("tok1"); err == nil {
		t.Fatalf("expected tok1 to be deleted")
	}
	if _, err := d.GetSessionUser("tok2"); err == nil {
		t.Fatalf("expected tok2 to be deleted")
	}

	repo := &Repository{Name: "infra", URL: "https://example.com/infra.git", Branch: "main", AuthType: "none", PollIntervalSec: 60}
	if _, err := d.CreateRepository(repo); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}

	proj := &Project{
		RepoID:      repo.ID,
		Name:        "api",
		Slug:        "api",
		ComposePath: "apps/api/docker-compose.yml",
		WatchDir:    "apps/api",
		AutoSync:    true,
		PullImages:  true,
		SyncStatus:  "out_of_sync",
	}
	if _, err := d.CreateProject(proj); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	if err := d.UpsertSecret(proj.ID, "DB_PASS", "enc1"); err != nil {
		t.Fatalf("UpsertSecret 1: %v", err)
	}
	if err := d.UpsertSecret(proj.ID, "DB_PASS", "enc2"); err != nil {
		t.Fatalf("UpsertSecret 2: %v", err)
	}
	secrets, err := d.ListSecrets(proj.ID)
	if err != nil || len(secrets) != 1 || secrets[0].ValueEnc != "enc2" {
		t.Fatalf("unexpected secrets: %+v err=%v", secrets, err)
	}

	dep := &Deployment{ProjectID: proj.ID, TriggerType: "manual", Status: "running", StartedAt: time.Now()}
	if _, err := d.CreateDeployment(dep); err != nil {
		t.Fatalf("CreateDeployment: %v", err)
	}
	if err := d.FinishDeployment(dep.ID, proj.ID, "succeeded", "ok", time.Now()); err != nil {
		t.Fatalf("FinishDeployment: %v", err)
	}

	// ReplaceSecrets overwrites all secrets for project
	if err := d.ReplaceSecrets(proj.ID, []Secret{
		{Key: "A", ValueEnc: "encA"},
		{Key: "B", ValueEnc: "encB"},
	}); err != nil {
		t.Fatalf("ReplaceSecrets: %v", err)
	}
	secrets, err = d.ListSecrets(proj.ID)
	if err != nil || len(secrets) != 2 || secrets[0].Key != "A" {
		t.Fatalf("unexpected replaced secrets: %+v err=%v", secrets, err)
	}

	// Registries CRUD
	if err := d.UpsertRegistry("ghcr.io", "alice", "enc1"); err != nil {
		t.Fatalf("UpsertRegistry: %v", err)
	}
	if err := d.UpsertRegistry("ghcr.io", "bob", "enc2"); err != nil {
		t.Fatalf("UpsertRegistry update: %v", err)
	}
	regs, err := d.ListRegistries()
	if err != nil || len(regs) != 1 || regs[0].Username != "bob" {
		t.Fatalf("ListRegistries: %+v err=%v", regs, err)
	}
	if err := d.DeleteRegistry(regs[0].ID); err != nil {
		t.Fatalf("DeleteRegistry: %v", err)
	}

	// Deleting repo cascades to project, secrets, and deployments
	if err := d.DeleteRepository(repo.ID); err != nil {
		t.Fatalf("DeleteRepository: %v", err)
	}
	projs, err := d.ListProjects()
	if err != nil || len(projs) != 0 {
		t.Fatalf("expected cascade delete of projects, got %+v err=%v", projs, err)
	}
}

func TestDeploymentRetentionCap10(t *testing.T) {
	d, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer d.Close()

	repo := &Repository{Name: "infra", URL: "https://example.com/infra.git", Branch: "main", AuthType: "none", PollIntervalSec: 60}
	if _, err := d.CreateRepository(repo); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}
	p1 := &Project{RepoID: repo.ID, Name: "p1", Slug: "p1", ComposePath: "p1/compose.yml", SyncStatus: "synced"}
	p2 := &Project{RepoID: repo.ID, Name: "p2", Slug: "p2", ComposePath: "p2/compose.yml", SyncStatus: "synced"}
	if _, err := d.CreateProject(p1); err != nil {
		t.Fatal(err)
	}
	if _, err := d.CreateProject(p2); err != nil {
		t.Fatal(err)
	}

	var lastIDs []int64
	for i := 0; i < 15; i++ {
		dep := &Deployment{ProjectID: p1.ID, TriggerType: "manual", Status: "running", StartedAt: time.Now()}
		id, err := d.CreateDeployment(dep)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.FinishDeployment(id, p1.ID, "succeeded", "ok", time.Now()); err != nil {
			t.Fatal(err)
		}
		lastIDs = append(lastIDs, id)
	}

	got1, err := d.ListDeployments(p1.ID, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(got1) != 10 {
		t.Fatalf("expected 10 retained deployments for p1, got %d", len(got1))
	}
	if got1[0].ID != lastIDs[14] || got1[9].ID != lastIDs[5] {
		t.Fatalf("expected newest 10 IDs (%d..%d), got %d..%d", lastIDs[14], lastIDs[5], got1[0].ID, got1[9].ID)
	}

	// Simulate legacy unpruned rows in p2 (without calling FinishDeployment) and prune on startup/call.
	for i := 0; i < 14; i++ {
		if _, err := d.CreateDeployment(&Deployment{ProjectID: p2.ID, TriggerType: "manual", Status: "succeeded", StartedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.PruneOldDeployments(MaxDeploymentsPerProject); err != nil {
		t.Fatalf("PruneOldDeployments: %v", err)
	}
	got2, err := d.ListDeployments(p2.ID, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(got2) != 10 {
		t.Fatalf("expected 10 deployments for p2 after prune, got %d", len(got2))
	}
}

func TestIngressConfigAndRoutes(t *testing.T) {
	d, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer d.Close()

	cfg, err := d.GetIngressConfig()
	if err != nil || cfg.Enabled {
		t.Fatalf("expected disabled default ingress config, got %+v err=%v", cfg, err)
	}

	cfg.Enabled = true
	cfg.DashboardDomain = "ops.example.com"
	cfg.ACMEEmail = "admin@example.com"
	cfg.CustomGlobal = "servers {\n\tprotocols h1 h2\n}"
	cfg.CustomRaw = "static.example.com {\n\trespond \"ok\" 200\n}"
	if err := d.SaveIngressConfig(cfg); err != nil {
		t.Fatalf("SaveIngressConfig: %v", err)
	}
	gotCfg, err := d.GetIngressConfig()
	if err != nil || !gotCfg.Enabled || gotCfg.DashboardDomain != "ops.example.com" || gotCfg.ACMEEmail != "admin@example.com" {
		t.Fatalf("unexpected ingress config round-trip: %+v err=%v", gotCfg, err)
	}

	repo := &Repository{Name: "infra", URL: "https://example.com/infra.git", Branch: "main", AuthType: "none"}
	if _, err := d.CreateRepository(repo); err != nil {
		t.Fatal(err)
	}
	proj := &Project{RepoID: repo.ID, Name: "api", Slug: "api", ComposePath: "api/compose.yml", SyncStatus: "synced"}
	if _, err := d.CreateProject(proj); err != nil {
		t.Fatal(err)
	}

	// BaseDomain CRUD
	bd := &BaseDomain{
		Domain:        "example.com",
		Provider:      "cloudflare",
		CFAPITokenEnc: "enc_cf_tok",
		CFZoneID:      "zone123",
		TargetIP:      "203.0.113.10",
		Proxied:       false,
	}
	if _, err := d.CreateBaseDomain(bd); err != nil {
		t.Fatalf("CreateBaseDomain: %v", err)
	}
	bds, err := d.ListBaseDomains()
	if err != nil || len(bds) != 1 || bds[0].CFZoneID != "zone123" {
		t.Fatalf("ListBaseDomains: %+v err=%v", bds, err)
	}

	r1 := &Route{
		ProjectID:        proj.ID,
		Domain:           "api.example.com",
		ServiceName:      "api",
		TargetPort:       3000,
		CustomDirectives: "encode zstd gzip",
		BaseDomainID:     bd.ID,
		CFZoneID:         "zone123",
		CFRecordID:       "rec456",
		CFProxied:        true,
	}
	if _, err := d.CreateRoute(r1); err != nil {
		t.Fatalf("CreateRoute: %v", err)
	}
	// Duplicate domain must fail UNIQUE constraint
	if _, err := d.CreateRoute(&Route{ProjectID: proj.ID, Domain: "api.example.com", ServiceName: "web", TargetPort: 8080}); err == nil {
		t.Fatalf("expected unique domain constraint failure")
	}

	r1.TargetPort = 4000
	r1.CFProxied = false
	if err := d.UpdateRoute(r1); err != nil {
		t.Fatalf("UpdateRoute: %v", err)
	}
	all, err := d.ListAllRoutes()
	if err != nil || len(all) != 1 || all[0].TargetPort != 4000 || all[0].ProjectSlug != "api" || all[0].CFRecordID != "rec456" || all[0].CFProxied {
		t.Fatalf("ListAllRoutes: %+v err=%v", all, err)
	}

	if err := d.DeleteBaseDomain(bd.ID); err != nil {
		t.Fatalf("DeleteBaseDomain: %v", err)
	}

	// Deleting project cascades to routes
	if err := d.DeleteProject(proj.ID); err != nil {
		t.Fatal(err)
	}
	if all, err := d.ListAllRoutes(); err != nil || len(all) != 0 {
		t.Fatalf("expected routes cascade deleted, got %+v err=%v", all, err)
	}
}
