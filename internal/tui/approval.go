package tui

import (
	"encoding/json"
	"strings"

	"github.com/mevarx/Perrin/internal/safetext"
	"github.com/mevarx/Perrin/internal/tools"
)

type ApprovalRequest struct {
	SingleUse       bool
	TrustedReadOnly []string
	ToolName        string
	Args            json.RawMessage
	Preview         string
	// Danger, when non-empty, marks the call as potentially destructive: the
	// modal starts focused on Deny and restyles the approving button negative.
	Danger string
	// ReplyCh carries the legacy yes/no answer. It is nil when the requester
	// made a choice-aware request.
	ReplyCh chan bool
	// ChoiceCh carries the full decision for choice-aware requesters.
	ChoiceCh chan tools.ApprovalChoice
}

type ApprovalBridge struct {
	RequestCh chan ApprovalRequest
}

// approvalScopeSummary explains the effective decision scope without implying
// that an optional grant broadens beyond the permissions the gate already
// recognizes. Names are sanitized because they originate outside the renderer.
func approvalScopeSummary(req ApprovalRequest) []string {
	lines := []string{"This call only by default."}
	if req.ToolName == "/commit" {
		lines = append(lines,
			"Exact-argument session grant: unavailable for /commit.",
			"Read-only turn: unavailable for /commit.",
		)
		return lines
	}
	if req.SingleUse {
		lines = append(lines, "Exact-argument session grant: unavailable for this one-time request.")
	} else {
		lines = append(lines, "Exact-argument session grant: matching args this session.")
	}

	readOnlyTools := make([]string, 0, len(req.TrustedReadOnly))
	for _, name := range req.TrustedReadOnly {
		name = strings.TrimSpace(safetext.Sanitize(name))
		if name != "" {
			readOnlyTools = append(readOnlyTools, name)
		}
	}
	if len(readOnlyTools) == 0 {
		lines = append(lines, "Read-only turn: no trusted read-only MCP tools are listed.")
	} else {
		lines = append(lines, "Read-only turn: "+strings.Join(readOnlyTools, ", ")+".")
	}
	return lines
}

func NewApprovalBridge() *ApprovalBridge {
	return &ApprovalBridge{
		RequestCh: make(chan ApprovalRequest, 1),
	}
}

// RequestApproval is the legacy yes/no request. Grant and read-only choices
// still approve the pending call; only the additional scope is dropped.
func (b *ApprovalBridge) RequestApproval(toolName string, args json.RawMessage, preview string) (bool, error) {
	choice, err := b.RequestApprovalChoice(toolName, args, preview)
	if err != nil {
		return false, err
	}
	return choice.Approved(), nil
}

// RequestApprovalChoice asks the TUI for a full decision. The gate installs
// this as OnPresentChoice so grants and the per-turn read-only flag can be
// expressed from the modal.
//
// Limitation: the TUI has no argument editor, so ApprovalChoice.ApprovalEdit
// is never produced here. The plain loop wires tools.ApprovalGate.EditArgs;
// the TUI deliberately offers only y/a/r/n (no argument editing).
func (b *ApprovalBridge) RequestApprovalChoice(toolName string, args json.RawMessage, preview string) (tools.ApprovalChoice, error) {
	choiceCh := make(chan tools.ApprovalChoice, 1)
	b.RequestCh <- ApprovalRequest{
		ToolName: toolName,
		Args:     args,
		Preview:  preview,
		ChoiceCh: choiceCh,
	}
	return <-choiceCh, nil
}

// RequestApprovalPrompt is the choice-aware request: it carries the
// classifier's danger reason so the modal starts focused on Deny with the
// warning line (the modal already renders ApprovalRequest.Danger). The
// gate installs this as OnPresentPrompt; the bridge stays the prompt
// transport while bus observers receive the same request in parallel.
func (b *ApprovalBridge) RequestApprovalPrompt(p tools.ApprovalPrompt) (tools.ApprovalChoice, error) {
	choiceCh := make(chan tools.ApprovalChoice, 1)
	b.RequestCh <- ApprovalRequest{
		TrustedReadOnly: p.TrustedReadOnly,
		SingleUse:       p.SingleUse,
		ToolName:        p.ToolName,
		Args:            p.Args,
		Preview:         p.Preview,
		Danger:          p.Danger,
		ChoiceCh:        choiceCh,
	}
	return <-choiceCh, nil
}
