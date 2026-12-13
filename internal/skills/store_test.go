package skills

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStore_LifecyclePinLockLedgerAndRollback(t *testing.T) {
	dir := t.TempDir()
	redactor := func(s string) string {
		return strings.ReplaceAll(s, "ghp_secret_token", "[REDACTED]")
	}
	store, err := Open(dir, redactor)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	// Reject invalid names (path traversal).
	if err := ValidateName("../escape"); err == nil {
		t.Fatal("expected traversal skill name to fail validation")
	}

	// Create skill with secret redaction.
	sk, err := store.Create(CreateInput{
		Name:        "go-race-debug",
		Description: "Diagnose Go race conditions cleanly",
		Body:        "1. Run `go test -race ./...`\n2. Never commit ghp_secret_token",
		Tags:        []string{"go", "debug"},
		CreatedBy:   OriginAgent,
		Actor:       ActorAgent,
		Reason:      "learned from flaky test",
	})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if strings.Contains(sk.Body, "ghp_secret_token") || !strings.Contains(sk.Body, "[REDACTED]") {
		t.Fatalf("secret not redacted in skill body: %q", sk.Body)
	}

	// View increments counters.
	viewed, err := store.View("go-race-debug", "", true)
	if err != nil {
		t.Fatalf("View failed: %v", err)
	}
	if viewed.Usage.ViewCount != 1 || viewed.Usage.UseCount != 1 {
		t.Fatalf("expected view/use counts = 1, got %+v", viewed.Usage)
	}

	// Patch updates skill and records ledger entry.
	patched, err := store.Patch("go-race-debug", "go test -race ./...", "go test -race -count=1 ./...", ActorAgent, "sess_1", "disable test cache")
	if err != nil {
		t.Fatalf("Patch failed: %v", err)
	}
	if patched.Usage.PatchCount != 1 || !strings.Contains(patched.Body, "-count=1") {
		t.Fatalf("patch not applied: %+v", patched)
	}

	// Lock blocks agent edit/patch/archive.
	if err := store.SetLocked("go-race-debug", true); err != nil {
		t.Fatalf("SetLocked failed: %v", err)
	}
	if _, err := store.Patch("go-race-debug", "-count=1", "-count=2", ActorAgent, "", ""); !errors.Is(err, ErrLocked) {
		t.Fatalf("expected ErrLocked on locked skill patch, got %v", err)
	}
	if err := store.Archive("go-race-debug", ActorAgent, "", "try archive"); !errors.Is(err, ErrLocked) {
		t.Fatalf("expected ErrLocked on locked skill archive, got %v", err)
	}
	_ = store.SetLocked("go-race-debug", false)

	// Pin blocks agent archive, but allows patch.
	if err := store.SetPinned("go-race-debug", true); err != nil {
		t.Fatalf("SetPinned failed: %v", err)
	}
	if err := store.Archive("go-race-debug", ActorAgent, "", "try archive"); !errors.Is(err, ErrPinned) {
		t.Fatalf("expected ErrPinned on pinned skill archive, got %v", err)
	}
	if _, err := store.Patch("go-race-debug", "-count=1", "-count=2", ActorAgent, "", "pinned patch"); err != nil {
		t.Fatalf("pinned skill should still allow patch, got %v", err)
	}

	// Ledger records create + 2 patches; rollback the newest patch restores -count=1.
	ledger, err := store.Ledger("go-race-debug", 10)
	if err != nil || len(ledger) != 3 {
		t.Fatalf("expected 3 ledger entries, got %d err=%v", len(ledger), err)
	}
	newest := ledger[0]
	if newest.Action != "patch" {
		t.Fatalf("expected newest ledger action=patch, got %+v", newest)
	}
	rbRec, err := store.Rollback(newest.ID)
	if err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
	if rbRec.Action != "rollback" {
		t.Fatalf("expected rollback ledger entry, got %+v", rbRec)
	}
	afterRB, err := store.View("go-race-debug", "", false)
	if err != nil {
		t.Fatalf("View after rollback failed: %v", err)
	}
	if !strings.Contains(afterRB.Body, "-count=1") || strings.Contains(afterRB.Body, "-count=2") {
		t.Fatalf("rollback did not restore prior content: %q", afterRB.Body)
	}

	// User archive & restore cycle.
	if err := store.Archive("go-race-debug", ActorUser, "", "manual archive"); err != nil {
		t.Fatalf("user Archive failed: %v", err)
	}
	if _, err := os.Stat(store.archiveSkillFile("go-race-debug")); err != nil {
		t.Fatalf("expected archived SKILL.md to exist: %v", err)
	}
	restored, err := store.Restore("go-race-debug", ActorUser, "")
	if err != nil || restored.Usage.State != StateActive {
		t.Fatalf("Restore failed: %+v err=%v", restored, err)
	}
}

