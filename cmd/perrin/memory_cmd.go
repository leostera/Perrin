package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mevarx/Perrin/internal/config"
	"github.com/mevarx/Perrin/internal/memory"
	"github.com/mevarx/Perrin/internal/skills"
	"github.com/mevarx/Perrin/internal/tools"
)

func memoryRedactor(s string) string {
	out, _ := tools.RedactToolOutput(s)
	return out
}

func openMemoryStoreCLI() (*memory.Store, string, error) {
	ws, _ := os.Getwd()
	ws, _ = filepath.Abs(ws)
	store, err := memory.Open(config.MemoryDir(), memoryRedactor)
	if err != nil {
		return nil, "", err
	}
	return store, ws, nil
}

func openSkillsStoreCLI() (*skills.Store, string, error) {
	ws, _ := os.Getwd()
	ws, _ = filepath.Abs(ws)
	store, err := skills.Open(config.SkillsDir(), memoryRedactor)
	if err != nil {
		return nil, "", err
	}
	return store, ws, nil
}

func newMemoryCommand() *cobra.Command {
	var scopeFlag string
	var kindFlag string
	var keyFlag string
	var allWorkspaces bool
	var pinnedFlag bool

	memCmd := &cobra.Command{
		Use:   "memory",
		Short: "Inspect and manage Perrin's cross-session persistent memory",
	}

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List persistent memories for this workspace and global user profile",
		RunE: func(cmd *cobra.Command, args []string) error {
			store, ws, err := openMemoryStoreCLI()
			if err != nil {
				return err
			}
			defer store.Close()

			entries, err := store.List(memory.ListFilter{
				Scope:         scopeFlag,
				Workspace:     ws,
				IncludeUser:   true,
				Kind:          kindFlag,
				PinnedOnly:    pinnedFlag,
				AllWorkspaces: allWorkspaces,
				Limit:         50,
			})
			if err != nil {
				return err
			}
			if len(entries) == 0 {
				fmt.Println("No persistent memories recorded.")
				return nil
			}
			for _, e := range entries {
				flags := ""
				if e.Pinned {
					flags += " [pinned]"
				}
				if e.Locked {
					flags += " [locked]"
				}
				fmt.Printf("%s  %-9s %-10s%s  %s\n", e.ID, e.Scope, e.Kind, flags, e.Content)
			}
			return nil
		},
	}
	listCmd.Flags().StringVar(&scopeFlag, "scope", "", "Filter by scope (user, workspace, learning)")
	listCmd.Flags().StringVar(&kindFlag, "kind", "", "Filter by kind (fact, preference, correction, pattern, pitfall, decision)")
	listCmd.Flags().BoolVar(&allWorkspaces, "all", false, "Include memories from all workspaces")
	listCmd.Flags().BoolVar(&pinnedFlag, "pinned", false, "Show only pinned memories")

	coreCmd := &cobra.Command{
		Use:   "core",
		Short: "Print the rendered core memory snapshot (USER.md + workspace MEMORY.md)",
		RunE: func(cmd *cobra.Command, args []string) error {
			store, ws, err := openMemoryStoreCLI()
			if err != nil {
				return err
			}
			defer store.Close()

			cfg, err := loadCLIConfig()
			if err != nil {
				cfg = config.DefaultConfig()
			}
			core, err := store.RenderCorePrompt(ws, cfg.Memory.MaxUserChars, cfg.Memory.MaxWorkspaceChars)
			if err != nil {
				return err
			}
			if core == "" {
				fmt.Println("Core memory is empty.")
				return nil
			}
			fmt.Println(core)
			return nil
		},
	}

	searchCmd := &cobra.Command{
		Use:   "search <query>",
		Short: "Full-text search across persistent memories",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, ws, err := openMemoryStoreCLI()
			if err != nil {
				return err
			}
			defer store.Close()

			q := strings.Join(args, " ")
			entries, err := store.Search(memory.SearchOptions{
				Query:     q,
				Scope:     scopeFlag,
				Workspace: ws,
				Kind:      kindFlag,
				Limit:     20,
			})
			if err != nil {
				return err
			}
			if len(entries) == 0 {
				fmt.Printf("No memories matching %q.\n", q)
				return nil
			}
			for _, e := range entries {
				fmt.Printf("%s  [%s/%s]  %s\n", e.ID, e.Scope, e.Kind, e.Content)
			}
			return nil
		},
	}
	searchCmd.Flags().StringVar(&scopeFlag, "scope", "", "Filter by scope")
	searchCmd.Flags().StringVar(&kindFlag, "kind", "", "Filter by kind")

	addCmd := &cobra.Command{
		Use:     "add <content>",
		Aliases: []string{"remember"},
		Short:   "Store a persistent memory entry",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, ws, err := openMemoryStoreCLI()
			if err != nil {
				return err
			}
			defer store.Close()

			entry, updated, err := store.Remember(memory.RememberInput{
				Scope:     scopeFlag,
				Workspace: ws,
				Kind:      kindFlag,
				Key:       keyFlag,
				Content:   strings.Join(args, " "),
				Source:    "user",
				Pinned:    pinnedFlag,
			})
			if err != nil {
				return err
			}
			if updated {
				fmt.Printf("✓ Updated memory %s (%s/%s)\n", entry.ID, entry.Scope, entry.Kind)
			} else {
				fmt.Printf("✓ Saved memory %s (%s/%s)\n", entry.ID, entry.Scope, entry.Kind)
			}
			return nil
		},
	}
	addCmd.Flags().StringVar(&scopeFlag, "scope", memory.ScopeWorkspace, "Scope: user, workspace, or learning")
	addCmd.Flags().StringVar(&kindFlag, "kind", memory.KindFact, "Kind: fact, preference, correction, pattern, pitfall, or decision")
	addCmd.Flags().StringVar(&keyFlag, "key", "", "Optional stable key for upserting")
	addCmd.Flags().BoolVar(&pinnedFlag, "pin", false, "Pin this memory entry")

	forgetCmd := &cobra.Command{
		Use:   "forget <id>",
		Short: "Delete a persistent memory entry by ID",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openMemoryStoreCLI()
			if err != nil {
				return err
			}
			defer store.Close()
			if err := store.Forget(args[0], true); err != nil {
				return err
			}
			fmt.Printf("✓ Deleted memory %s\n", args[0])
			return nil
		},
	}

	pinCmd := &cobra.Command{
		Use:   "pin <id>",
		Short: "Pin a memory entry",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openMemoryStoreCLI()
			if err != nil {
				return err
			}
			defer store.Close()
			if _, err := store.SetPinned(args[0], true); err != nil {
				return err
			}
			fmt.Printf("✓ Pinned memory %s\n", args[0])
			return nil
		},
	}

	unpinCmd := &cobra.Command{
		Use:   "unpin <id>",
		Short: "Unpin a memory entry",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openMemoryStoreCLI()
			if err != nil {
				return err
			}
			defer store.Close()
			if _, err := store.SetPinned(args[0], false); err != nil {
				return err
			}
			fmt.Printf("✓ Unpinned memory %s\n", args[0])
			return nil
		},
	}

	lockCmd := &cobra.Command{
		Use:   "lock <id>",
		Short: "Lock a memory entry so the agent cannot modify or delete it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openMemoryStoreCLI()
			if err != nil {
				return err
			}
			defer store.Close()
			if _, err := store.SetLocked(args[0], true); err != nil {
				return err
			}
			fmt.Printf("✓ Locked memory %s\n", args[0])
			return nil
		},
	}

	unlockCmd := &cobra.Command{
		Use:   "unlock <id>",
		Short: "Unlock a memory entry",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openMemoryStoreCLI()
			if err != nil {
				return err
			}
			defer store.Close()
			if _, err := store.SetLocked(args[0], false); err != nil {
				return err
			}
			fmt.Printf("✓ Unlocked memory %s\n", args[0])
			return nil
		},
	}

	episodesCmd := &cobra.Command{
		Use:   "episodes",
		Short: "List recent harness execution episodes for self-improvement telemetry",
		RunE: func(cmd *cobra.Command, args []string) error {
			store, ws, err := openMemoryStoreCLI()
			if err != nil {
				return err
			}
			defer store.Close()
			if allWorkspaces {
				ws = ""
			}
			eps, err := store.ListEpisodes(ws, 20)
			if err != nil {
				return err
			}
			if len(eps) == 0 {
				fmt.Println("No harness episodes recorded yet.")
				return nil
			}
			for _, ep := range eps {
				fmt.Printf("%s  %s  outcome=%-5s tools=%-2d errs=%-2d learned=%-5v  %s\n",
					ep.CreatedAt.Format("2006-01-02 15:04"), ep.ID, ep.Outcome, ep.ToolCalls, ep.ToolErrors, ep.LessonExtracted, ep.PromptSummary)
			}
			return nil
		},
	}
	episodesCmd.Flags().BoolVar(&allWorkspaces, "all", false, "Include episodes from all workspaces")

	memCmd.AddCommand(listCmd, coreCmd, searchCmd, addCmd, forgetCmd, pinCmd, unpinCmd, lockCmd, unlockCmd, episodesCmd)
	return memCmd
}

