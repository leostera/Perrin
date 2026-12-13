package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/mevarx/Perrin/internal/memory"
	"github.com/mevarx/Perrin/internal/skills"
)

func (a *AgentLoop) memoryCommand(arg string) CommandResult {
	res := CommandResult{Handled: true}
	if a.Memory == nil {
		res.Error = fmt.Errorf("persistent memory is disabled (enable [memory] in config.toml)")
		return res
	}
	fields := strings.Fields(arg)
	if len(fields) == 0 {
		fields = []string{"list"}
	}
	sub := strings.ToLower(fields[0])
	rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(arg), fields[0]))

	switch sub {
	case "list":
		entries, err := a.Memory.List(memory.ListFilter{
			Workspace:   a.WorkspaceRoot,
			IncludeUser: true,
			Limit:       30,
		})
		if err != nil {
			res.Error = err
			return res
		}
		if len(entries) == 0 {
			res.Output = "No persistent memories recorded yet. Use `/memory remember <note>` or `/learn`."
			return res
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("Persistent memories (%d):\n", len(entries)))
		for _, e := range entries {
			sb.WriteString(fmt.Sprintf("  %s [%s/%s", e.ID, e.Scope, e.Kind))
			if e.Key != "" {
				sb.WriteString(" key=" + e.Key)
			}
			if e.Pinned {
				sb.WriteString(" pinned")
			}
			if e.Locked {
				sb.WriteString(" locked")
			}
			sb.WriteString("]: ")
			sb.WriteString(formatHeadTailTruncate(strings.Join(strings.Fields(e.Content), " "), 140))
			sb.WriteByte('\n')
		}
		res.Output = strings.TrimRight(sb.String(), "\n")

	case "core":
		core, err := a.Memory.RenderCorePrompt(a.WorkspaceRoot, a.SelfImprove.MaxUserChars, a.SelfImprove.MaxWorkspaceChars)
		if err != nil {
			res.Error = err
			return res
		}
		if core == "" {
			res.Output = "Core persistent memory is empty."
		} else {
			res.Output = core
		}

	case "search":
		if rest == "" {
			res.Error = fmt.Errorf("usage: /memory search <query>")
			return res
		}
		entries, err := a.Memory.Search(memory.SearchOptions{
			Query:     rest,
			Workspace: a.WorkspaceRoot,
			Limit:     15,
		})
		if err != nil {
			res.Error = err
			return res
		}
		if len(entries) == 0 {
			res.Output = fmt.Sprintf("No memories matching %q.", rest)
			return res
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("Memory search results for %q (%d):\n", rest, len(entries)))
		for _, e := range entries {
			sb.WriteString(fmt.Sprintf("  %s [%s/%s]: %s\n", e.ID, e.Scope, e.Kind, e.Content))
		}
		res.Output = strings.TrimRight(sb.String(), "\n")

	case "remember", "add":
		if rest == "" {
			res.Error = fmt.Errorf("usage: /memory remember [user|workspace|learning] <content>")
			return res
		}
		scope := memory.ScopeWorkspace
		content := rest
		if len(fields) >= 3 {
			switch strings.ToLower(fields[1]) {
			case memory.ScopeUser, memory.ScopeWorkspace, memory.ScopeLearning:
				scope = strings.ToLower(fields[1])
				content = strings.TrimSpace(strings.TrimPrefix(rest, fields[1]))
			}
		}
		entry, updated, err := a.Memory.Remember(memory.RememberInput{
			Scope:     scope,
			Workspace: a.WorkspaceRoot,
			Kind:      memory.KindFact,
			Content:   content,
			Source:    "user",
			SessionID: a.Session.ID(),
		})
		if err != nil {
			res.Error = err
			return res
		}
		a.EnsureSystemPrompt()
		if updated {
			res.Output = fmt.Sprintf("Updated memory %s (%s).", entry.ID, entry.Scope)
		} else {
			res.Output = fmt.Sprintf("Saved memory %s (%s).", entry.ID, entry.Scope)
		}

	case "forget", "delete", "rm":
		if rest == "" {
			res.Error = fmt.Errorf("usage: /memory forget <id>")
			return res
		}
		if err := a.Memory.Forget(rest, true); err != nil {
			res.Error = err
			return res
		}
		a.EnsureSystemPrompt()
		res.Output = fmt.Sprintf("Deleted memory %s.", rest)

	case "pin":
		if rest == "" {
			res.Error = fmt.Errorf("usage: /memory pin <id>")
			return res
		}
		if _, err := a.Memory.SetPinned(rest, true); err != nil {
			res.Error = err
			return res
		}
		a.EnsureSystemPrompt()
		res.Output = fmt.Sprintf("Pinned memory %s.", rest)

	case "unpin":
		if rest == "" {
			res.Error = fmt.Errorf("usage: /memory unpin <id>")
			return res
		}
		if _, err := a.Memory.SetPinned(rest, false); err != nil {
			res.Error = err
			return res
		}
		a.EnsureSystemPrompt()
		res.Output = fmt.Sprintf("Unpinned memory %s.", rest)

	case "lock":
		if rest == "" {
			res.Error = fmt.Errorf("usage: /memory lock <id>")
			return res
		}
		if _, err := a.Memory.SetLocked(rest, true); err != nil {
			res.Error = err
			return res
		}
		res.Output = fmt.Sprintf("Locked memory %s (agent cannot modify or delete it).", rest)

	case "unlock":
		if rest == "" {
			res.Error = fmt.Errorf("usage: /memory unlock <id>")
			return res
		}
		if _, err := a.Memory.SetLocked(rest, false); err != nil {
			res.Error = err
			return res
		}
		res.Output = fmt.Sprintf("Unlocked memory %s.", rest)

	case "episodes":
		eps, err := a.Memory.ListEpisodes(a.WorkspaceRoot, 15)
		if err != nil {
			res.Error = err
			return res
		}
		if len(eps) == 0 {
			res.Output = "No harness episodes recorded yet for this workspace."
			return res
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("Recent harness episodes (%d):\n", len(eps)))
		for _, ep := range eps {
			flags := []string{}
			if ep.RecoveredFromError {
				flags = append(flags, "recovered")
			}
			if ep.VerifyRepaired {
				flags = append(flags, "repaired")
			}
			if ep.UserSteered {
				flags = append(flags, "steered")
			}
			if ep.LessonExtracted {
				flags = append(flags, "learned")
			}
			flagStr := ""
			if len(flags) > 0 {
				flagStr = " [" + strings.Join(flags, ",") + "]"
			}
			sb.WriteString(fmt.Sprintf("  %s %s outcome=%s tools=%d errs=%d%s — %s\n",
				ep.CreatedAt.Format("01-02 15:04"), ep.ID, ep.Outcome, ep.ToolCalls, ep.ToolErrors, flagStr, ep.PromptSummary))
		}
		res.Output = strings.TrimRight(sb.String(), "\n")

	default:
		res.Error = fmt.Errorf("unknown /memory subcommand %q (want list, core, search, remember, forget, pin, unpin, lock, unlock, episodes)", sub)
	}
	return res
}

