package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/mevarx/Perrin/internal/skills"
)

// SkillViewTool lists available reusable skills or loads a specific skill's full
// SKILL.md instructions on demand (progressive disclosure).
type SkillViewTool struct {
	Store         *skills.Store
	WorkspaceRoot string
}

type skillViewArgs struct {
	Name            string `json:"name,omitempty"`
	Query           string `json:"query,omitempty"`
	IncludeArchived bool   `json:"include_archived,omitempty"`
}

func (t *SkillViewTool) Spec() ToolSpec {
	return ToolSpec{
		Name:        "skill_view",
		Description: "List reusable skills or read a specific skill's full SKILL.md procedure by name. Call this before applying a skill from the Active Skills index.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"name": {
					"type": "string",
					"description": "Skill name to read in full (omit to list available skills)"
				},
				"query": {
					"type": "string",
					"description": "Optional substring filter when listing skills"
				},
				"include_archived": {
					"type": "boolean",
					"description": "Include archived skills when listing"
				}
			}
		}`),
	}
}

func (t *SkillViewTool) RequiresApproval() bool { return false }
func (t *SkillViewTool) ReadOnly() bool         { return true }
func (t *SkillViewTool) Action() string         { return "read" }

func (t *SkillViewTool) Execute(_ context.Context, args json.RawMessage) (Result, error) {
	if t.Store == nil {
		return Result{Error: "skills store is not configured"}, nil
	}
	var a skillViewArgs
	if len(args) > 0 {
		if err := json.Unmarshal(args, &a); err != nil {
			return Result{Error: fmt.Sprintf("invalid arguments: %v", err)}, nil
		}
	}

	if name := strings.TrimSpace(a.Name); name != "" {
		sk, err := t.Store.View(name, t.WorkspaceRoot, true)
		if err != nil {
			return Result{Error: err.Error()}, nil
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("# Skill: %s (%s, %s", sk.Name, sk.Source, sk.Usage.State))
		if sk.Usage.Pinned {
			sb.WriteString(", pinned")
		}
		if sk.Usage.Locked {
			sb.WriteString(", locked")
		}
		sb.WriteString(")\n")
		if sk.Description != "" {
			sb.WriteString("Description: " + sk.Description + "\n")
		}
		if len(sk.Tags) > 0 {
			sb.WriteString("Tags: " + strings.Join(sk.Tags, ", ") + "\n")
		}
		sb.WriteString("\n")
		sb.WriteString(sk.Body)
		return Result{Output: sb.String()}, nil
	}

	all, err := t.Store.List(t.WorkspaceRoot, a.IncludeArchived)
	if err != nil {
		return Result{Error: err.Error()}, nil
	}
	q := strings.ToLower(strings.TrimSpace(a.Query))
	var matched []skills.Skill
	for _, sk := range all {
		if q == "" ||
			strings.Contains(strings.ToLower(sk.Name), q) ||
			strings.Contains(strings.ToLower(sk.Description), q) ||
			strings.Contains(strings.ToLower(strings.Join(sk.Tags, " ")), q) {
			matched = append(matched, sk)
		}
	}
	if len(matched) == 0 {
		return Result{Output: "No matching skills found."}, nil
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Available skills (%d):\n", len(matched)))
	for _, sk := range matched {
		sb.WriteString(fmt.Sprintf("- %s (%s, uses=%d", sk.Name, sk.Usage.State, sk.Usage.UseCount))
		if sk.Usage.Pinned {
			sb.WriteString(", pinned")
		}
		if sk.Usage.Locked {
			sb.WriteString(", locked")
		}
		sb.WriteString("): ")
		sb.WriteString(sk.Description)
		sb.WriteByte('\n')
	}
	return Result{Output: strings.TrimSpace(sb.String())}, nil
}

// SkillManageTool lets the agent create, refine, patch, archive, or restore
// reusable procedural skills with audit ledger tracking and lock/pin enforcement.
type SkillManageTool struct {
	Store           *skills.Store
	SessionID       func() string
	RequireApproval bool
	// CreatedBy records provenance on newly created skills ("learn" for foreground,
	// "agent" for background self-improvement review).
	CreatedBy string
	Actor     string
}

type skillManageArgs struct {
	Action      string   `json:"action"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Body        string   `json:"body,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Triggers    []string `json:"triggers,omitempty"`
	Find        string   `json:"find,omitempty"`
	Replace     string   `json:"replace,omitempty"`
	Reason      string   `json:"reason,omitempty"`
}

func (t *SkillManageTool) Spec() ToolSpec {
	return ToolSpec{
		Name:        "skill_manage",
		Description: "Create, edit, patch, archive, or restore reusable procedural skills (SKILL.md) learned from solved problems, workflows, or pitfalls. Every mutation is recorded in the rollbackable audit ledger. Locked skills cannot be modified; pinned skills cannot be archived.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"required": ["action", "name"],
			"properties": {
				"action": {
					"type": "string",
					"enum": ["create", "edit", "patch", "archive", "restore"],
					"description": "Skill mutation to perform"
				},
				"name": {
					"type": "string",
					"description": "Lowercase skill name (letters, digits, '-', '_')"
				},
				"description": {
					"type": "string",
					"description": "Short one-line summary of when to use this skill"
				},
				"body": {
					"type": "string",
					"description": "Markdown procedure, steps, checks, and pitfalls"
				},
				"tags": {
					"type": "array",
					"items": {"type": "string"},
					"description": "Optional categorization tags"
				},
				"triggers": {
					"type": "array",
					"items": {"type": "string"},
					"description": "Optional keywords or tasks that trigger this skill"
				},
				"find": {
					"type": "string",
					"description": "Exact unique substring to replace (for action='patch')"
				},
				"replace": {
					"type": "string",
					"description": "Replacement text (for action='patch')"
				},
				"reason": {
					"type": "string",
					"description": "Short audit note explaining why this skill was created or changed"
				}
			}
		}`),
	}
}