func newSkillsCommand() *cobra.Command {
	var includeAll bool

	skillsCmd := &cobra.Command{
		Use:   "skills",
		Short: "Manage reusable procedural skills (SKILL.md)",
	}

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List installed and workspace skills",
		RunE: func(cmd *cobra.Command, args []string) error {
			store, ws, err := openSkillsStoreCLI()
			if err != nil {
				return err
			}
			all, err := store.List(ws, includeAll)
			if err != nil {
				return err
			}
			if len(all) == 0 {
				fmt.Println("No skills installed.")
				return nil
			}
			for _, sk := range all {
				flags := ""
				if sk.Usage.Pinned {
					flags += " [pinned]"
				}
				if sk.Usage.Locked {
					flags += " [locked]"
				}
				fmt.Printf("%-24s %-9s %-8s uses=%-3d%s  %s\n", sk.Name, sk.Source, sk.Usage.State, sk.Usage.UseCount, flags, sk.Description)
			}
			return nil
		},
	}
	listCmd.Flags().BoolVar(&includeAll, "all", false, "Include archived skills")

	showCmd := &cobra.Command{
		Use:   "show <name>",
		Short: "Display a skill's metadata and full SKILL.md body",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, ws, err := openSkillsStoreCLI()
			if err != nil {
				return err
			}
			sk, err := store.View(args[0], ws, false)
			if err != nil {
				return err
			}
			fmt.Printf("# %s (%s, %s, uses=%d, patches=%d, created_by=%s)\n%s\n\n%s\n",
				sk.Name, sk.Source, sk.Usage.State, sk.Usage.UseCount, sk.Usage.PatchCount, sk.Usage.CreatedBy, sk.Description, sk.Body)
			return nil
		},
	}

	pinCmd := &cobra.Command{
		Use:   "pin <name>",
		Short: "Pin a skill to protect it from archival and agent deletion",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openSkillsStoreCLI()
			if err != nil {
				return err
			}
			if err := store.SetPinned(args[0], true); err != nil {
				return err
			}
			fmt.Printf("✓ Pinned skill %q\n", args[0])
			return nil
		},
	}

	unpinCmd := &cobra.Command{
		Use:   "unpin <name>",
		Short: "Unpin a skill",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openSkillsStoreCLI()
			if err != nil {
				return err
			}
			if err := store.SetPinned(args[0], false); err != nil {
				return err
			}
			fmt.Printf("✓ Unpinned skill %q\n", args[0])
			return nil
		},
	}

	lockCmd := &cobra.Command{
		Use:   "lock <name>",
		Short: "Lock a skill so the agent cannot modify or archive it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openSkillsStoreCLI()
			if err != nil {
				return err
			}
			if err := store.SetLocked(args[0], true); err != nil {
				return err
			}
			fmt.Printf("✓ Locked skill %q\n", args[0])
			return nil
		},
	}

	unlockCmd := &cobra.Command{
		Use:   "unlock <name>",
		Short: "Unlock a skill",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openSkillsStoreCLI()
			if err != nil {
				return err
			}
			if err := store.SetLocked(args[0], false); err != nil {
				return err
			}
			fmt.Printf("✓ Unlocked skill %q\n", args[0])
			return nil
		},
	}

	archiveCmd := &cobra.Command{
		Use:   "archive <name>",
		Short: "Archive a skill into .archive/ (recoverable)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openSkillsStoreCLI()
			if err != nil {
				return err
			}
			if err := store.Archive(args[0], skills.ActorUser, "", "archived via CLI"); err != nil {
				return err
			}
			fmt.Printf("✓ Archived skill %q\n", args[0])
			return nil
		},
	}

	restoreCmd := &cobra.Command{
		Use:   "restore <name>",
		Short: "Restore an archived skill back to active",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openSkillsStoreCLI()
			if err != nil {
				return err
			}
			if _, err := store.Restore(args[0], skills.ActorUser, ""); err != nil {
				return err
			}
			fmt.Printf("✓ Restored skill %q\n", args[0])
			return nil
		},
	}

	skillsCmd.AddCommand(listCmd, showCmd, pinCmd, unpinCmd, lockCmd, unlockCmd, archiveCmd, restoreCmd)
	return skillsCmd
}

