package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// explorationGroup is a contiguous run of successful, read-only discovery
// results. Diff-bearing results stay individual so their changes remain visible.
type explorationGroup struct {
	start   int
	end     int
	summary string
}

func explorationKind(msg ChatMessage) (string, bool) {
	if msg.Role != RoleTool || !msg.Done || msg.Diff != "" {
		return "", false
	}
	name := ""
	for _, field := range strings.Fields(msg.Label) {
		switch field {
		case "file_read", "code_search", "memory_search", "skill_view":
			name = field
		}
	}
	switch name {
	case "file_read":
		return "read", true
	case "code_search":
		return "search", true
	case "memory_search":
		return "memory lookup", true
	case "skill_view":
		return "skill lookup", true
	default:
		return "", false
	}
}

func explorationGroupStarting(messages []ChatMessage, start int) (explorationGroup, bool) {
	if start < 0 || start >= len(messages) {
		return explorationGroup{}, false
	}
	kind, ok := explorationKind(messages[start])
	if !ok {
		return explorationGroup{}, false
	}
	counts := map[string]int{kind: 1}
	end := start + 1
	for end < len(messages) {
		kind, ok := explorationKind(messages[end])
		if !ok {
			break
		}
		counts[kind]++
		end++
	}
	if end-start < 2 {
		return explorationGroup{}, false
	}
	return explorationGroup{
		start:   start,
		end:     end - 1,
		summary: explorationGroupSummary(end-start, counts),
	}, true
}

func explorationGroupContaining(messages []ChatMessage, index int) (explorationGroup, bool) {
	if index < 0 || index >= len(messages) {
		return explorationGroup{}, false
	}
	start := index
	for start > 0 {
		if _, ok := explorationKind(messages[start-1]); !ok {
			break
		}
		start--
	}
	group, ok := explorationGroupStarting(messages, start)
	return group, ok && index <= group.end
}

func explorationGroupSummary(total int, counts map[string]int) string {
	parts := []string{pluralCount(total, "exploration", "explorations")}
	for _, kind := range []string{"read", "search", "memory lookup", "skill lookup"} {
		if count := counts[kind]; count > 0 {
			parts = append(parts, pluralCount(count, kind, pluralKind(kind)))
		}
	}
	return strings.Join(parts, " · ")
}

func pluralKind(kind string) string {
	switch kind {
	case "memory lookup":
		return "memory lookups"
	case "skill lookup":
		return "skill lookups"
	case "search":
		return "searches"
	default:
		return kind + "s"
	}
}

func pluralCount(n int, singular, plural string) string {
	word := singular
	if n != 1 {
		word = plural
	}
	return strings.TrimSpace(strings.Join([]string{itoa(n), word}, " "))
}

func itoa(n int) string {
	// Counts are bounded by the message slice length; avoid pulling formatting
	// machinery into the per-frame summary path.
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func explorationGroupStateKey(start int) int { return -start - 1 }

func (m *Model) explorationGroupExpanded(start int) bool {
	return m.expanded[explorationGroupStateKey(start)]
}

func (m *Model) setExplorationGroupExpanded(start int, expanded bool) {
	if m.expanded == nil {
		m.expanded = make(map[int]bool)
	}
	m.expanded[explorationGroupStateKey(start)] = expanded
}

func (m *Model) renderExplorationGroupHeader(group explorationGroup, expanded, focused bool) string {
	chevron, action := "▸", "Space to expand"
	if expanded {
		chevron, action = "▾", "Space to collapse"
	}
	width := m.chatLineWidth()
	titleText := chevron + " " + group.summary
	hintText := "  " + action
	if lipgloss.Width(titleText)+lipgloss.Width(hintText) > width {
		compactSummary, _, _ := strings.Cut(group.summary, " · ")
		titleText = chevron + " " + compactSummary
	}
	if lipgloss.Width(titleText)+lipgloss.Width(hintText) > width {
		titleText = truncateToWidth(titleText, max(1, width-lipgloss.Width(hintText)))
	}
	if lipgloss.Width(titleText)+lipgloss.Width(hintText) > width {
		hintText = truncateToWidth(hintText, max(0, width-lipgloss.Width(titleText)))
	}
	label := lipgloss.NewStyle().Foreground(activeTheme.Tokens.Success).Bold(true).Render(titleText)
	hint := lipgloss.NewStyle().Foreground(activeTheme.Tokens.FgMoreSubtle).Render(hintText)
	return gutter(RoleTool, focused) + label + hint
}

// renderExplorationChild deliberately renders the complete result inside an
// expanded group. The group is the collapse boundary; nested affordances would
// advertise a control that is otherwise ambiguous with collapsing the group.
func (m *Model) renderExplorationChild(i int, msg ChatMessage, focused bool) string {
	body := strings.TrimRight(m.renderMessage(msg), "\n")
	lines := strings.Split(body, "\n")
	off := m.hOffset[i]
	prefix := gutter(msg.Role, focused)
	out := make([]string, len(lines))
	for j, line := range lines {
		if off > 0 {
			line = ansi.TruncateLeft(line, off, "")
		}
		out[j] = prefix + truncateToWidth(line, m.chatLineWidth())
	}
	return strings.Join(out, "\n")
}

func renderedHeight(s string) int {
	if s == "" {
		return 0
	}
	return lipgloss.Height(s)
}