func (t *SkillManageTool) RequiresApproval() bool { return t.RequireApproval }
func (t *SkillManageTool) Action() string         { return "write" }

func (t *SkillManageTool) Execute(_ context.Context, args json.RawMessage) (Result, error) {
	if t.Store == nil {
		return Result{Error: "skills store is not configured", SkipVerification: true}, nil
	}
	var a skillManageArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return Result{Error: fmt.Sprintf("invalid arguments: %v", err), SkipVerification: true}, nil
	}

	sid := ""
	if t.SessionID != nil {
		sid = t.SessionID()
	}
	actor := t.Actor
	if actor == "" {
		actor = skills.ActorAgent
	}
	createdBy := t.CreatedBy
	if createdBy == "" {
		createdBy = skills.OriginLearn
	}

	switch strings.ToLower(strings.TrimSpace(a.Action)) {
	case "create":
		sk, err := t.Store.Create(skills.CreateInput{
			Name:        a.Name,
			Description: a.Description,
			Body:        a.Body,
			Tags:        a.Tags,
			Triggers:    a.Triggers,
			CreatedBy:   createdBy,
			Actor:       actor,
			SessionID:   sid,
			Reason:      a.Reason,
		})
		if err != nil {
			return Result{Error: err.Error(), SkipVerification: true}, nil
		}
		return Result{
			Output:           fmt.Sprintf("Created skill %q (%s).", sk.Name, sk.Description),
			SkipVerification: true,
		}, nil

	case "edit":
		sk, err := t.Store.Edit(a.Name, a.Description, a.Body, a.Tags, a.Triggers, actor, sid, a.Reason)
		if err != nil {
			return Result{Error: err.Error(), SkipVerification: true}, nil
		}
		return Result{
			Output:           fmt.Sprintf("Updated skill %q (patches=%d).", sk.Name, sk.Usage.PatchCount),
			SkipVerification: true,
		}, nil

	case "patch":
		sk, err := t.Store.Patch(a.Name, a.Find, a.Replace, actor, sid, a.Reason)
		if err != nil {
			return Result{Error: err.Error(), SkipVerification: true}, nil
		}
		return Result{
			Output:           fmt.Sprintf("Patched skill %q (patches=%d).", sk.Name, sk.Usage.PatchCount),
			SkipVerification: true,
		}, nil

	case "archive":
		if err := t.Store.Archive(a.Name, actor, sid, a.Reason); err != nil {
			return Result{Error: err.Error(), SkipVerification: true}, nil
		}
		return Result{
			Output:           fmt.Sprintf("Archived skill %q (recoverable via restore).", a.Name),
			SkipVerification: true,
		}, nil

	case "restore":
		sk, err := t.Store.Restore(a.Name, actor, sid)
		if err != nil {
			return Result{Error: err.Error(), SkipVerification: true}, nil
		}
		return Result{
			Output:           fmt.Sprintf("Restored skill %q to active.", sk.Name),
			SkipVerification: true,
		}, nil

	default:
		return Result{
			Error:            fmt.Sprintf("unknown skill action %q (expected create, edit, patch, archive, or restore)", a.Action),
			SkipVerification: true,
		}, nil
	}
}
