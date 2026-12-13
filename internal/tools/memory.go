package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/mevarx/Perrin/internal/memory"
)

// SessionSearchHit is one matching snippet from a past workspace session transcript.
type SessionSearchHit struct {
	SessionID string
	Date      string
	Role      string
	Snippet   string
}

// MemorySearchTool searches persistent long-term memory and optionally past
// workspace session transcripts. It is strictly read-only and never modifies files.
type MemorySearchTool struct {
	Store          *memory.Store
	SearchSessions func(workspace, query string, limit int) ([]SessionSearchHit, error)
	WorkspaceRoot  string
}

type memorySearchArgs struct {
	Query           string `json:"query"`
	Scope           string `json:"scope,omitempty"`
	Kind            string `json:"kind,omitempty"`
	Tag             string `json:"tag,omitempty"`
	Limit           int    `json:"limit,omitempty"`
	IncludeSessions bool   `json:"include_sessions,omitempty"`
}

func (t *MemorySearchTool) Spec() ToolSpec {
	return ToolSpec{
		Name:        "memory_search",
		Description: "Search persistent cross-session memory (user preferences, workspace facts, pitfalls, and past learnings). Set include_sessions=true to also search past conversation transcripts for this workspace.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"query": {
					"type": "string",
					"description": "Search query (leave empty to list top memories)"
				},
				"scope": {
					"type": "string",
					"enum": ["user", "workspace", "learning"],
					"description": "Optional scope filter"
				},
				"kind": {
					"type": "string",
					"enum": ["fact", "preference", "correction", "pattern", "pitfall", "decision"],
					"description": "Optional memory kind filter"
				},
				"tag": {
					"type": "string",
					"description": "Optional tag filter"
				},
				"limit": {
					"type": "integer",
					"description": "Maximum results to return (default 10, max 30)"
				},
				"include_sessions": {
					"type": "boolean",
					"description": "Also search past conversation transcripts in this workspace"
				}
			}
		}`),
	}
}

func (t *MemorySearchTool) RequiresApproval() bool { return false }
func (t *MemorySearchTool) ReadOnly() bool         { return true }
func (t *MemorySearchTool) Action() string         { return "search" }

func (t *MemorySearchTool) Execute(_ context.Context, args json.RawMessage) (Result, error) {
	if t.Store == nil {
		return Result{Error: "persistent memory store is not configured"}, nil
	}
	var a memorySearchArgs
	if len(args) > 0 {
		if err := json.Unmarshal(args, &a); err != nil {
			return Result{Error: fmt.Sprintf("invalid arguments: %v", err)}, nil
		}
	}
	limit := a.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > 30 {
		limit = 30
	}

	entries, err := t.Store.Search(memory.SearchOptions{
		Query:       a.Query,
		Scope:       a.Scope,
		Workspace:   t.WorkspaceRoot,
		Kind:        a.Kind,
		Tag:         a.Tag,
		Limit:       limit,
		RecordUsage: true,
	})
	if err != nil {
		return Result{Error: err.Error()}, nil
	}

	var sb strings.Builder
	if len(entries) == 0 {
		sb.WriteString("No matching persistent memories found.")
	} else {
		sb.WriteString(fmt.Sprintf("Found %d persistent memory entries:\n", len(entries)))
		for _, e := range entries {
			sb.WriteString(fmt.Sprintf("- [%s] (%s/%s", e.ID, e.Scope, e.Kind))
			if e.Key != "" {
				sb.WriteString(", key=" + e.Key)
			}
			if e.Pinned {
				sb.WriteString(", pinned")
			}
			if e.Locked {
				sb.WriteString(", locked")
			}
			sb.WriteString("): ")
			sb.WriteString(e.Content)
			if len(e.Tags) > 0 {
				sb.WriteString(" [tags: " + strings.Join(e.Tags, ", ") + "]")
			}
			sb.WriteByte('\n')
		}
	}

	if a.IncludeSessions && strings.TrimSpace(a.Query) != "" && t.SearchSessions != nil {
		hits, serr := t.SearchSessions(t.WorkspaceRoot, a.Query, limit)
		if serr == nil && len(hits) > 0 {
			sb.WriteString(fmt.Sprintf("\nPast workspace session matches (%d):\n", len(hits)))
			for _, h := range hits {
				sb.WriteString(fmt.Sprintf("- [%s %s] (%s): %s\n", h.SessionID, h.Date, h.Role, h.Snippet))
			}
		}
	}

	return Result{Output: strings.TrimSpace(sb.String())}, nil
}

// MemoryManageTool lets the agent persist, update, pin, or forget durable facts,
// user preferences, corrections, and pitfalls in Perrin's private memory store.
type MemoryManageTool struct {
	Store           *memory.Store
	WorkspaceRoot   string
	SessionID       func() string
	RequireApproval bool
	Source          string // defaults to "agent"; reflection passes "reflection"
}

type memoryManageArgs struct {
	Action  string   `json:"action"`
	ID      string   `json:"id,omitempty"`
	Scope   string   `json:"scope,omitempty"`
	Kind    string   `json:"kind,omitempty"`
	Key     string   `json:"key,omitempty"`
	Content string   `json:"content,omitempty"`
	Tags    []string `json:"tags,omitempty"`
	Pinned  bool     `json:"pinned,omitempty"`
}

func (t *MemoryManageTool) Spec() ToolSpec {
	return ToolSpec{
		Name:        "memory_manage",
		Description: "Persist or maintain durable cross-session memory. Use action='remember' to store user preferences (scope='user'), project facts/conventions/pitfalls (scope='workspace'), or searchable lessons (scope='learning'). Use 'update', 'forget', 'pin', or 'unpin' with an entry id. Never store secrets or temporary task noise.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"required": ["action"],
			"properties": {
				"action": {
					"type": "string",
					"enum": ["remember", "update", "forget", "pin", "unpin"],
					"description": "Memory operation to perform"
				},
				"id": {
					"type": "string",
					"description": "Memory entry ID (required for update, forget, pin, unpin)"
				},
				"scope": {
					"type": "string",
					"enum": ["user", "workspace", "learning"],
					"description": "user (global preferences), workspace (project facts rendered in prompt), or learning (searchable episodic lesson)"
				},
				"kind": {
					"type": "string",
					"enum": ["fact", "preference", "correction", "pattern", "pitfall", "decision"],
					"description": "Category of the memory entry"
				},
				"key": {
					"type": "string",
					"description": "Optional stable key (e.g. 'test_command', 'code_style') to upsert instead of duplicating"
				},
				"content": {
					"type": "string",
					"description": "Concise, durable memory content (max 4096 bytes)"
				},
				"tags": {
					"type": "array",
					"items": {"type": "string"},
					"description": "Optional search tags"
				},
				"pinned": {
					"type": "boolean",
					"description": "Pin important entries so they stay prioritized in core memory"
				}
			}
		}`),
	}
}

