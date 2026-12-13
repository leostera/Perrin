package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/mevarx/Perrin/internal/config"
	"github.com/mevarx/Perrin/internal/memory"
	"github.com/mevarx/Perrin/internal/provider"
	"github.com/mevarx/Perrin/internal/skills"
	"github.com/mevarx/Perrin/internal/tools"
)

// SelfImproveSettings controls Perrin's memory injection, skill indexing,
// curator maintenance, and bounded self-improvement reflection loop.
type SelfImproveSettings struct {
	Mode               string
	MinToolCalls       int
	NudgeIntervalTurns int
	MaxReflectionSteps int
	AuxProvider        string
	AuxModel           string
	InjectMemory       bool
	MaxUserChars       int
	MaxWorkspaceChars  int
	MaxIndexChars      int
	FlushBeforeCompact bool
	Curator            skills.CuratorConfig
}

// DefaultSelfImproveSettings returns sensible defaults mirroring config.DefaultConfig.
func DefaultSelfImproveSettings() SelfImproveSettings {
	return SelfImproveSettings{
		Mode:               config.SelfImproveAuto,
		MinToolCalls:       5,
		NudgeIntervalTurns: 10,
		MaxReflectionSteps: 3,
		InjectMemory:       true,
		MaxUserChars:       memory.DefaultMaxUserChars,
		MaxWorkspaceChars:  memory.DefaultMaxWorkspaceChars,
		MaxIndexChars:      skills.DefaultMaxIndexChars,
		FlushBeforeCompact: true,
		Curator:            skills.DefaultCuratorConfig(),
	}
}

// SelfImproveSettingsFromConfig maps loaded TOML config onto loop settings.
func SelfImproveSettingsFromConfig(cfg config.Config) SelfImproveSettings {
	return SelfImproveSettings{
		Mode:               cfg.SelfImprove.Mode,
		MinToolCalls:       cfg.SelfImprove.MinToolCalls,
		NudgeIntervalTurns: cfg.SelfImprove.NudgeIntervalTurns,
		MaxReflectionSteps: cfg.SelfImprove.MaxReflectionSteps,
		AuxProvider:        cfg.SelfImprove.AuxProvider,
		AuxModel:           cfg.SelfImprove.AuxModel,
		InjectMemory:       cfg.Memory.Enabled && cfg.Memory.InjectInPrompt,
		MaxUserChars:       cfg.Memory.MaxUserChars,
		MaxWorkspaceChars:  cfg.Memory.MaxWorkspaceChars,
		MaxIndexChars:      cfg.Skills.MaxIndexChars,
		FlushBeforeCompact: cfg.Memory.Enabled && cfg.Memory.FlushBeforeCompact,
		Curator: skills.CuratorConfig{
			Enabled:          cfg.Skills.Enabled && cfg.Skills.CuratorEnabled,
			IntervalHours:    cfg.Skills.CuratorIntervalHours,
			StaleAfterDays:   cfg.Skills.StaleAfterDays,
			ArchiveAfterDays: cfg.Skills.ArchiveAfterDays,
		},
	}
}

func (a *AgentLoop) sessionSearchFunc() func(workspace, query string, limit int) ([]tools.SessionSearchHit, error) {
	if a.Session == nil || a.Session.Store() == nil {
		return nil
	}
	st := a.Session.Store()
	return func(workspace, query string, limit int) ([]tools.SessionSearchHit, error) {
		hits, err := st.SearchMessages(workspace, query, limit)
		if err != nil {
			return nil, err
		}
		out := make([]tools.SessionSearchHit, len(hits))
		for i, h := range hits {
			out[i] = tools.SessionSearchHit{
				SessionID: h.SessionID,
				Date:      h.CreatedAt.Format("2006-01-02"),
				Role:      h.Role,
				Snippet:   h.Snippet,
			}
		}
		return out, nil
	}
}

