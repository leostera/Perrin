package session

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mevarx/Perrin/internal/provider"
)

func TestSessionStore_SearchMessagesScopedToWorkspace(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	defer store.Close()

	wsA := filepath.Join(t.TempDir(), "ws-a")
	wsB := filepath.Join(t.TempDir(), "ws-b")

	recA, err := store.CreateSessionWithWorkspace("sess_a", "Auth debugging", "openai", "m1", wsA)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.AppendMessage(recA.ID, provider.Message{Role: "system", Content: "System prompt mentioning oauth"})
	_ = store.AppendMessage(recA.ID, provider.Message{Role: "user", Content: "How did we fix the oauth token refresh bug?"})
	_ = store.AppendMessage(recA.ID, provider.Message{Role: "assistant", Content: "We refreshed the oauth token before expiry using a mutex."})

	recB, err := store.CreateSessionWithWorkspace("sess_b", "Other repo", "openai", "m1", wsB)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.AppendMessage(recB.ID, provider.Message{Role: "user", Content: "The oauth secret rotation script in repo B"})

	hitsA, err := store.SearchMessages(wsA, "oauth mutex", 10)
	if err != nil {
		t.Fatalf("SearchMessages failed: %v", err)
	}
	if len(hitsA) != 1 || hitsA[0].SessionID != "sess_a" || !strings.Contains(hitsA[0].Snippet, "mutex") {
		t.Fatalf("unexpected hits for wsA: %+v", hitsA)
	}

	// Query matching only repo B must not leak into wsA.
	leakHits, err := store.SearchMessages(wsA, "rotation script", 10)
	if err != nil {
		t.Fatalf("SearchMessages leak check failed: %v", err)
	}
	if len(leakHits) != 0 {
		t.Fatalf("repo B transcript leaked into wsA search: %+v", leakHits)
	}
}
