package tui

import (
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/mevarx/Perrin/internal/agent"
)

func TestWorkerInspectorLabelsTaskStateAndActions(t *testing.T) {
	m := newThemeTestModel()
	m.inspectedSubagentID = "worker"
	m.orch.applyEvent(agent.SubagentEvent{
		ID: "worker", Role: "researcher", Provider: "deepseek", Model: "deepseek-chat",
		Task: "inspect the orchestration interface", Status: agent.SubagentTool,
		ToolName: "read_file", ToolArgs: `{"path":"internal/tui/orchestration.go"}`,
	}, time.Now())

	view := stripANSI(m.renderSubagentInspector(96, 20))
	for _, want := range []string{"Task: inspect the orchestration interface", "State: TOOL", "Actions", "read_file"} {
		if !strings.Contains(view, want) {
			t.Errorf("worker inspector missing %q:\n%s", want, view)
		}
	}
}

func TestWorkerInspectorUsesCompactSummaryAndKeepsWorkerActions(t *testing.T) {
	m := newThemeTestModel()
	m.inspectedSubagentID = "worker"
	m.orch.applyEvent(agent.SubagentEvent{
		ID: "worker", Role: "implementer", Provider: "deepseek", Model: "deepseek-chat",
		AttemptID: "attempt-42", Task: "implement and verify the requested change",
		Status: agent.SubagentDone, Summary: strings.Repeat("finished with verified changes ", 12),
		Result: &agent.WorkerResult{
			ID: "worker", AttemptID: "attempt-42", PatchID: "patch-42",
			ChangedPaths: []string{"internal/tui/orchestration.go", "internal/tui/orchestration_polish_test.go"},
			Verification: []agent.VerificationEvidence{{Status: agent.VerifySkipped}},
		},
	}, time.Now())

	const width = 52
	view := stripANSI(m.renderSubagentInspector(width, 24))
	for _, want := range []string{"Summary:", "/worker show patch-42", "/worker history worker", "Verification: skipped"} {
		if !strings.Contains(view, want) {
			t.Errorf("worker inspector missing %q:\n%s", want, view)
		}
	}
	if !strings.Contains(view, "…") {
		t.Errorf("long final summary was not compacted:\n%s", view)
	}
	for _, line := range strings.Split(view, "\n") {
		if got := lipgloss.Width(line); got > width {
			t.Errorf("inspector row width %d exceeds %d: %q", got, width, line)
		}
	}
}

func TestWorkerInspectorTruncatesResponsiveRows(t *testing.T) {
	m := newThemeTestModel()
	m.inspectedSubagentID = "worker"
	m.orch.applyEvent(agent.SubagentEvent{
		ID: "worker", Role: "very-long-researcher-role", Provider: "very-long-provider-name",
		Model: "very-long-model-name", AttemptID: "attempt-with-a-long-identifier",
		ExecutionPolicy: "strict-read-only-policy", Task: strings.Repeat("inspect all the relevant files ", 8),
		Status: agent.SubagentTool, ToolName: "very_long_tool_action_name",
		ToolArgs: strings.Repeat("argument ", 20), ToolResult: strings.Repeat("result ", 40),
	}, time.Now())

	for _, width := range []int{36, 56, 96} {
		view := stripANSI(m.renderSubagentInspector(width, 32))
		for _, line := range strings.Split(view, "\n") {
			if got := lipgloss.Width(line); got > width {
				t.Errorf("width %d inspector row width %d: %q", width, got, line)
			}
		}
		if !strings.Contains(view, "State:") || !strings.Contains(view, "Task:") {
			t.Errorf("width %d inspector lost task/state labels:\n%s", width, view)
		}
	}
}

func TestWorkerInspectorKeepsFinalSummaryVisibleAboveActionHistory(t *testing.T) {
	m := newThemeTestModel()
	m.inspectedSubagentID = "worker"
	now := time.Now()
	m.orch.applyEvent(agent.SubagentEvent{
		ID: "worker", AttemptID: "attempt-1", Role: "researcher", Provider: "deepseek", Model: "deepseek-chat",
		Task: "inspect the repository", Status: agent.SubagentTool,
	}, now)
	for i := 0; i < 8; i++ {
		m.orch.applyEvent(agent.SubagentEvent{
			ID: "worker", AttemptID: "attempt-1", Status: agent.SubagentTool,
			ToolName: "read_file", ToolCallID: "call-" + strings.Repeat("x", i+1),
		}, now)
	}
	m.orch.applyEvent(agent.SubagentEvent{
		ID: "worker", AttemptID: "attempt-1", Status: agent.SubagentDone,
		Summary: "Final compact summary is ready.",
		Result:  &agent.WorkerResult{ID: "worker", AttemptID: "attempt-1", PatchID: "patch-1"},
	}, now)

	view := stripANSI(m.renderSubagentInspector(72, 12))
	for _, want := range []string{"Summary: Final compact summary is ready.", "Actions"} {
		if !strings.Contains(view, want) {
			t.Errorf("short inspector view missing %q:\n%s", want, view)
		}
	}
}