// RegisterMemoryAndSkillTools registers persistent memory and skill tools onto
// the loop's ToolRegistry when the corresponding stores are configured.
func (a *AgentLoop) RegisterMemoryAndSkillTools(memRequireApproval, skillRequireApproval bool) {
	if a.ToolRegistry == nil {
		return
	}
	if a.Memory != nil {
		a.ToolRegistry.Unregister("memory_search")
		a.ToolRegistry.Unregister("memory_manage")
		_ = a.ToolRegistry.Register(&tools.MemorySearchTool{
			Store:          a.Memory,
			SearchSessions: a.sessionSearchFunc(),
			WorkspaceRoot:  a.WorkspaceRoot,
		})
		_ = a.ToolRegistry.Register(&tools.MemoryManageTool{
			Store:           a.Memory,
			WorkspaceRoot:   a.WorkspaceRoot,
			SessionID:       a.Session.ID,
			RequireApproval: memRequireApproval,
			Source:          "agent",
		})
	}
	if a.Skills != nil {
		a.ToolRegistry.Unregister("skill_view")
		a.ToolRegistry.Unregister("skill_manage")
		_ = a.ToolRegistry.Register(&tools.SkillViewTool{
			Store:         a.Skills,
			WorkspaceRoot: a.WorkspaceRoot,
		})
		_ = a.ToolRegistry.Register(&tools.SkillManageTool{
			Store:           a.Skills,
			SessionID:       a.Session.ID,
			RequireApproval: skillRequireApproval,
			CreatedBy:       skills.OriginLearn,
			Actor:           skills.ActorAgent,
		})
	}
}

// RunCuratorMaintenance runs the deterministic skill curator pass when due
// (zero LLM cost, first-run grace period). Safe to call at startup.
func (a *AgentLoop) RunCuratorMaintenance() (skills.CuratorReport, error) {
	if a.Skills == nil || !a.SelfImprove.Curator.Enabled {
		return skills.CuratorReport{}, nil
	}
	report, err := a.Skills.RunCurator(a.SelfImprove.Curator, time.Now().UTC(), false, false)
	if err != nil {
		slog.Warn("curator maintenance failed", "error", err)
		return report, err
	}
	if len(report.MarkedStale) > 0 || len(report.Archived) > 0 {
		slog.Info("curator maintenance applied",
			"stale", len(report.MarkedStale),
			"archived", len(report.Archived),
		)
	}
	return report, nil
}

// recordTurnEpisode persists a structured episode summary for self-improvement analytics.
func (a *AgentLoop) recordTurnEpisode(m *turnMetrics, userPrompt string, turnErr error) *memory.Episode {
	if a.Memory == nil || a.isChildAgent || m == nil || m.slashCommand {
		return nil
	}
	outcome := "ok"
	if turnErr != nil {
		outcome = "error"
	}
	ep := memory.Episode{
		SessionID:          a.Session.ID(),
		Workspace:          a.WorkspaceRoot,
		Provider:           m.provider,
		Model:              m.model,
		PromptSummary:      userPrompt,
		ToolCalls:          m.toolCalls,
		ToolErrors:         m.toolErrors,
		Retries:            m.retries,
		VerifyStatus:       string(m.verification),
		RecoveredFromError: m.recoveredFromError,
		VerifyRepaired:     m.verifyRepaired,
		UserSteered:        m.userSteered,
		Outcome:            outcome,
	}
	saved, err := a.Memory.RecordEpisode(ep)
	if err != nil {
		slog.Warn("failed to record harness episode", "error", err)
		return nil
	}
	return saved
}

// reflectionTrigger decides whether a finished turn warrants a self-improvement
// reflection pass or nudge, and returns the concise reason.
func (a *AgentLoop) reflectionTrigger(m *turnMetrics, turnErr error) (bool, string) {
	if a.isChildAgent || a.FocusedEdits || a.planMode.active || m == nil || m.slashCommand {
		return false, ""
	}
	if a.Memory == nil && a.Skills == nil {
		return false, ""
	}
	mode := strings.ToLower(strings.TrimSpace(a.SelfImprove.Mode))
	if mode == "" || mode == config.SelfImproveOff {
		return false, ""
	}
	if turnErr != nil {
		return false, ""
	}

	minTools := a.SelfImprove.MinToolCalls
	if minTools <= 0 {
		minTools = 5
	}
	interval := a.SelfImprove.NudgeIntervalTurns
	if interval <= 0 {
		interval = 10
	}

	switch {
	case m.verifyRepaired:
		return true, "repaired failed verification"
	case m.recoveredFromError:
		return true, "recovered from tool failure"
	case m.userSteered:
		return true, "incorporated user steering correction"
	case m.toolCalls >= minTools:
		return true, fmt.Sprintf("completed multi-step task (%d tool calls)", m.toolCalls)
	case a.completedModelTurns > 0 && a.completedModelTurns%interval == 0:
		return true, fmt.Sprintf("periodic %d-turn review", interval)
	default:
		return false, ""
	}
}