func (a *AgentLoop) skillsCommand(arg string) CommandResult {
	res := CommandResult{Handled: true}
	if a.Skills == nil {
		res.Error = fmt.Errorf("skills system is disabled (enable [skills] in config.toml)")
		return res
	}
	fields := strings.Fields(arg)
	if len(fields) == 0 {
		fields = []string{"list"}
	}
	sub := strings.ToLower(fields[0])
	name := ""
	if len(fields) > 1 {
		name = fields[1]
	}

	switch sub {
	case "list":
		includeArchived := len(fields) > 1 && (fields[1] == "--all" || fields[1] == "all")
		all, err := a.Skills.List(a.WorkspaceRoot, includeArchived)
		if err != nil {
			res.Error = err
			return res
		}
		if len(all) == 0 {
			res.Output = "No skills installed yet. Use `/learn` after a task to capture reusable procedures."
			return res
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("Skills (%d):\n", len(all)))
		for _, sk := range all {
			sb.WriteString(fmt.Sprintf("  %s [%s, %s, uses=%d", sk.Name, sk.Source, sk.Usage.State, sk.Usage.UseCount))
			if sk.Usage.Pinned {
				sb.WriteString(", pinned")
			}
			if sk.Usage.Locked {
				sb.WriteString(", locked")
			}
			sb.WriteString("] — " + sk.Description + "\n")
		}
		res.Output = strings.TrimRight(sb.String(), "\n")

	case "show", "view":
		if name == "" {
			res.Error = fmt.Errorf("usage: /skills show <name>")
			return res
		}
		sk, err := a.Skills.View(name, a.WorkspaceRoot, false)
		if err != nil {
			res.Error = err
			return res
		}
		res.Output = fmt.Sprintf("# %s (%s, %s, uses=%d, patches=%d, created_by=%s)\n%s\n\n%s",
			sk.Name, sk.Source, sk.Usage.State, sk.Usage.UseCount, sk.Usage.PatchCount, sk.Usage.CreatedBy, sk.Description, sk.Body)

	case "pin":
		if name == "" {
			res.Error = fmt.Errorf("usage: /skills pin <name>")
			return res
		}
		if err := a.Skills.SetPinned(name, true); err != nil {
			res.Error = err
			return res
		}
		res.Output = fmt.Sprintf("Pinned skill %q (protected from archival and agent deletion).", name)

	case "unpin":
		if name == "" {
			res.Error = fmt.Errorf("usage: /skills unpin <name>")
			return res
		}
		if err := a.Skills.SetPinned(name, false); err != nil {
			res.Error = err
			return res
		}
		res.Output = fmt.Sprintf("Unpinned skill %q.", name)

	case "lock":
		if name == "" {
			res.Error = fmt.Errorf("usage: /skills lock <name>")
			return res
		}
		if err := a.Skills.SetLocked(name, true); err != nil {
			res.Error = err
			return res
		}
		res.Output = fmt.Sprintf("Locked skill %q (agent cannot modify or archive it).", name)

	case "unlock":
		if name == "" {
			res.Error = fmt.Errorf("usage: /skills unlock <name>")
			return res
		}
		if err := a.Skills.SetLocked(name, false); err != nil {
			res.Error = err
			return res
		}
		res.Output = fmt.Sprintf("Unlocked skill %q.", name)

	case "archive":
		if name == "" {
			res.Error = fmt.Errorf("usage: /skills archive <name>")
			return res
		}
		if err := a.Skills.Archive(name, skills.ActorUser, a.Session.ID(), "archived by user"); err != nil {
			res.Error = err
			return res
		}
		a.EnsureSystemPrompt()
		res.Output = fmt.Sprintf("Archived skill %q (restore with `/skills restore %s`).", name, name)

	case "restore":
		if name == "" {
			res.Error = fmt.Errorf("usage: /skills restore <name>")
			return res
		}
		if _, err := a.Skills.Restore(name, skills.ActorUser, a.Session.ID()); err != nil {
			res.Error = err
			return res
		}
		a.EnsureSystemPrompt()
		res.Output = fmt.Sprintf("Restored skill %q to active.", name)

	default:
		res.Error = fmt.Errorf("unknown /skills subcommand %q (want list, show, pin, unpin, lock, unlock, archive, restore)", sub)
	}
	return res
}

