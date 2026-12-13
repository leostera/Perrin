package session

import (
	"fmt"
	"strings"
	"time"
)

// SearchHit represents one matching message from a previous session transcript.
type SearchHit struct {
	SessionID    string    `json:"session_id"`
	SessionTitle string    `json:"session_title"`
	Role         string    `json:"role"`
	Snippet      string    `json:"snippet"`
	CreatedAt    time.Time `json:"created_at"`
}

// SearchMessages searches persisted session transcripts for query, strictly
// scoped to workspace when non-empty so transcripts from other repositories
// cannot leak across workspaces. System prompts are excluded.
func (s *SessionStore) SearchMessages(workspace, query string, limit int) ([]SearchHit, error) {
	if s == nil {
		return nil, nil
	}
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(terms) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	conds := []string{"m.role IN ('user', 'assistant')"}
	args := []any{}
	if norm := normalizeWorkspace(workspace); norm != "" {
		conds = append(conds, "s.workspace = ?")
		args = append(args, norm)
	}
	for _, term := range terms {
		conds = append(conds, "LOWER(m.content) LIKE ?")
		args = append(args, "%"+term+"%")
	}

	q := `
		SELECT m.session_id, s.title, m.role, m.content, m.created_at
		FROM messages m
		JOIN sessions s ON s.id = m.session_id
		WHERE ` + strings.Join(conds, " AND ") + `
		ORDER BY m.created_at DESC
		LIMIT ?
	`
	args = append(args, limit)

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to search sessions: %w", err)
	}
	defer rows.Close()

	var hits []SearchHit
	for rows.Next() {
		var h SearchHit
		var content string
		if err := rows.Scan(&h.SessionID, &h.SessionTitle, &h.Role, &content, &h.CreatedAt); err != nil {
			return nil, fmt.Errorf("failed to scan session search hit: %w", err)
		}
		h.Snippet = extractSnippet(content, terms[0], 260)
		hits = append(hits, h)
	}
	return hits, rows.Err()
}

func extractSnippet(content, needle string, maxRunes int) string {
	clean := strings.Join(strings.Fields(content), " ")
	runes := []rune(clean)
	if len(runes) <= maxRunes {
		return clean
	}
	lower := strings.ToLower(clean)
	byteIdx := strings.Index(lower, needle)
	start := 0
	if byteIdx > 0 {
		runeIdx := len([]rune(clean[:byteIdx]))
		if runeIdx > maxRunes/3 {
			start = runeIdx - maxRunes/3
		}
	}
	end := start + maxRunes
	if end > len(runes) {
		end = len(runes)
		if end-maxRunes > 0 {
			start = end - maxRunes
		}
	}
	var sb strings.Builder
	if start > 0 {
		sb.WriteString("...")
	}
	sb.WriteString(string(runes[start:end]))
	if end < len(runes) {
		sb.WriteString("...")
	}
	return sb.String()
}