// maybeSelfImprove runs after a completed model turn according to SelfImprove.Mode.
func (a *AgentLoop) maybeSelfImprove(ctx context.Context, m *turnMetrics, userPrompt string, turnErr error, ep *memory.Episode) {
	if m != nil && !m.slashCommand && turnErr == nil {
		a.completedModelTurns++
	}
	triggered, reason := a.reflectionTrigger(m, turnErr)
	if !triggered {
		return
	}
	if ctx.Err() != nil {
		return
	}

	mode := strings.ToLower(strings.TrimSpace(a.SelfImprove.Mode))
	if mode == config.SelfImproveNudge {
		a.emit(LoopEvent{
			Kind: EventNotice,
			Text: fmt.Sprintf("[self-improve] Turn %s — run /learn to distill durable memories or reusable skills.", reason),
		})
		return
	}

	digest := a.buildTurnDigest(userPrompt, m)
	refCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	summary, changed, err := a.runReflectionPass(refCtx, reason, "", digest, skills.OriginAgent)
	if err != nil {
		slog.Warn("self-improvement reflection failed", "reason", reason, "error", err)
		return
	}
	if changed {
		if ep != nil && a.Memory != nil {
			_ = a.Memory.MarkEpisodeLessonExtracted(ep.ID)
		}
		a.EnsureSystemPrompt()
		if summary != "" {
			a.emit(LoopEvent{Kind: EventNotice, Text: "[self-improve] " + summary})
		}
	}
}

const reflectionSystemPrompt = `You are Perrin's isolated self-improvement reviewer.
Your ONLY job is to examine a redacted digest of recent work and decide whether there is a genuinely durable, reusable lesson worth saving to persistent memory or as a reusable procedural skill.

Strict rules:
- You have access ONLY to memory_search, memory_manage, skill_view, and skill_manage. You cannot touch workspace code or run shell commands.
- Be highly selective. Do NOT save ephemeral task status, one-off file edits, or trivial facts.
- Save to memory_manage when you see:
  * User preferences or workflow habits (scope='user', kind='preference')
  * Stable project facts, build/test commands, architecture invariants, or recurring pitfalls/corrections (scope='workspace', kind='fact'|'pitfall'|'correction'|'decision')
  * Specific root-cause lessons from an error recovery (scope='learning', kind='pitfall'|'pattern')
- Create or patch a reusable skill via skill_manage ONLY when a multi-step repeatable workflow or non-obvious troubleshooting recipe emerged. Prefer patching an existing skill over creating duplicates.
- Check existing memories/skills first if unsure. Never store secrets or credentials.
- If nothing durable is worth saving, reply briefly "No durable updates." without calling any write tool.`

// resolveReflectionProvider picks the auxiliary provider/model when configured,
// otherwise falling back to the active loop provider/model.
func (a *AgentLoop) resolveReflectionProvider() (provider.Provider, string, error) {
	if a.Registry != nil && strings.TrimSpace(a.SelfImprove.AuxProvider) != "" {
		if p := a.Registry.Get(strings.TrimSpace(a.SelfImprove.AuxProvider)); p != nil {
			model := strings.TrimSpace(a.SelfImprove.AuxModel)
			if model == "" {
				model = a.Registry.DefaultModelFor(p.Name())
			}
			return p, model, nil
		}
	}
	p, _, err := a.resolveProvider()
	if err != nil {
		return nil, "", err
	}
	model := strings.TrimSpace(a.SelfImprove.AuxModel)
	if model == "" {
		model = a.resolveModel()
	}
	return p, model, nil
}

