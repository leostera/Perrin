package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestAdjacentSuccessfulExplorationToolsCollapseAsOneSemanticGroup(t *testing.T) {
	restoreTheme(t)
	m := drive(newTestModel(nil), tea.WindowSizeMsg{Width: 100, Height: 30})
	m.messages = []ChatMessage{
		{Role: RoleTool, Label: toolDoneGlyph + " file_read", Content: "ALPHA_RESULT", Done: true},
		{Role: RoleTool, Label: toolDoneGlyph + " code_search", Content: "SEARCH_RESULT", Done: true},
		{Role: RoleTool, Label: toolDoneGlyph + " file_read", Content: "BETA_RESULT", Done: true},
	}

	out := stripANSI(m.renderMessages())
	for _, want := range []string{"3 explorations", "2 reads", "1 search", "Space to expand"} {
		if !strings.Contains(out, want) {
			t.Errorf("collapsed exploration group missing %q:\n%s", want, out)
		}
	}
	for _, hidden := range []string{"ALPHA_RESULT", "SEARCH_RESULT", "BETA_RESULT"} {
		if strings.Contains(out, hidden) {
			t.Errorf("collapsed group leaked child result %q:\n%s", hidden, out)
		}
	}
}

func TestExplorationGroupsNavigateAsOneAndPreserveErrorsAndScroll(t *testing.T) {
	restoreTheme(t)
	m := drive(newTestModel(nil), tea.WindowSizeMsg{Width: 100, Height: 30})
	m.messages = []ChatMessage{
		{Role: RoleUser, Label: "You", Content: "inspect"},
		{Role: RoleTool, Label: toolDoneGlyph + " file_read", Content: "FIRST_RESULT", Done: true},
		{Role: RoleTool, Label: toolDoneGlyph + " code_search", Content: "SECOND_RESULT", Done: true},
		{Role: RoleError, Label: "file_read", Content: "DENIED_RESULT"},
		{Role: RoleTool, Label: toolDoneGlyph + " file_read", Content: "THIRD_RESULT", Done: true},
		{Role: RoleTool, Label: toolDoneGlyph + " code_search", Content: "FOURTH_RESULT", Done: true},
	}
	m.focusedItem = 0
	m.setFocus(focusMain)
	m.flushNow()
	collapsed := stripANSI(m.viewport.GetContent())
	if strings.Count(collapsed, "2 explorations") != 2 {
		t.Fatalf("successful tools on either side of an error were not grouped independently:\n%s", collapsed)
	}
	if !strings.Contains(collapsed, "DENIED_RESULT") {
		t.Fatalf("error result was hidden by grouping:\n%s", collapsed)
	}

	m.chatSelectItem(1)
	if m.focusedItem != 1 {
		t.Fatalf("selection entered a hidden group child at %d, want group anchor 1", m.focusedItem)
	}
	m.chatSelectItem(1)
	if m.focusedItem != 3 {
		t.Fatalf("next selection did not skip collapsed group children: got %d, want error item 3", m.focusedItem)
	}

	m.focusedItem = 1
	m.viewport.GotoTop()
	top := m.viewport.YOffset()
	m = pressKey(m, tea.KeyPressMsg{Code: tea.KeySpace})
	expanded := stripANSI(m.viewport.GetContent())
	for _, want := range []string{"FIRST_RESULT", "SECOND_RESULT", "DENIED_RESULT"} {
		if !strings.Contains(expanded, want) {
			t.Errorf("expanded transcript missing %q:\n%s", want, expanded)
		}
	}
	if m.viewport.YOffset() != top {
		t.Errorf("expanding the group moved scroll top from %d to %d", top, m.viewport.YOffset())
	}

	m = pressKey(m, tea.KeyPressMsg{Code: tea.KeySpace})
	collapsed = stripANSI(m.viewport.GetContent())
	if strings.Contains(collapsed, "FIRST_RESULT") || strings.Contains(collapsed, "SECOND_RESULT") {
		t.Fatalf("collapsing the group left child output visible:\n%s", collapsed)
	}
	if !strings.Contains(collapsed, "DENIED_RESULT") {
		t.Fatalf("collapsing successful tools also hid the error:\n%s", collapsed)
	}
}

func TestBreakingAnExplorationRunRendersTheRemainingToolNormally(t *testing.T) {
	restoreTheme(t)
	m := drive(newTestModel(nil), tea.WindowSizeMsg{Width: 100, Height: 30})
	m.messages = []ChatMessage{
		{Role: RoleTool, Label: toolDoneGlyph + " file_read", Content: "NOW_AN_ERROR", Done: true},
		{Role: RoleTool, Label: toolDoneGlyph + " code_search", Content: "REMAINING_RESULT", Done: true},
	}
	m.renderMessages()

	m.messages[0].Role = RoleError
	m.messages[0].Label = "file_read"
	out := stripANSI(m.renderMessages())
	if !strings.Contains(out, "NOW_AN_ERROR") || !strings.Contains(out, "REMAINING_RESULT") {
		t.Fatalf("breaking a group left an empty cached child block:\n%s", out)
	}
}

func TestDiffBearingExplorationResultStaysInlineAndVisible(t *testing.T) {
	restoreTheme(t)
	m := drive(newTestModel(nil), tea.WindowSizeMsg{Width: 100, Height: 30})
	m.messages = []ChatMessage{
		{Role: RoleTool, Label: toolDoneGlyph + " file_read", Content: "PATCH_RESULT", Diff: "@@ -1 +1 @@\n-old value\n+new value", Done: true},
		{Role: RoleTool, Label: toolDoneGlyph + " file_read", Content: "GROUPED_READ", Done: true},
		{Role: RoleTool, Label: toolDoneGlyph + " code_search", Content: "GROUPED_SEARCH", Done: true},
	}
	out := stripANSI(m.renderMessages())
	resultAt := strings.Index(out, "PATCH_RESULT")
	changesAt := strings.Index(out, "Changes")
	newAt := strings.Index(out, "new value")
	if resultAt < 0 || changesAt <= resultAt || newAt <= changesAt {
		t.Fatalf("diff was not shown inline after its tool result:\n%s", out)
	}
	if !strings.Contains(out, "2 explorations") || strings.Contains(out, "GROUPED_READ") || strings.Contains(out, "GROUPED_SEARCH") {
		t.Fatalf("neighboring successful exploration tools did not remain a separate collapsed group:\n%s", out)
	}
}

func TestCompactExplorationHeaderKeepsExpansionHintVisible(t *testing.T) {
	restoreTheme(t)
	m := drive(newTestModel(nil), tea.WindowSizeMsg{Width: 40, Height: 16})
	m.messages = []ChatMessage{
		{Role: RoleTool, Label: toolDoneGlyph + " file_read", Content: "FIRST", Done: true},
		{Role: RoleTool, Label: toolDoneGlyph + " file_read", Content: "SECOND", Done: true},
	}
	out := stripANSI(m.renderMessages())
	if !strings.Contains(out, "Space to expand") {
		t.Fatalf("compact group header clipped its only expansion affordance:\n%s", out)
	}
}