func TestCurator_FirstRunGraceStaleArchiveAndAdopt(t *testing.T) {
	store, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	// Create one agent skill, one pinned agent skill, and one user/learn unmanaged skill.
	_, err = store.Create(CreateInput{
		Name:        "old-agent-skill",
		Description: "An agent skill that becomes idle",
		Body:        "Steps...",
		CreatedBy:   OriginAgent,
	})
	if err != nil {
		t.Fatalf("create old-agent-skill: %v", err)
	}
	_, err = store.Create(CreateInput{
		Name:        "pinned-agent-skill",
		Description: "Pinned agent skill",
		Body:        "Steps...",
		CreatedBy:   OriginAgent,
	})
	if err != nil {
		t.Fatalf("create pinned-agent-skill: %v", err)
	}
	_ = store.SetPinned("pinned-agent-skill", true)

	_, err = store.Create(CreateInput{
		Name:        "user-learn-skill",
		Description: "Foreground created skill",
		Body:        "Steps...",
		CreatedBy:   OriginLearn,
	})
	if err != nil {
		t.Fatalf("create user-learn-skill: %v", err)
	}

	// First automatic run seeds last_run_at and does not mutate anything.
	t0 := time.Now().UTC()
	cfg := DefaultCuratorConfig()
	first, err := store.RunCurator(cfg, t0, false, false)
	if err != nil {
		t.Fatalf("first curator run failed: %v", err)
	}
	if !first.FirstRunSeeded || len(first.Archived) != 0 || len(first.MarkedStale) != 0 {
		t.Fatalf("expected first run grace seeding, got %+v", first)
	}

	// After 20 days: old-agent-skill becomes stale; pinned is protected; user-learn-skill is untouched.
	t20 := t0.Add(20 * 24 * time.Hour)
	rep20, err := store.RunCurator(cfg, t20, false, false)
	if err != nil {
		t.Fatalf("20d curator run failed: %v", err)
	}
	if len(rep20.MarkedStale) != 1 || rep20.MarkedStale[0] != "old-agent-skill" {
		t.Fatalf("expected old-agent-skill marked stale, got %+v", rep20)
	}
	if len(rep20.Protected) != 1 || rep20.Protected[0] != "pinned-agent-skill" {
		t.Fatalf("expected pinned-agent-skill protected, got %+v", rep20)
	}

	// After 40 days: old-agent-skill is archived; user-learn-skill is still active until adopted.
	t40 := t0.Add(40 * 24 * time.Hour)
	rep40, err := store.RunCurator(cfg, t40, false, false)
	if err != nil {
		t.Fatalf("40d curator run failed: %v", err)
	}
	if len(rep40.Archived) != 1 || rep40.Archived[0] != "old-agent-skill" {
		t.Fatalf("expected old-agent-skill archived, got %+v", rep40)
	}

	// Adopt user-learn-skill without resetting its inactivity clock, then dry-run & real-run archive it.
	if err := store.Adopt("user-learn-skill"); err != nil {
		t.Fatalf("Adopt failed: %v", err)
	}
	dryRep, err := store.RunCurator(cfg, t40, true, true)
	if err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if len(dryRep.Archived) != 1 || dryRep.Archived[0] != "user-learn-skill" {
		t.Fatalf("expected dry-run to preview archiving adopted skill, got %+v", dryRep)
	}
	// Dry-run must not have moved the file.
	if _, err := os.Stat(store.skillFile("user-learn-skill")); err != nil {
		t.Fatalf("dry-run mutated skill on disk: %v", err)
	}

	realRep, err := store.RunCurator(cfg, t40, false, true)
	if err != nil {
		t.Fatalf("forced curator run failed: %v", err)
	}
	if len(realRep.Archived) != 1 || realRep.Archived[0] != "user-learn-skill" {
		t.Fatalf("expected adopted skill archived, got %+v", realRep)
	}
}

func TestStore_WorkspaceSkillDiscovery(t *testing.T) {
	store, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	ws := t.TempDir()
	wsSkillPath := filepath.Join(ws, ".perrin", "skills", "repo-release", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(wsSkillPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wsSkillPath, []byte("---\nname: repo-release\ndescription: Release workflow\n---\n\nRun goreleaser.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	list, err := store.List(ws, false)
	if err != nil || len(list) != 1 || list[0].Name != "repo-release" || list[0].Source != "workspace" {
		t.Fatalf("expected workspace skill discovery, got %+v err=%v", list, err)
	}
	idx, err := store.RenderIndexPrompt(ws, 1000)
	if err != nil || !strings.Contains(idx, "repo-release: Release workflow") {
		t.Fatalf("unexpected skill index: %q err=%v", idx, err)
	}
}