func (t *MemoryManageTool) RequiresApproval() bool { return t.RequireApproval }
func (t *MemoryManageTool) Action() string         { return "write" }

func (t *MemoryManageTool) Execute(_ context.Context, args json.RawMessage) (Result, error) {
	if t.Store == nil {
		return Result{Error: "persistent memory store is not configured", SkipVerification: true}, nil
	}
	var a memoryManageArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return Result{Error: fmt.Sprintf("invalid arguments: %v", err), SkipVerification: true}, nil
	}

	sid := ""
	if t.SessionID != nil {
		sid = t.SessionID()
	}
	source := t.Source
	if source == "" {
		source = "agent"
	}

	switch strings.ToLower(strings.TrimSpace(a.Action)) {
	case "remember":
		entry, updated, err := t.Store.Remember(memory.RememberInput{
			Scope:     a.Scope,
			Workspace: t.WorkspaceRoot,
			Kind:      a.Kind,
			Key:       a.Key,
			Content:   a.Content,
			Tags:      a.Tags,
			Source:    source,
			SessionID: sid,
			Pinned:    a.Pinned,
		})
		if err != nil {
			return Result{Error: err.Error(), SkipVerification: true}, nil
		}
		verb := "Saved"
		if updated {
			verb = "Updated"
		}
		return Result{
			Output:           fmt.Sprintf("%s memory %s (%s/%s).", verb, entry.ID, entry.Scope, entry.Kind),
			SkipVerification: true,
		}, nil

	case "update":
		if strings.TrimSpace(a.ID) == "" {
			return Result{Error: "id is required for update", SkipVerification: true}, nil
		}
		in := memory.UpdateInput{}
		if strings.TrimSpace(a.Content) != "" {
			c := a.Content
			in.Content = &c
		}
		if strings.TrimSpace(a.Kind) != "" {
			k := a.Kind
			in.Kind = &k
		}
		if a.Tags != nil {
			in.Tags = a.Tags
			in.HasTags = true
		}
		entry, err := t.Store.Update(a.ID, in)
		if err != nil {
			return Result{Error: err.Error(), SkipVerification: true}, nil
		}
		return Result{
			Output:           fmt.Sprintf("Updated memory %s (%s/%s).", entry.ID, entry.Scope, entry.Kind),
			SkipVerification: true,
		}, nil

	case "forget":
		if strings.TrimSpace(a.ID) == "" {
			return Result{Error: "id is required for forget", SkipVerification: true}, nil
		}
		if err := t.Store.Forget(a.ID, false); err != nil {
			return Result{Error: err.Error(), SkipVerification: true}, nil
		}
		return Result{
			Output:           fmt.Sprintf("Forgot memory %s.", a.ID),
			SkipVerification: true,
		}, nil

	case "pin":
		if strings.TrimSpace(a.ID) == "" {
			return Result{Error: "id is required for pin", SkipVerification: true}, nil
		}
		entry, err := t.Store.SetPinned(a.ID, true)
		if err != nil {
			return Result{Error: err.Error(), SkipVerification: true}, nil
		}
		return Result{
			Output:           fmt.Sprintf("Pinned memory %s.", entry.ID),
			SkipVerification: true,
		}, nil

	case "unpin":
		if strings.TrimSpace(a.ID) == "" {
			return Result{Error: "id is required for unpin", SkipVerification: true}, nil
		}
		entry, err := t.Store.SetPinned(a.ID, false)
		if err != nil {
			return Result{Error: err.Error(), SkipVerification: true}, nil
		}
		return Result{
			Output:           fmt.Sprintf("Unpinned memory %s.", entry.ID),
			SkipVerification: true,
		}, nil

	default:
		return Result{
			Error:            fmt.Sprintf("unknown memory action %q (expected remember, update, forget, pin, or unpin)", a.Action),
			SkipVerification: true,
		}, nil
	}
}
