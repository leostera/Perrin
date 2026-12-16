package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestMarkdownListHierarchy(t *testing.T) {
	m := m4Model(124, 32)
	out := stripANSI(m.renderMarkdown("## Next steps\n\n- Run tests\n- Review diff\n\n1. Build\n2. Ship"))
	for _, want := range []string{"• Run tests", "• Review diff", "1. Build", "2. Ship"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
}

func TestComposerGrowsAndRestoresViewport(t *testing.T) {
	m := m4Model(106, 36)
	start := m.viewport.Height()
	draft := strings.Repeat("line\n", 14) + "end"
	m = drive(m, tea.PasteMsg{Content: draft})
	if m.textarea.Value() != draft || m.textarea.Height() != 8 || m.viewport.Height() != start-6 {
		t.Fatalf("paste rows=%d viewport=%d start=%d", m.textarea.Height(), m.viewport.Height(), start)
	}
	m = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.textarea.Height() != 2 || m.viewport.Height() != start {
		t.Fatal("clearing draft did not restore viewport")
	}
}

func TestScrollbackHint(t *testing.T) {
	m := m4ChatModel(40)
	if !strings.Contains(stripANSI(m.render()), "Ctrl+End") {
		t.Error("no return to latest action")
	}
	m.followBottom()
	if strings.Contains(stripANSI(m.render()), "Ctrl+End") {
		t.Error("hint persisted at bottom")
	}
}

func TestActivitySettlesWithoutIdleChrome(t *testing.T) {
	m := m4Model(120, 34)
	m.addMessage(ChatMessage{Role: RoleUser, Label: "You", Content: "Read the project"})
	m.streaming = true
	m = drive(m, agentToolStartMsg{name: "file_read", toolCallID: "read-1", args: `{"path":"README.md"}`})
	if !strings.Contains(stripANSI(m.renderInputAreaWithPopup()), "README.md") {
		t.Error("missing active file")
	}
	m = drive(m, agentDoneMsg{})
	m = drive(m, mascotSettleMsg{seq: m.mascotSettleSeq})
	if m.renderInputAreaWithPopup() != m.renderInputArea() || m.viewport.Height() != m.viewportHeight() {
		t.Error("idle companion still occupies the transcript")
	}
}

func TestWelcomeSingleMascot(t *testing.T) {
	m := m4Model(124, 32)
	if m.renderInputAreaWithPopup() != m.renderInputArea() || strings.Count(m.renderInputArea(), "\n") != 3 {
		t.Fatal("welcome should have only one mascot and two input rows")
	}
}

func TestPaletteClearDescription(t *testing.T) {
	item := commandItem{Name: "/clear", Desc: "Clear screen and session history"}
	if strings.Count(item.Description(), "session history") != 1 {
		t.Fatal(item.Description())
	}
}

func TestWorkspaceUnbornBranch(t *testing.T) {
	root := t.TempDir()
	if err := exec.Command("git", "init", "-b", "sample", root).Run(); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(root, "a file.go"), []byte("package sample"), 0600); err != nil {
		t.Fatal(err)
	}
	m := m4Model(140, 40)
	m.workspaceRoot = root
	m.sysStatus = collectSystemStatus(root)
	if !m.sysStatus.hasGit || m.sysStatus.gitBranch != "sample" {
		t.Fatalf("branch %q", m.sysStatus.gitBranch)
	}
	out := stripANSI(m.renderSidebar(31, 40))
	if !strings.Contains(out, "? a file.go") || strings.Index(out, "git ") > strings.Index(out, "telemetry") {
		t.Fatalf("expected working tree before diagnostics:\n%s", out)
	}
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	if got := collectSystemStatus(sub); !got.hasGit || got.gitTotal != 0 {
		t.Fatalf("outside changes in nested workspace: %v", got.gitChanges)
	}
}

func TestWelcomeFitsWorkspace(t *testing.T) {
	for _, size := range [][2]int{{140, 40}, {120, 18}, {80, 24}, {42, 14}} {
		m := newTestModel(nil)
		m.providerConfigured = true
		m = drive(m, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		view := stripANSI(m.render())
		if !strings.Contains(view, "/sessions") || strings.Contains(view, "built around Go") || strings.Contains(view, "╭") || !strings.Contains(view, "› ") || m.viewport.TotalLineCount() > m.viewport.Height() {
			t.Fatalf("unexpected welcome %v:\n%s", size, view)
		}
	}
}

func TestWorkspaceDrawer(t *testing.T) {
	m := m4Model(140, 40)
	toggle := tea.KeyPressMsg{Code: 'b', Mod: tea.ModCtrl}
	for _, open := range []bool{false, true, false} {
		if strings.Contains(stripANSI(m.render()), "telemetry") != open || (m.viewport.Width() < 120) != open {
			t.Fatalf("expected open=%t, viewport %d", open, m.viewport.Width())
		}
		m = pressKey(m, toggle)
	}
	m = drive(m, tea.WindowSizeMsg{Width: 78, Height: 24})
	if strings.Contains(stripANSI(m.render()), "telemetry") {
		t.Fatal("drawer clipped into narrow layout")
	}
}