func (a *AgentLoop) learnCommand(ctx context.Context, focus string) CommandResult {
	res := CommandResult{Handled: true}
	if a.Memory == nil && a.Skills == nil {
		res.Error = fmt.Errorf("both persistent memory and skills are disabled")
		return res
	}
	digest := a.buildTurnDigest(focus, nil)
	summary, changed, err := a.runReflectionPass(ctx, "explicit /learn request", focus, digest, skills.OriginLearn)
	if err != nil {
		res.Error = fmt.Errorf("self-improvement reflection failed: %w", err)
		return res
	}
	if changed {
		a.EnsureSystemPrompt()
		res.Output = "Learned & persisted: " + summary
	} else {
		if summary == "" {
			summary = "No durable memories or skills needed updating."
		}
		res.Output = summary
	}
	return res
}

func (a *AgentLoop) curatorCommand(arg string) CommandResult {
	res := CommandResult{Handled: true}
	if a.Skills == nil {
		res.Error = fmt.Errorf("skills curator is unavailable (skills store disabled)")
		return res
	}
	fields := strings.Fields(arg)
	if len(fields) == 0 {
		fields = []string{"status"}
	}
	sub := strings.ToLower(fields[0])

	switch sub {
	case "status":
		st, err := a.Skills.CuratorStatus()
		if err != nil {
			res.Error = err
			return res
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("Curator status (paused=%v):\n", st.Paused))
		sb.WriteString(fmt.Sprintf("  Managed skills: %d (active=%d, stale=%d, archived=%d)\n", st.ManagedTotal, st.Active, st.Stale, st.Archived))
		sb.WriteString(fmt.Sprintf("  Unmanaged skills: %d (use `/curator adopt <name>` to opt in)\n", st.Unmanaged))
		if st.LastRunAt != nil {
			sb.WriteString("  Last run: " + st.LastRunAt.Format(time.RFC3339) + "\n")
		} else {
			sb.WriteString("  Last run: never\n")
		}
		if len(st.Pinned) > 0 {
			sb.WriteString("  Pinned: " + strings.Join(st.Pinned, ", ") + "\n")
		}
		if len(st.Locked) > 0 {
			sb.WriteString("  Locked: " + strings.Join(st.Locked, ", ") + "\n")
		}
		if len(st.LeastRecentlyUsed) > 0 {
			sb.WriteString("  Least recently used:\n")
			for _, l := range st.LeastRecentlyUsed {
				sb.WriteString(fmt.Sprintf("    - %s (%s, uses=%d, last=%s)\n", l.Name, l.State, l.UseCount, l.LastActivity.Format("2006-01-02")))
			}
		}
		res.Output = strings.TrimRight(sb.String(), "\n")

	case "run":
		dryRun := false
		for _, f := range fields[1:] {
			if f == "--dry-run" || f == "dry-run" {
				dryRun = true
			}
		}
		report, err := a.Skills.RunCurator(a.SelfImprove.Curator, time.Now().UTC(), dryRun, true)
		if err != nil {
			res.Error = err
			return res
		}
		if !dryRun && len(report.Archived) > 0 {
			a.EnsureSystemPrompt()
		}
		mode := "applied"
		if dryRun {
			mode = "dry-run"
		}
		res.Output = fmt.Sprintf("Curator pass (%s): checked=%d, marked_stale=%d, archived=%d, protected=%d",
			mode, report.Checked, len(report.MarkedStale), len(report.Archived), len(report.Protected))

	case "pause":
		if err := a.Skills.SetCuratorPaused(true); err != nil {
			res.Error = err
			return res
		}
		res.Output = "Curator paused."

	case "resume":
		if err := a.Skills.SetCuratorPaused(false); err != nil {
			res.Error = err
			return res
		}
		res.Output = "Curator resumed."

	case "adopt":
		if len(fields) < 2 {
			res.Error = fmt.Errorf("usage: /curator adopt <skill>")
			return res
		}
		if err := a.Skills.Adopt(fields[1]); err != nil {
			res.Error = err
			return res
		}
		res.Output = fmt.Sprintf("Adopted skill %q into curator lifecycle.", fields[1])

	case "ledger":
		skillFilter := ""
		if len(fields) > 1 {
			skillFilter = fields[1]
		}
		entries, err := a.Skills.Ledger(skillFilter, 20)
		if err != nil {
			res.Error = err
			return res
		}
		if len(entries) == 0 {
			res.Output = "Skill audit ledger is empty."
			return res
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("Skill audit ledger (%d newest entries):\n", len(entries)))
		for _, e := range entries {
			sb.WriteString(fmt.Sprintf("  %s %s [%s] %s %s", e.ID, e.Timestamp.Format("01-02 15:04"), e.Actor, e.Action, e.Skill))
			if e.Reason != "" {
				sb.WriteString(" — " + e.Reason)
			}
			sb.WriteByte('\n')
		}
		res.Output = strings.TrimRight(sb.String(), "\n")

	case "rollback":
		if len(fields) < 2 {
			res.Error = fmt.Errorf("usage: /curator rollback <entry-id>")
			return res
		}
		rec, err := a.Skills.Rollback(fields[1])
		if err != nil {
			res.Error = err
			return res
		}
		a.EnsureSystemPrompt()
		res.Output = fmt.Sprintf("Rolled back %s (skill %q); safety entry %s recorded.", fields[1], rec.Skill, rec.ID)

	default:
		res.Error = fmt.Errorf("unknown /curator subcommand %q (want status, run [--dry-run], pause, resume, adopt, ledger, rollback)", sub)
	}
	return res
}
