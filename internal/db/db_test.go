package db

import (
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

	uid, err := d.CreateUser("admin", "hash")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := d.CreateSession("tok1", uid, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if u, err := d.GetSessionUser("tok1"); err != nil || u.Username != "admin" {
		t.Fatalf("GetSessionUser: %+v err=%v", u, err)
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

	// Deleting repo cascades to project, secrets, and deployments
	if err := d.DeleteRepository(repo.ID); err != nil {
		t.Fatalf("DeleteRepository: %v", err)
	}
	projs, err := d.ListProjects()
	if err != nil || len(projs) != 0 {
		t.Fatalf("expected cascade delete of projects, got %+v err=%v", projs, err)
	}
}
