package memory

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestStore_RememberSearchIsolationAndMirrors(t *testing.T) {
	dir := t.TempDir()
	wsA := filepath.Join(t.TempDir(), "repo-a")
	wsB := filepath.Join(t.TempDir(), "repo-b")

	redactor := func(s string) string {
		return strings.ReplaceAll(s, "sk-secret-12345", "[REDACTED]")
	}
	store, err := Open(dir, redactor)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer store.Close()

	// Global user memory with secret redaction.
	uEntry, updated, err := store.Remember(RememberInput{
		Scope:   ScopeUser,
		Kind:    KindPreference,
		Key:     "style",
		Content: "Prefer concise Go code; never leak sk-secret-12345",
		Tags:    []string{"go", "style"},
		Pinned:  true,
	})
	if err != nil {
		t.Fatalf("Remember user failed: %v", err)
	}
	if updated {
		t.Fatal("expected initial remember to report updated=false")
	}
	if strings.Contains(uEntry.Content, "sk-secret-12345") || !strings.Contains(uEntry.Content, "[REDACTED]") {
		t.Fatalf("secret was not redacted before persistence: %q", uEntry.Content)
	}

	// Upsert by key should update the same ID instead of creating a duplicate.
	uEntry2, updated, err := store.Remember(RememberInput{
		Scope:   ScopeUser,
		Kind:    KindPreference,
		Key:     "style",
		Content: "Prefer idiomatic Go with table-driven tests",
		Tags:    []string{"go", "tests"},
	})
	if err != nil {
		t.Fatalf("upsert failed: %v", err)
	}
	if !updated || uEntry2.ID != uEntry.ID {
		t.Fatalf("expected upsert on same id %s, got id=%s updated=%v", uEntry.ID, uEntry2.ID, updated)
	}
	if !uEntry2.Pinned {
		t.Fatal("upsert must preserve pinned flag")
	}

	// Workspace A memory.
	wsEntryA, _, err := store.Remember(RememberInput{
		Scope:     ScopeWorkspace,
		Workspace: wsA,
		Kind:      KindPitfall,
		Key:       "test_cmd",
		Content:   "Run go test -race ./internal/agent for concurrency tests",
		Tags:      []string{"testing"},
	})
	if err != nil {
		t.Fatalf("Remember wsA failed: %v", err)
	}

	// Workspace B memory.
	_, _, err = store.Remember(RememberInput{
		Scope:     ScopeWorkspace,
		Workspace: wsB,
		Kind:      KindFact,
		Content:   "Repo B uses cargo test exclusively",
	})
	if err != nil {
		t.Fatalf("Remember wsB failed: %v", err)
	}

	// Searching inside wsA must return wsA and user memories, never wsB.
	hits, err := store.Search(SearchOptions{
		Query:       "cargo",
		Workspace:   wsA,
		RecordUsage: true,
	})
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("workspace B memory leaked into workspace A search: %+v", hits)
	}

	hitsA, err := store.Search(SearchOptions{
		Query:       "concurrency",
		Workspace:   wsA,
		RecordUsage: true,
	})
	if err != nil {
		t.Fatalf("Search wsA failed: %v", err)
	}
	if len(hitsA) != 1 || hitsA[0].ID != wsEntryA.ID || hitsA[0].UseCount != 1 {
		t.Fatalf("unexpected search hits in wsA: %+v", hitsA)
	}

	// Core prompt rendering includes user + wsA, excludes wsB.
	coreA, err := store.RenderCorePrompt(wsA, 2000, 2000)
	if err != nil {
		t.Fatalf("RenderCorePrompt failed: %v", err)
	}
	if !strings.Contains(coreA, "idiomatic Go") || !strings.Contains(coreA, "go test -race") {
		t.Fatalf("core prompt missing expected memories:\n%s", coreA)
	}
	if strings.Contains(coreA, "cargo test") {
		t.Fatalf("core prompt leaked wsB memory:\n%s", coreA)
	}

	// Markdown mirrors exist with owner-only permissions.
	for _, p := range []string{store.UserMarkdownPath(), store.WorkspaceMarkdownPath(wsA)} {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("mirror %s missing: %v", p, err)
		}
		if len(data) == 0 {
			t.Fatalf("mirror %s is empty", p)
		}
		if runtime.GOOS != "windows" {
			info, _ := os.Stat(p)
			if perm := info.Mode().Perm(); perm != 0o600 {
				t.Errorf("mirror %s mode = %04o, want 0600", p, perm)
			}
		}
	}
}

func TestStore_PinLockAndEpisodes(t *testing.T) {
	store, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer store.Close()

	ws := filepath.Join(t.TempDir(), "proj")
	entry, _, err := store.Remember(RememberInput{
		Scope:     ScopeWorkspace,
		Workspace: ws,
		Kind:      KindDecision,
		Key:       "db",
		Content:   "Use WAL mode in SQLite",
		Pinned:    true,
	})
	if err != nil {
		t.Fatalf("Remember failed: %v", err)
	}

	// Agent cannot forget pinned entry.
	if err := store.Forget(entry.ID, false); !errors.Is(err, ErrPinned) {
		t.Fatalf("expected ErrPinned, got %v", err)
	}

	// Locking prevents updates, upserts, and even force-forget until unlocked.
	if _, err := store.SetLocked(entry.ID, true); err != nil {
		t.Fatalf("SetLocked failed: %v", err)
	}
	next := "Overwrite attempt"
	if _, err := store.Update(entry.ID, UpdateInput{Content: &next}); !errors.Is(err, ErrLocked) {
		t.Fatalf("expected ErrLocked on Update, got %v", err)
	}
	if _, _, err := store.Remember(RememberInput{
		Scope:     ScopeWorkspace,
		Workspace: ws,
		Key:       "db",
		Content:   "Upsert overwrite",
	}); !errors.Is(err, ErrLocked) {
		t.Fatalf("expected ErrLocked on keyed upsert, got %v", err)
	}
	if err := store.Forget(entry.ID, true); !errors.Is(err, ErrLocked) {
		t.Fatalf("expected ErrLocked on Forget, got %v", err)
	}

	// Unlocking restores mutability.
	if _, err := store.SetLocked(entry.ID, false); err != nil {
		t.Fatalf("unlock failed: %v", err)
	}
	if err := store.Forget(entry.ID, true); err != nil {
		t.Fatalf("force forget after unlock failed: %v", err)
	}

	// Episodes telemetry.
	ep, err := store.RecordEpisode(Episode{
		SessionID:          "sess_1",
		Workspace:          ws,
		Provider:           "openai",
		Model:              "test",
		PromptSummary:      "Fix flaky test",
		ToolCalls:          6,
		ToolErrors:         1,
		RecoveredFromError: true,
		Outcome:            "ok",
	})
	if err != nil {
		t.Fatalf("RecordEpisode failed: %v", err)
	}
	if err := store.MarkEpisodeLessonExtracted(ep.ID); err != nil {
		t.Fatalf("MarkEpisodeLessonExtracted failed: %v", err)
	}
	eps, err := store.ListEpisodes(ws, 10)
	if err != nil || len(eps) != 1 || !eps[0].LessonExtracted || !eps[0].RecoveredFromError {
		t.Fatalf("unexpected episodes: %+v err=%v", eps, err)
	}
	stats, err := store.Stats(ws)
	if err != nil || stats.Episodes != 1 {
		t.Fatalf("unexpected stats: %+v err=%v", stats, err)
	}
}