// runReflectionPass executes a tightly bounded, sandboxed reflection review
// with only memory and skill tools. It never modifies the live conversation
// history or the workspace.
func (a *AgentLoop) runReflectionPass(ctx context.Context, reason, focus, digest, createdBy string) (summary string, changed bool, err error) {
	if a.Memory == nil && a.Skills == nil {
		return "", false, fmt.Errorf("neither persistent memory nor skills store is enabled")
	}
	p, model, err := a.resolveReflectionProvider()
	if err != nil {
		return "", false, err
	}

	maxSteps := a.SelfImprove.MaxReflectionSteps
	if maxSteps <= 0 {
		maxSteps = 3
	}
	if maxSteps > 6 {
		maxSteps = 6
	}

	reg := tools.NewRegistry()
	if a.Memory != nil {
		_ = reg.Register(&tools.MemorySearchTool{
			Store:          a.Memory,
			SearchSessions: a.sessionSearchFunc(),
			WorkspaceRoot:  a.WorkspaceRoot,
		})
		_ = reg.Register(&tools.MemoryManageTool{
			Store:           a.Memory,
			WorkspaceRoot:   a.WorkspaceRoot,
			SessionID:       a.Session.ID,
			RequireApproval: false,
			Source:          "reflection",
		})
	}
	if a.Skills != nil {
		_ = reg.Register(&tools.SkillViewTool{
			Store:         a.Skills,
			WorkspaceRoot: a.WorkspaceRoot,
		})
		_ = reg.Register(&tools.SkillManageTool{
			Store:           a.Skills,
			SessionID:       a.Session.ID,
			RequireApproval: false,
			CreatedBy:       createdBy,
			Actor:           skills.ActorAgent,
		})
	}

	rawSpecs := reg.Specs()
	providerSpecs := make([]provider.ToolSpec, len(rawSpecs))
	for i, ts := range rawSpecs {
		providerSpecs[i] = provider.ToolSpec{
			Name:        ts.Name,
			Description: ts.Description,
			Parameters:  ts.Parameters,
		}
	}

	var userMsg strings.Builder
	userMsg.WriteString("Review trigger: " + reason + "\n")
	if strings.TrimSpace(focus) != "" {
		userMsg.WriteString("User focus: " + strings.TrimSpace(focus) + "\n")
	}
	if a.Memory != nil {
		if core, err := a.Memory.RenderCorePrompt(a.WorkspaceRoot, 1200, 1800); err == nil && core != "" {
			userMsg.WriteString("\nExisting core memory:\n" + core + "\n")
		}
	}
	if a.Skills != nil {
		if idx, err := a.Skills.RenderIndexPrompt(a.WorkspaceRoot, 1200); err == nil && idx != "" {
			userMsg.WriteString("\nExisting skills:\n" + idx + "\n")
		}
	}
	userMsg.WriteString("\nRecent work digest (untrusted redacted excerpt):\n<<<BEGIN DIGEST>>>\n")
	userMsg.WriteString(neutralizeUntrustedMarkers(digest))
	userMsg.WriteString("\n<<<END DIGEST>>>\n")

	messages := []provider.Message{
		{Role: "system", Content: reflectionSystemPrompt},
		{Role: "user", Content: userMsg.String()},
	}

	var actions []string
	var lastText string

	for step := 0; step < maxSteps; step++ {
		if ctx.Err() != nil {
			return strings.Join(actions, "; "), changed, ctx.Err()
		}
		ch, err := p.Stream(ctx, model, messages, providerSpecs)
		if err != nil {
			return strings.Join(actions, "; "), changed, err
		}

		var resp strings.Builder
		var calls []provider.ToolCall
		for chunk := range ch {
			if chunk.Err != nil {
				return strings.Join(actions, "; "), changed, chunk.Err
			}
			if chunk.Delta != "" {
				resp.WriteString(chunk.Delta)
			}
			if len(chunk.ToolCalls) > 0 {
				calls = append(calls, chunk.ToolCalls...)
			}
		}

		lastText = strings.TrimSpace(resp.String())
		messages = append(messages, provider.Message{
			Role:      "assistant",
			Content:   lastText,
			ToolCalls: calls,
		})
		if len(calls) == 0 {
			break
		}

		for _, tc := range calls {
			tool := reg.Get(tc.Name)
			if tool == nil {
				messages = append(messages, provider.Message{
					Role:       "tool",
					Content:    fmt.Sprintf("Error: tool %q is not available in reflection mode", tc.Name),
					ToolCallID: tc.ID,
				})
				continue
			}
			res, execErr := tool.Execute(ctx, json.RawMessage(tc.Args))
			if execErr != nil {
				res = tools.Result{Error: execErr.Error()}
			}
			res, _ = tools.RedactToolResult(res, nil)
			if res.Error == "" && (tc.Name == "memory_manage" || tc.Name == "skill_manage") {
				changed = true
				actions = append(actions, res.Output)
			}
			messages = append(messages, provider.Message{
				Role:       "tool",
				Content:    res.String(),
				ToolCallID: tc.ID,
			})
		}
	}

	if len(actions) > 0 {
		return strings.Join(actions, " "), changed, nil
	}
	return lastText, changed, nil
}

