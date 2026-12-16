package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
)

func TestApprovalDialogKeepsDenyChoiceVisibleAtNarrowSize(t *testing.T) {
	m := newTestModel(nil)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 20, Height: 14})
	m = next.(Model)
	m.overlays.push(overlayApproval)
	m.approvalReq = ApprovalRequest{ToolName: "shell_exec", Danger: "potentially destructive"}
	m.approvalFocus = 1

	view := strings.ToLower(stripANSI(m.View().Content))
	if !strings.Contains(view, "› deny [n]") {
		t.Fatalf("narrow approval dialog hides the selected deny action:\n%s", stripANSI(m.View().Content))
	}
	if !strings.Contains(view, "scope") {
		t.Fatalf("narrow approval dialog hides the scope summary:\n%s", stripANSI(m.View().Content))
	}
}

func TestApprovalReviewClearlyStatesActionAndScope(t *testing.T) {
	restoreTheme(t)
	m := newTestModel(nil)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 30})
	m = next.(Model)
	m.approvalReq = ApprovalRequest{
		ToolName:        "shell_exec",
		Args:            json.RawMessage(`{"command":"git status --short"}`),
		Danger:          "runs a shell command",
		TrustedReadOnly: []string{"mcp_search", "mcp_read"},
	}
	m.approvalFocus = 1

	view := strings.ToLower(stripANSI(m.renderApprovalModal()))
	for _, want := range []string{
		"action",
		"shell_exec",
		"scope",
		"this call only",
		"exact-argument session grant",
		"read-only turn: mcp_search, mcp_read",
		"› deny [n]",
		"potentially dangerous: runs a shell command",
	} {
		if !strings.Contains(view, strings.ToLower(want)) {
			t.Errorf("approval review missing %q:\n%s", want, stripANSI(m.renderApprovalModal()))
		}
	}
}

func TestApprovalScopeSummaryHonorsRestrictionsAndSanitizesNames(t *testing.T) {
	oneTime := strings.Join(approvalScopeSummary(ApprovalRequest{
		SingleUse:       true,
		ToolName:        "go_rename",
		TrustedReadOnly: []string{"mcp_search", "mcp_read\x1b[31m"},
	}), "\n")
	for _, want := range []string{
		"Exact-argument session grant: unavailable for this one-time request.",
		"Read-only turn: mcp_search, mcp_read",
	} {
		if !strings.Contains(oneTime, want) {
			t.Errorf("one-time scope missing %q: %q", want, oneTime)
		}
	}
	if strings.ContainsRune(oneTime, '\x1b') {
		t.Errorf("scope summary contains an ANSI escape: %q", oneTime)
	}

	commit := strings.Join(approvalScopeSummary(ApprovalRequest{ToolName: "/commit"}), "\n")
	for _, want := range []string{
		"Exact-argument session grant: unavailable for /commit.",
		"Read-only turn: unavailable for /commit.",
	} {
		if !strings.Contains(commit, want) {
			t.Errorf("commit scope missing %q: %q", want, commit)
		}
	}
}

func TestCommandPaletteNavigatesFilteredResultsToEnds(t *testing.T) {
	m := p6Model(nil)
	m.openCommandPalette()
	m.palette.SetFilterText("e")
	visible := m.palette.VisibleItems()
	if len(visible) < 2 {
		t.Fatalf("filter returned %d commands; need multiple results for navigation", len(visible))
	}
	m.palette.SetFilterState(list.Filtering)

	m, _ = m.updatePalette(tea.KeyPressMsg{Code: tea.KeyEnd})
	last := visible[len(visible)-1].(commandItem)
	if got := m.palette.SelectedItem().(commandItem).Name; got != last.Name {
		t.Fatalf("End selected %q, want last filtered command %q", got, last.Name)
	}
	m, _ = m.updatePalette(tea.KeyPressMsg{Code: tea.KeyHome})
	first := visible[0].(commandItem)
	if got := m.palette.SelectedItem().(commandItem).Name; got != first.Name {
		t.Fatalf("Home selected %q, want first filtered command %q", got, first.Name)
	}
}

func TestCommandPalettePagesThroughFilteredResults(t *testing.T) {
	m := p6Model(nil)
	m.openCommandPalette()
	m.palette.SetHeight(8)
	m.palette.SetFilterText("e")
	m.palette.SetFilterState(list.Filtering)
	if m.palette.Paginator.TotalPages < 2 {
		t.Fatalf("filtered results have %d pages; want at least 2", m.palette.Paginator.TotalPages)
	}
	before := m.palette.Index()
	m, _ = m.updatePalette(tea.KeyPressMsg{Code: tea.KeyPgDown})
	after := m.palette.Index()
	if after <= before {
		t.Fatalf("PageDown kept selection at %d, want a later filtered result", after)
	}
	m, _ = m.updatePalette(tea.KeyPressMsg{Code: tea.KeyPgUp})
	if got := m.palette.Index(); got >= after {
		t.Fatalf("PageUp selection = %d, want before %d", got, after)
	}
}

func TestCommandPaletteRowsDescribeEnterAction(t *testing.T) {
	for _, tc := range []struct {
		name string
		item commandItem
		want string
	}{
		{
			name: "argument command is staged",
			item: commandItem{Name: "/model", Desc: "Choose a model", Usage: "/model <name>"},
			want: "stages at prompt",
		},
		{
			name: "clear names its effect",
			item: commandItem{Name: "/clear", Desc: "Clear conversation", Usage: "/clear"},
			want: "clears screen and session history",
		},
		{
			name: "picker names its destination",
			item: commandItem{Name: "/sessions", Desc: "Browse saved sessions", Usage: "/sessions [id]"},
			want: "opens session picker",
		},
		{
			name: "provider command names its destination",
			item: commandItem{Name: "/provider", Desc: "Switch providers", Usage: "/provider"},
			want: "opens provider setup",
		},
		{
			name: "orchestration command names its destination",
			item: commandItem{Name: "/orchestrate", Desc: "Coordinate providers", Usage: "/orchestrate"},
			want: "opens orchestration setup",
		},
		{
			name: "theme command names its destination",
			item: commandItem{Name: "/theme", Desc: "Change the theme", Usage: "/theme"},
			want: "opens theme picker",
		},
		{
			name: "simple command runs now",
			item: commandItem{Name: "/help", Desc: "Show this help message", Usage: "/help"},
			want: "runs immediately",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.ToLower(tc.item.Description())
			if !strings.Contains(got, tc.want) {
				t.Fatalf("description = %q, want action %q", tc.item.Description(), tc.want)
			}
			if tc.item.Name == "/model" && !strings.Contains(tc.item.FilterValue(), tc.item.Usage) {
				t.Fatalf("filter value %q omits usage %q", tc.item.FilterValue(), tc.item.Usage)
			}
		})
	}
}