func newCuratorCommand() *cobra.Command {
	var dryRun bool
	var skillFilter string
	var limitFlag int

	curatorCmd := &cobra.Command{
		Use:   "curator",
		Short: "Inspect and control Perrin's skill curator lifecycle and audit ledger",
	}

	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Show curator status, counts, pinned/locked skills, and LRU list",
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openSkillsStoreCLI()
			if err != nil {
				return err
			}
			st, err := store.CuratorStatus()
			if err != nil {
				return err
			}
			fmt.Printf("Curator status (paused=%v)\n", st.Paused)
			fmt.Printf("  Managed:   %d (active=%d, stale=%d, archived=%d)\n", st.ManagedTotal, st.Active, st.Stale, st.Archived)
			fmt.Printf("  Unmanaged: %d\n", st.Unmanaged)
			if st.LastRunAt != nil {
				fmt.Printf("  Last run:  %s\n", st.LastRunAt.Format(time.RFC3339))
			} else {
				fmt.Println("  Last run:  never")
			}
			if len(st.Pinned) > 0 {
				fmt.Printf("  Pinned:    %s\n", strings.Join(st.Pinned, ", "))
			}
			if len(st.Locked) > 0 {
				fmt.Printf("  Locked:    %s\n", strings.Join(st.Locked, ", "))
			}
			if len(st.LeastRecentlyUsed) > 0 {
				fmt.Println("  Least recently used:")
				for _, l := range st.LeastRecentlyUsed {
					fmt.Printf("    - %s (%s, uses=%d, last=%s)\n", l.Name, l.State, l.UseCount, l.LastActivity.Format("2006-01-02"))
				}
			}
			return nil
		},
	}

	runCmd := &cobra.Command{
		Use:   "run",
		Short: "Run the deterministic skill curator pass now",
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openSkillsStoreCLI()
			if err != nil {
				return err
			}
			cfg, err := loadCLIConfig()
			if err != nil {
				cfg = config.DefaultConfig()
			}
			curCfg := skills.CuratorConfig{
				Enabled:          true,
				IntervalHours:    cfg.Skills.CuratorIntervalHours,
				StaleAfterDays:   cfg.Skills.StaleAfterDays,
				ArchiveAfterDays: cfg.Skills.ArchiveAfterDays,
			}
			report, err := store.RunCurator(curCfg, time.Now().UTC(), dryRun, true)
			if err != nil {
				return err
			}
			mode := "applied"
			if dryRun {
				mode = "dry-run"
			}
			fmt.Printf("Curator pass (%s): checked=%d, marked_stale=%d, archived=%d, protected=%d\n",
				mode, report.Checked, len(report.MarkedStale), len(report.Archived), len(report.Protected))
			return nil
		},
	}
	runCmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview transitions without mutating skills")

	pauseCmd := &cobra.Command{
		Use:   "pause",
		Short: "Pause automatic curator runs",
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openSkillsStoreCLI()
			if err != nil {
				return err
			}
			if err := store.SetCuratorPaused(true); err != nil {
				return err
			}
			fmt.Println("✓ Curator paused")
			return nil
		},
	}

	resumeCmd := &cobra.Command{
		Use:   "resume",
		Short: "Resume automatic curator runs",
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openSkillsStoreCLI()
			if err != nil {
				return err
			}
			if err := store.SetCuratorPaused(false); err != nil {
				return err
			}
			fmt.Println("✓ Curator resumed")
			return nil
		},
	}

	adoptCmd := &cobra.Command{
		Use:   "adopt <skill>",
		Short: "Hand an unmanaged skill over to the curator lifecycle",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openSkillsStoreCLI()
			if err != nil {
				return err
			}
			if err := store.Adopt(args[0]); err != nil {
				return err
			}
			fmt.Printf("✓ Adopted skill %q\n", args[0])
			return nil
		},
	}

	ledgerCmd := &cobra.Command{
		Use:   "ledger",
		Short: "Inspect the skill mutation audit ledger",
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openSkillsStoreCLI()
			if err != nil {
				return err
			}
			entries, err := store.Ledger(skillFilter, limitFlag)
			if err != nil {
				return err
			}
			if len(entries) == 0 {
				fmt.Println("Skill audit ledger is empty.")
				return nil
			}
			for _, e := range entries {
				fmt.Printf("%s  %s  %-7s %-8s %-20s  %s\n",
					e.ID, e.Timestamp.Format("2006-01-02 15:04"), e.Actor, e.Action, e.Skill, e.Reason)
			}
			return nil
		},
	}
	ledgerCmd.Flags().StringVar(&skillFilter, "skill", "", "Filter ledger by skill name")
	ledgerCmd.Flags().IntVar(&limitFlag, "limit", 20, "Maximum entries to display")

	rollbackCmd := &cobra.Command{
		Use:   "rollback <entry-id>",
		Short: "Undo a single skill mutation using the content-addressed blob store",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, _, err := openSkillsStoreCLI()
			if err != nil {
				return err
			}
			rec, err := store.Rollback(args[0])
			if err != nil {
				return err
			}
			fmt.Printf("✓ Rolled back %s (skill %q); safety entry %s recorded\n", args[0], rec.Skill, rec.ID)
			return nil
		},
	}

	curatorCmd.AddCommand(statusCmd, runCmd, pauseCmd, resumeCmd, adoptCmd, ledgerCmd, rollbackCmd)
	return curatorCmd
}