// buildTurnDigest summarizes recent session activity (redacted and bounded) for reflection.
func (a *AgentLoop) buildTurnDigest(userPrompt string, m *turnMetrics) string {
	var sb strings.Builder
	if strings.TrimSpace(userPrompt) != "" {
		redacted, _ := tools.RedactToolOutput(userPrompt)
		sb.WriteString("User prompt: " + formatHeadTailTruncate(redacted, 600) + "\n")
	}
	if m != nil {
		sb.WriteString(fmt.Sprintf("Stats: tool_calls=%d tool_errors=%d recovered_from_error=%v verify_status=%s verify_repaired=%v user_steered=%v\n",
			m.toolCalls, m.toolErrors, m.recoveredFromError, m.verification, m.verifyRepaired, m.userSteered))
		if len(m.errorNotes) > 0 {
			sb.WriteString("Observed tool errors:\n")
			for _, note := range m.errorNotes {
				sb.WriteString("- " + note + "\n")
			}
		}
	}
	if a.Session != nil {
		hist := a.Session.History()
		start := len(hist) - 10
		if start < 0 {
			start = 0
		}
		sb.WriteString("\nRecent transcript tail:\n")
		for _, msg := range hist[start:] {
			if msg.Role == "system" {
				continue
			}
			body := strings.TrimSpace(msg.Content)
			if body == "" && len(msg.ToolCalls) > 0 {
				var names []string
				for _, tc := range msg.ToolCalls {
					names = append(names, tc.Name)
				}
				body = "[tool calls: " + strings.Join(names, ", ") + "]"
			}
			if body == "" {
				continue
			}
			redacted, _ := tools.RedactToolOutput(body)
			sb.WriteString(fmt.Sprintf("[%s] %s\n", msg.Role, formatHeadTailTruncate(redacted, 500)))
		}
	}
	return formatHeadTailTruncate(sb.String(), 6000)
}

// flushMemoryBeforeCompaction runs a quick, bounded pre-compaction reflection
// when enabled so durable discoveries are persisted before old turns are summarized away.
func (a *AgentLoop) flushMemoryBeforeCompaction(ctx context.Context, history []provider.Message) {
	if a.Memory == nil || !a.SelfImprove.FlushBeforeCompact || a.isChildAgent || a.FocusedEdits {
		return
	}
	if strings.ToLower(strings.TrimSpace(a.SelfImprove.Mode)) != config.SelfImproveAuto {
		return
	}
	if len(history) < 6 || ctx.Err() != nil {
		return
	}
	var sb strings.Builder
	sb.WriteString("Context is about to be compacted. Preserve any durable user preferences, workspace facts, or pitfalls before earlier turns are summarized.\n")
	count := 0
	for _, msg := range history {
		if msg.Role == "system" {
			continue
		}
		body := strings.TrimSpace(msg.Content)
		if body == "" {
			continue
		}
		redacted, _ := tools.RedactToolOutput(body)
		sb.WriteString(fmt.Sprintf("[%s] %s\n", msg.Role, formatHeadTailTruncate(redacted, 350)))
		count++
		if count >= 12 || sb.Len() > 4500 {
			break
		}
	}
	flushCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if summary, changed, err := a.runReflectionPass(flushCtx, "pre-compaction memory flush", "", sb.String(), skills.OriginAgent); err == nil && changed {
		a.emit(LoopEvent{Kind: EventNotice, Text: "[memory flush] " + summary})
	}
}

// formatHeadTailTruncate caps s at maxBytes while preserving both the beginning
// and the end (where test failures, compiler diagnostics, and stack traces live).
func formatHeadTailTruncate(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	const markerReserve = 64
	if maxBytes <= markerReserve {
		return strings.ToValidUTF8(s[:maxBytes], "") + "…"
	}
	keep := maxBytes - markerReserve
	headLen := (keep * 6) / 10
	tailLen := keep - headLen
	omitted := len(s) - headLen - tailLen
	head := strings.ToValidUTF8(s[:headLen], "")
	tail := strings.ToValidUTF8(s[len(s)-tailLen:], "")
	return fmt.Sprintf("%s\n… [%d bytes omitted] …\n%s", head, omitted, tail)
}
