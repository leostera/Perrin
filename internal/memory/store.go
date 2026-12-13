package memory

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Scopes for persistent memories.
const (
	// ScopeUser stores global user preferences and profile facts across all workspaces.
	ScopeUser = "user"
	// ScopeWorkspace stores durable facts, conventions, and pitfalls for one workspace.
	ScopeWorkspace = "workspace"
	// ScopeLearning stores searchable episodic lessons and corrections for one workspace.
	ScopeLearning = "learning"
)

// Kinds classify memory entries for retrieval and prompt rendering.
const (
	KindFact       = "fact"
	KindPreference = "preference"
	KindCorrection = "correction"
	KindPattern    = "pattern"
	KindPitfall    = "pitfall"
	KindDecision   = "decision"
)

const (
	// MaxEntryBytes bounds a single memory entry so one note cannot bloat storage or prompts.
	MaxEntryBytes = 4096
	// DefaultMaxUserChars bounds the user-profile section in the system prompt.
	DefaultMaxUserChars = 2500
	// DefaultMaxWorkspaceChars bounds the workspace section in the system prompt.
	DefaultMaxWorkspaceChars = 4000
)

var (
	ErrNotFound = errors.New("memory entry not found")
	ErrLocked   = errors.New("memory entry is locked; unlock it via /memory or CLI first")
	ErrPinned   = errors.New("memory entry is pinned; unpin it before forgetting")
)

// Entry represents one persisted memory item.
type Entry struct {
	ID         string     `json:"id"`
	Scope      string     `json:"scope"`
	Workspace  string     `json:"workspace,omitempty"`
	Kind       string     `json:"kind"`
	Key        string     `json:"key,omitempty"`
	Content    string     `json:"content"`
	Tags       []string   `json:"tags,omitempty"`
	Source     string     `json:"source"`
	SessionID  string     `json:"session_id,omitempty"`
	Pinned     bool       `json:"pinned"`
	Locked     bool       `json:"locked"`
	UseCount   int        `json:"use_count"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

// RememberInput specifies a memory to create or upsert.
type RememberInput struct {
	Scope     string
	Workspace string
	Kind      string
	Key       string
	Content   string
	Tags      []string
	Source    string
	SessionID string
	Pinned    bool
}

// UpdateInput updates mutable fields on an existing memory.
type UpdateInput struct {
	Content *string
	Kind    *string
	Tags    []string
	HasTags bool
}

// ListFilter narrows List queries.
type ListFilter struct {
	Scope          string
	Workspace      string
	IncludeUser    bool
	Kind           string
	Tag            string
	PinnedOnly     bool
	Limit          int
	AllWorkspaces  bool
}

// SearchOptions controls full-text memory retrieval.
type SearchOptions struct {
	Query       string
	Scope       string
	Workspace   string
	Kind        string
	Tag         string
	Limit       int
	RecordUsage bool
}

// Episode records one structured agent turn outcome for self-improvement telemetry.
type Episode struct {
	ID                 string    `json:"id"`
	SessionID          string    `json:"session_id"`
	Workspace          string    `json:"workspace"`
	Provider           string    `json:"provider"`
	Model              string    `json:"model"`
	PromptSummary      string    `json:"prompt_summary"`
	ToolCalls          int       `json:"tool_calls"`
	ToolErrors         int       `json:"tool_errors"`
	Retries            int64     `json:"retries"`
	VerifyStatus       string    `json:"verify_status,omitempty"`
	RecoveredFromError bool      `json:"recovered_from_error"`
	VerifyRepaired     bool      `json:"verify_repaired"`
	UserSteered        bool      `json:"user_steered"`
	Outcome            string    `json:"outcome"`
	LessonExtracted    bool      `json:"lesson_extracted"`
	CreatedAt          time.Time `json:"created_at"`
}

// StoreStats summarizes memory and episode counts for observability (/stats, doctor).
type StoreStats struct {
	UserMemories      int  `json:"user_memories"`
	WorkspaceMemories int  `json:"workspace_memories"`
	LearningMemories  int  `json:"learning_memories"`
	PinnedMemories    int  `json:"pinned_memories"`
	LockedMemories    int  `json:"locked_memories"`
	Episodes          int  `json:"episodes"`
	FTSEnabled        bool `json:"fts_enabled"`
}

// Store persists cross-session memories and harness episodes in SQLite (with FTS5
// when available) and mirrors core user/workspace views to readable Markdown files.
type Store struct {
	db         *sql.DB
	dir        string
	ftsEnabled bool
	redact     func(string) string
	mu         sync.RWMutex
}

// Open opens or initializes a persistent memory store rooted at dir.
// redact is invoked on every written text field so secrets never land on disk.
func Open(dir string, redact func(string) string) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("memory directory cannot be empty")
	}
	if err := ensurePrivateDir(dir); err != nil {
		return nil, fmt.Errorf("failed to create memory directory %s: %w", dir, err)
	}

	dbPath := filepath.Join(dir, "memory.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open memory database %s: %w", dbPath, err)
	}
	db.SetMaxOpenConns(1)

	if _, err := db.Exec(`
		PRAGMA busy_timeout = 5000;
		PRAGMA foreign_keys = ON;
		PRAGMA journal_mode = WAL;
		PRAGMA synchronous = FULL;
	`); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to configure memory database: %w", err)
	}

	if err := chmodPrivateFile(dbPath); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to tighten memory database permissions: %w", err)
	}
	for _, sidecar := range []string{dbPath + "-wal", dbPath + "-shm"} {
		if err := chmodIfExists(sidecar, 0o600); err != nil {
			db.Close()
			return nil, fmt.Errorf("failed to tighten memory sidecar permissions: %w", err)
		}
	}

	s := &Store{
		db:     db,
		dir:    dir,
		redact: redact,
	}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to migrate memory database: %w", err)
	}
	return s, nil
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

// Dir returns the root directory of the memory store.
func (s *Store) Dir() string {
	if s == nil {
		return ""
	}
	return s.dir
}

// UserMarkdownPath returns the path to the mirrored global USER.md file.
func (s *Store) UserMarkdownPath() string {
	return filepath.Join(s.dir, "USER.md")
}

// WorkspaceMarkdownPath returns the path to the mirrored per-workspace MEMORY.md file.
func (s *Store) WorkspaceMarkdownPath(workspace string) string {
	return filepath.Join(s.dir, "workspaces", workspaceHash(workspace), "MEMORY.md")
}

func (s *Store) migrate() error {
	schema := `
	CREATE TABLE IF NOT EXISTS memories (
		id TEXT PRIMARY KEY,
		scope TEXT NOT NULL,
		workspace TEXT NOT NULL DEFAULT '',
		kind TEXT NOT NULL DEFAULT 'fact',
		key TEXT NOT NULL DEFAULT '',
		content TEXT NOT NULL,
		tags TEXT NOT NULL DEFAULT '',
		source TEXT NOT NULL DEFAULT 'agent',
		session_id TEXT NOT NULL DEFAULT '',
		pinned INTEGER NOT NULL DEFAULT 0,
		locked INTEGER NOT NULL DEFAULT 0,
		use_count INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL,
		last_used_at DATETIME
	);

	CREATE INDEX IF NOT EXISTS idx_memories_scope_ws ON memories(scope, workspace);
	CREATE INDEX IF NOT EXISTS idx_memories_key ON memories(scope, workspace, key);
	CREATE INDEX IF NOT EXISTS idx_memories_updated ON memories(updated_at DESC);

	CREATE TABLE IF NOT EXISTS episodes (
		id TEXT PRIMARY KEY,
		session_id TEXT NOT NULL DEFAULT '',
		workspace TEXT NOT NULL DEFAULT '',
		provider TEXT NOT NULL DEFAULT '',
		model TEXT NOT NULL DEFAULT '',
		prompt_summary TEXT NOT NULL DEFAULT '',
		tool_calls INTEGER NOT NULL DEFAULT 0,
		tool_errors INTEGER NOT NULL DEFAULT 0,
		retries INTEGER NOT NULL DEFAULT 0,
		verify_status TEXT NOT NULL DEFAULT '',
		recovered_from_error INTEGER NOT NULL DEFAULT 0,
		verify_repaired INTEGER NOT NULL DEFAULT 0,
		user_steered INTEGER NOT NULL DEFAULT 0,
		outcome TEXT NOT NULL DEFAULT '',
		lesson_extracted INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_episodes_ws_created ON episodes(workspace, created_at DESC);
	`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}

	// Enable FTS5 full-text index when supported by the SQLite build.
	ftsSchema := `
	CREATE VIRTUAL TABLE IF NOT EXISTS memories_fts USING fts5(
		id UNINDEXED,
		key,
		content,
		tags,
		kind
	);
	`
	if _, err := s.db.Exec(ftsSchema); err == nil {
		s.ftsEnabled = true
	}
	return nil
}

func (s *Store) redactText(in string) string {
	if s == nil || s.redact == nil || in == "" {
		return in
	}
	return s.redact(in)
}

func normalizeScope(scope string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "", ScopeWorkspace:
		return ScopeWorkspace, nil
	case ScopeUser:
		return ScopeUser, nil
	case ScopeLearning:
		return ScopeLearning, nil
	default:
		return "", fmt.Errorf("invalid memory scope %q (want user, workspace, or learning)", scope)
	}
}

func normalizeKind(kind string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "", KindFact:
		return KindFact, nil
	case KindPreference:
		return KindPreference, nil
	case KindCorrection:
		return KindCorrection, nil
	case KindPattern:
		return KindPattern, nil
	case KindPitfall:
		return KindPitfall, nil
	case KindDecision:
		return KindDecision, nil
	default:
		return "", fmt.Errorf("invalid memory kind %q (want fact, preference, correction, pattern, pitfall, or decision)", kind)
	}
}

func normalizeTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(tags))
	out := make([]string, 0, len(tags))
	for _, raw := range tags {
		for _, part := range strings.Split(raw, ",") {
			tag := strings.ToLower(strings.TrimSpace(part))
			if tag == "" || seen[tag] {
				continue
			}
			seen[tag] = true
			out = append(out, tag)
		}
	}
	return out
}

func joinTags(tags []string) string {
	return strings.Join(normalizeTags(tags), ",")
}

func splitTags(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return normalizeTags([]string{raw})
}

// NormalizeWorkspace canonicalizes a workspace path identically to session.Store
// so workspace isolation is consistent across sessions, memories, and skills.
func NormalizeWorkspace(workspace string) string {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return ""
	}
	if abs, err := filepath.Abs(workspace); err == nil {
		workspace = abs
	}
	workspace = filepath.Clean(workspace)
	if runtime.GOOS == "windows" {
		workspace = strings.ToLower(workspace)
	}
	return workspace
}

func workspaceHash(workspace string) string {
	norm := NormalizeWorkspace(workspace)
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:8])
}

func generateID(prefix string) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s_%s_%s", prefix, time.Now().UTC().Format("20060102150405"), hex.EncodeToString(b))
}

// Remember inserts a new memory entry, or updates an existing one when a matching
// (scope, workspace, key) or exact (scope, workspace, content) already exists.
// The bool reports whether an existing entry was updated (true) vs created (false).
func (s *Store) Remember(in RememberInput) (*Entry, bool, error) {
	if s == nil {
		return nil, false, fmt.Errorf("memory store is not initialized")
	}
	scope, err := normalizeScope(in.Scope)
	if err != nil {
		return nil, false, err
	}
	kind, err := normalizeKind(in.Kind)
	if err != nil {
		return nil, false, err
	}
	content := strings.TrimSpace(s.redactText(in.Content))
	if content == "" {
		return nil, false, fmt.Errorf("memory content cannot be empty")
	}
	if len(content) > MaxEntryBytes {
		return nil, false, fmt.Errorf("memory content is %d bytes; limit is %d", len(content), MaxEntryBytes)
	}

	ws := ""
	if scope != ScopeUser {
		ws = NormalizeWorkspace(in.Workspace)
		if ws == "" {
			return nil, false, fmt.Errorf("workspace is required for %s memory", scope)
		}
	}

	key := strings.TrimSpace(s.redactText(in.Key))
	if len(key) > 128 {
		key = key[:128]
	}
	source := strings.TrimSpace(in.Source)
	if source == "" {
		source = "agent"
	}
	tags := normalizeTags(in.Tags)
	tagsStr := joinTags(tags)

	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()

	// Check for upsert by stable key first.
	if key != "" {
		existing, err := s.findByKeyLocked(scope, ws, key)
		if err != nil {
			return nil, false, err
		}
		if existing != nil {
			if existing.Locked {
				return nil, false, ErrLocked
			}
			pinned := existing.Pinned || in.Pinned
			if _, err := s.db.Exec(
				`UPDATE memories SET kind = ?, content = ?, tags = ?, source = ?, session_id = ?, pinned = ?, updated_at = ? WHERE id = ?`,
				kind, content, tagsStr, source, in.SessionID, boolToInt(pinned), now, existing.ID,
			); err != nil {
				return nil, false, fmt.Errorf("failed to update memory %s: %w", existing.ID, err)
			}
			s.upsertFTSLocked(existing.ID, key, content, tagsStr, kind)
			updated, err := s.getLocked(existing.ID)
			if err != nil {
				return nil, false, err
			}
			_ = s.syncMirrorsLocked(scope, ws)
			return updated, true, nil
		}
	}

	// Deduplicate identical content in the same scope+workspace.
	var dupID string
	err = s.db.QueryRow(
		`SELECT id FROM memories WHERE scope = ? AND workspace = ? AND content = ? LIMIT 1`,
		scope, ws, content,
	).Scan(&dupID)
	if err == nil && dupID != "" {
		existing, gerr := s.getLocked(dupID)
		if gerr != nil {
			return nil, false, gerr
		}
		if existing != nil {
			if !existing.Locked {
				mergedTags := normalizeTags(append(existing.Tags, tags...))
				pinned := existing.Pinned || in.Pinned
				_, _ = s.db.Exec(
					`UPDATE memories SET tags = ?, pinned = ?, updated_at = ? WHERE id = ?`,
					joinTags(mergedTags), boolToInt(pinned), now, existing.ID,
				)
				s.upsertFTSLocked(existing.ID, existing.Key, existing.Content, joinTags(mergedTags), existing.Kind)
				existing, _ = s.getLocked(existing.ID)
				_ = s.syncMirrorsLocked(scope, ws)
			}
			return existing, true, nil
		}
	}

	id := generateID("mem")
	_, err = s.db.Exec(`
		INSERT INTO memories (id, scope, workspace, kind, key, content, tags, source, session_id, pinned, locked, use_count, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, ?, ?)
	`, id, scope, ws, kind, key, content, tagsStr, source, in.SessionID, boolToInt(in.Pinned), now, now)
	if err != nil {
		return nil, false, fmt.Errorf("failed to insert memory: %w", err)
	}
	s.upsertFTSLocked(id, key, content, tagsStr, kind)

	entry, err := s.getLocked(id)
	if err != nil {
		return nil, false, err
	}
	_ = s.syncMirrorsLocked(scope, ws)
	return entry, false, nil
}

// Update modifies content, kind, or tags on an existing memory. Refuses locked entries.
func (s *Store) Update(id string, in UpdateInput) (*Entry, error) {
	if s == nil {
		return nil, fmt.Errorf("memory store is not initialized")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, err := s.getLocked(id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, ErrNotFound
	}
	if existing.Locked {
		return nil, ErrLocked
	}

	content := existing.Content
	if in.Content != nil {
		c := strings.TrimSpace(s.redactText(*in.Content))
		if c == "" {
			return nil, fmt.Errorf("memory content cannot be empty")
		}
		if len(c) > MaxEntryBytes {
			return nil, fmt.Errorf("memory content is %d bytes; limit is %d", len(c), MaxEntryBytes)
		}
		content = c
	}
	kind := existing.Kind
	if in.Kind != nil {
		k, err := normalizeKind(*in.Kind)
		if err != nil {
			return nil, err
		}
		kind = k
	}
	tags := existing.Tags
	if in.HasTags {
		tags = normalizeTags(in.Tags)
	}
	tagsStr := joinTags(tags)
	now := time.Now().UTC()

	if _, err := s.db.Exec(
		`UPDATE memories SET kind = ?, content = ?, tags = ?, updated_at = ? WHERE id = ?`,
		kind, content, tagsStr, now, id,
	); err != nil {
		return nil, fmt.Errorf("failed to update memory %s: %w", id, err)
	}
	s.upsertFTSLocked(id, existing.Key, content, tagsStr, kind)
	_ = s.syncMirrorsLocked(existing.Scope, existing.Workspace)
	return s.getLocked(id)
}

// Forget deletes a memory entry. When force is false (agent calls), pinned and
// locked memories are protected. When force is true (explicit user command),
// pinned entries may be deleted while locked entries still require unlock first.
func (s *Store) Forget(id string, force bool) error {
	if s == nil {
		return fmt.Errorf("memory store is not initialized")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, err := s.getLocked(id)
	if err != nil {
		return err
	}
	if existing == nil {
		return ErrNotFound
	}
	if existing.Locked {
		return ErrLocked
	}
	if existing.Pinned && !force {
		return ErrPinned
	}

	if _, err := s.db.Exec(`DELETE FROM memories WHERE id = ?`, id); err != nil {
		return fmt.Errorf("failed to delete memory %s: %w", id, err)
	}
	s.deleteFTSLocked(id)
	_ = s.syncMirrorsLocked(existing.Scope, existing.Workspace)
	return nil
}

// SetPinned toggles the pinned flag on a memory entry.
func (s *Store) SetPinned(id string, pinned bool) (*Entry, error) {
	if s == nil {
		return nil, fmt.Errorf("memory store is not initialized")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, err := s.getLocked(id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, ErrNotFound
	}
	if _, err := s.db.Exec(`UPDATE memories SET pinned = ?, updated_at = ? WHERE id = ?`, boolToInt(pinned), time.Now().UTC(), id); err != nil {
		return nil, err
	}
	_ = s.syncMirrorsLocked(existing.Scope, existing.Workspace)
	return s.getLocked(id)
}

// SetLocked toggles the locked flag on a memory entry (user-controlled).
func (s *Store) SetLocked(id string, locked bool) (*Entry, error) {
	if s == nil {
		return nil, fmt.Errorf("memory store is not initialized")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, err := s.getLocked(id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, ErrNotFound
	}
	if _, err := s.db.Exec(`UPDATE memories SET locked = ?, updated_at = ? WHERE id = ?`, boolToInt(locked), time.Now().UTC(), id); err != nil {
		return nil, err
	}
	return s.getLocked(id)
}

// Get retrieves a memory entry by ID.
func (s *Store) Get(id string) (*Entry, error) {
	if s == nil {
		return nil, ErrNotFound
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.getLocked(id)
}

// List returns memories matching filter ordered by pinned, use_count, and recency.
func (s *Store) List(filter ListFilter) ([]Entry, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}

	var conds []string
	var args []any

	ws := NormalizeWorkspace(filter.Workspace)
	if filter.Scope != "" {
		scope, err := normalizeScope(filter.Scope)
		if err != nil {
			return nil, err
		}
		conds = append(conds, "scope = ?")
		args = append(args, scope)
		if scope != ScopeUser && !filter.AllWorkspaces {
			conds = append(conds, "workspace = ?")
			args = append(args, ws)
		}
	} else if !filter.AllWorkspaces {
		if filter.IncludeUser {
			conds = append(conds, "(scope = ? OR workspace = ?)")
			args = append(args, ScopeUser, ws)
		} else {
			conds = append(conds, "workspace = ?")
			args = append(args, ws)
		}
	}

	if filter.Kind != "" {
		kind, err := normalizeKind(filter.Kind)
		if err != nil {
			return nil, err
		}
		conds = append(conds, "kind = ?")
		args = append(args, kind)
	}
	if filter.PinnedOnly {
		conds = append(conds, "pinned = 1")
	}
	if tag := strings.ToLower(strings.TrimSpace(filter.Tag)); tag != "" {
		conds = append(conds, "(',' || tags || ',') LIKE ?")
		args = append(args, "%,"+tag+",%")
	}

	query := `SELECT id, scope, workspace, kind, key, content, tags, source, session_id, pinned, locked, use_count, created_at, updated_at, last_used_at FROM memories`
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY pinned DESC, use_count DESC, updated_at DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to list memories: %w", err)
	}
	defer rows.Close()
	return scanEntries(rows)
}

// Search performs full-text search (FTS5 BM25 with LIKE fallback) strictly scoped
// to global user memories plus the given workspace.
func (s *Store) Search(opts SearchOptions) ([]Entry, error) {
	if s == nil {
		return nil, nil
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 10
	}
	queryText := strings.TrimSpace(opts.Query)
	if queryText == "" {
		return s.List(ListFilter{
			Scope:       opts.Scope,
			Workspace:   opts.Workspace,
			IncludeUser: true,
			Kind:        opts.Kind,
			Tag:         opts.Tag,
			Limit:       limit,
		})
	}

	ws := NormalizeWorkspace(opts.Workspace)
	var scopeFilter string
	if opts.Scope != "" {
		var err error
		scopeFilter, err = normalizeScope(opts.Scope)
		if err != nil {
			return nil, err
		}
	}
	var kindFilter string
	if opts.Kind != "" {
		var err error
		kindFilter, err = normalizeKind(opts.Kind)
		if err != nil {
			return nil, err
		}
	}
	tagFilter := strings.ToLower(strings.TrimSpace(opts.Tag))

	s.mu.Lock()
	defer s.mu.Unlock()

	var entries []Entry
	var err error
	if s.ftsEnabled {
		if ftsQ := buildFTSQuery(queryText); ftsQ != "" {
			entries, err = s.searchFTSLocked(ftsQ, scopeFilter, ws, kindFilter, tagFilter, limit)
			if err != nil {
				entries = nil
			}
		}
	}
	if len(entries) == 0 {
		entries, err = s.searchLikeLocked(queryText, scopeFilter, ws, kindFilter, tagFilter, limit)
		if err != nil {
			return nil, err
		}
	}

	if opts.RecordUsage && len(entries) > 0 {
		now := time.Now().UTC()
		for i := range entries {
			_, _ = s.db.Exec(`UPDATE memories SET use_count = use_count + 1, last_used_at = ? WHERE id = ?`, now, entries[i].ID)
			entries[i].UseCount++
			t := now
			entries[i].LastUsedAt = &t
		}
	}

	return entries, nil
}

// RenderCorePrompt builds the bounded, cache-friendly persistent memory snapshot
// injected into the system prompt: user profile memories + workspace facts/pitfalls.
func (s *Store) RenderCorePrompt(workspace string, maxUserChars, maxWorkspaceChars int) (string, error) {
	if s == nil {
		return "", nil
	}
	if maxUserChars <= 0 {
		maxUserChars = DefaultMaxUserChars
	}
	if maxWorkspaceChars <= 0 {
		maxWorkspaceChars = DefaultMaxWorkspaceChars
	}

	userEntries, err := s.List(ListFilter{
		Scope: ScopeUser,
		Limit: 40,
	})
	if err != nil {
		return "", err
	}

	var wsEntries []Entry
	if norm := NormalizeWorkspace(workspace); norm != "" {
		wsEntries, err = s.List(ListFilter{
			Scope:     ScopeWorkspace,
			Workspace: norm,
			Limit:     50,
		})
		if err != nil {
			return "", err
		}
	}

	userBlock := formatMemorySection("User Profile & Preferences", userEntries, maxUserChars)
	wsBlock := formatMemorySection("Workspace Memory", wsEntries, maxWorkspaceChars)

	switch {
	case userBlock == "" && wsBlock == "":
		return "", nil
	case userBlock == "":
		return wsBlock, nil
	case wsBlock == "":
		return userBlock, nil
	default:
		return userBlock + "\n\n" + wsBlock, nil
	}
}

func formatMemorySection(heading string, entries []Entry, maxChars int) string {
	if len(entries) == 0 || maxChars <= 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("### " + heading + "\n")
	included := 0
	for _, e := range entries {
		line := formatMemoryLine(e)
		if sb.Len()+len(line)+1 > maxChars && included > 0 {
			remaining := len(entries) - included
			if remaining > 0 {
				sb.WriteString(fmt.Sprintf("... (%d additional entries available via memory_search)\n", remaining))
			}
			break
		}
		sb.WriteString(line)
		sb.WriteByte('\n')
		included++
	}
	return strings.TrimSpace(sb.String())
}

func formatMemoryLine(e Entry) string {
	var prefix strings.Builder
	prefix.WriteString("- [")
	prefix.WriteString(e.Kind)
	if e.Pinned {
		prefix.WriteString(", pinned")
	}
	prefix.WriteString("]")
	if e.Key != "" {
		prefix.WriteString(" ")
		prefix.WriteString(e.Key)
		prefix.WriteString(":")
	}
	prefix.WriteString(" ")
	// Keep each bullet compact on a single logical line in the prompt summary.
	content := strings.Join(strings.Fields(e.Content), " ")
	prefix.WriteString(content)
	return prefix.String()
}

// RecordEpisode persists a turn telemetry episode for harness self-improvement tracking.
func (s *Store) RecordEpisode(ep Episode) (*Episode, error) {
	if s == nil {
		return nil, nil
	}
	if ep.ID == "" {
		ep.ID = generateID("ep")
	}
	if ep.CreatedAt.IsZero() {
		ep.CreatedAt = time.Now().UTC()
	}
	ep.Workspace = NormalizeWorkspace(ep.Workspace)
	ep.PromptSummary = strings.TrimSpace(s.redactText(ep.PromptSummary))
	if len(ep.PromptSummary) > 300 {
		ep.PromptSummary = strings.ToValidUTF8(ep.PromptSummary[:300], "") + "..."
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec(`
		INSERT INTO episodes (
			id, session_id, workspace, provider, model, prompt_summary,
			tool_calls, tool_errors, retries, verify_status,
			recovered_from_error, verify_repaired, user_steered, outcome, lesson_extracted, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, ep.ID, ep.SessionID, ep.Workspace, ep.Provider, ep.Model, ep.PromptSummary,
		ep.ToolCalls, ep.ToolErrors, ep.Retries, ep.VerifyStatus,
		boolToInt(ep.RecoveredFromError), boolToInt(ep.VerifyRepaired), boolToInt(ep.UserSteered),
		ep.Outcome, boolToInt(ep.LessonExtracted), ep.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("failed to record episode: %w", err)
	}
	return &ep, nil
}

// MarkEpisodeLessonExtracted flags an episode once a reflection pass distilled a lesson from it.
func (s *Store) MarkEpisodeLessonExtracted(episodeID string) error {
	if s == nil || episodeID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE episodes SET lesson_extracted = 1 WHERE id = ?`, episodeID)
	return err
}

// ListEpisodes returns the most recent harness episodes for workspace (or all workspaces if empty).
func (s *Store) ListEpisodes(workspace string, limit int) ([]Episode, error) {
	if s == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 20
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	var rows *sql.Rows
	var err error
	if ws := NormalizeWorkspace(workspace); ws != "" {
		rows, err = s.db.Query(`
			SELECT id, session_id, workspace, provider, model, prompt_summary,
			       tool_calls, tool_errors, retries, verify_status,
			       recovered_from_error, verify_repaired, user_steered, outcome, lesson_extracted, created_at
			FROM episodes WHERE workspace = ? ORDER BY created_at DESC LIMIT ?
		`, ws, limit)
	} else {
		rows, err = s.db.Query(`
			SELECT id, session_id, workspace, provider, model, prompt_summary,
			       tool_calls, tool_errors, retries, verify_status,
			       recovered_from_error, verify_repaired, user_steered, outcome, lesson_extracted, created_at
			FROM episodes ORDER BY created_at DESC LIMIT ?
		`, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to list episodes: %w", err)
	}
	defer rows.Close()

	var out []Episode
	for rows.Next() {
		var ep Episode
		var recErr, verRep, steered, lesson int
		if err := rows.Scan(
			&ep.ID, &ep.SessionID, &ep.Workspace, &ep.Provider, &ep.Model, &ep.PromptSummary,
			&ep.ToolCalls, &ep.ToolErrors, &ep.Retries, &ep.VerifyStatus,
			&recErr, &verRep, &steered, &ep.Outcome, &lesson, &ep.CreatedAt,
		); err != nil {
			return nil, err
		}
		ep.RecoveredFromError = recErr == 1
		ep.VerifyRepaired = verRep == 1
		ep.UserSteered = steered == 1
		ep.LessonExtracted = lesson == 1
		out = append(out, ep)
	}
	return out, rows.Err()
}

// Stats returns counts of memories and episodes for the given workspace (plus global user memories).
func (s *Store) Stats(workspace string) (StoreStats, error) {
	if s == nil {
		return StoreStats{}, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	ws := NormalizeWorkspace(workspace)
	stats := StoreStats{FTSEnabled: s.ftsEnabled}
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM memories WHERE scope = ?`, ScopeUser).Scan(&stats.UserMemories)
	if ws != "" {
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM memories WHERE scope = ? AND workspace = ?`, ScopeWorkspace, ws).Scan(&stats.WorkspaceMemories)
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM memories WHERE scope = ? AND workspace = ?`, ScopeLearning, ws).Scan(&stats.LearningMemories)
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM memories WHERE pinned = 1 AND (scope = ? OR workspace = ?)`, ScopeUser, ws).Scan(&stats.PinnedMemories)
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM memories WHERE locked = 1 AND (scope = ? OR workspace = ?)`, ScopeUser, ws).Scan(&stats.LockedMemories)
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM episodes WHERE workspace = ?`, ws).Scan(&stats.Episodes)
	} else {
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM memories WHERE scope = ?`, ScopeWorkspace).Scan(&stats.WorkspaceMemories)
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM memories WHERE scope = ?`, ScopeLearning).Scan(&stats.LearningMemories)
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM memories WHERE pinned = 1`).Scan(&stats.PinnedMemories)
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM memories WHERE locked = 1`).Scan(&stats.LockedMemories)
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM episodes`).Scan(&stats.Episodes)
	}
	return stats, nil
}

// --- internal helpers ---

func (s *Store) getLocked(id string) (*Entry, error) {
	row := s.db.QueryRow(`
		SELECT id, scope, workspace, kind, key, content, tags, source, session_id, pinned, locked, use_count, created_at, updated_at, last_used_at
		FROM memories WHERE id = ?
	`, id)
	var e Entry
	var tagsRaw string
	var pinned, locked int
	var lastUsed sql.NullTime
	if err := row.Scan(
		&e.ID, &e.Scope, &e.Workspace, &e.Kind, &e.Key, &e.Content, &tagsRaw,
		&e.Source, &e.SessionID, &pinned, &locked, &e.UseCount, &e.CreatedAt, &e.UpdatedAt, &lastUsed,
	); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	e.Tags = splitTags(tagsRaw)
	e.Pinned = pinned == 1
	e.Locked = locked == 1
	if lastUsed.Valid {
		t := lastUsed.Time
		e.LastUsedAt = &t
	}
	return &e, nil
}

func (s *Store) findByKeyLocked(scope, workspace, key string) (*Entry, error) {
	var id string
	err := s.db.QueryRow(
		`SELECT id FROM memories WHERE scope = ? AND workspace = ? AND key = ? LIMIT 1`,
		scope, workspace, key,
	).Scan(&id)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return s.getLocked(id)
}

func (s *Store) upsertFTSLocked(id, key, content, tags, kind string) {
	if !s.ftsEnabled {
		return
	}
	_, _ = s.db.Exec(`DELETE FROM memories_fts WHERE id = ?`, id)
	_, _ = s.db.Exec(`INSERT INTO memories_fts (id, key, content, tags, kind) VALUES (?, ?, ?, ?, ?)`, id, key, content, tags, kind)
}

func (s *Store) deleteFTSLocked(id string) {
	if !s.ftsEnabled {
		return
	}
	_, _ = s.db.Exec(`DELETE FROM memories_fts WHERE id = ?`, id)
}

func (s *Store) searchFTSLocked(ftsQuery, scopeFilter, ws, kindFilter, tagFilter string, limit int) ([]Entry, error) {
	conds := []string{"memories_fts MATCH ?"}
	args := []any{ftsQuery}

	if scopeFilter != "" {
		conds = append(conds, "m.scope = ?")
		args = append(args, scopeFilter)
		if scopeFilter != ScopeUser {
			conds = append(conds, "m.workspace = ?")
			args = append(args, ws)
		}
	} else {
		conds = append(conds, "(m.scope = ? OR m.workspace = ?)")
		args = append(args, ScopeUser, ws)
	}
	if kindFilter != "" {
		conds = append(conds, "m.kind = ?")
		args = append(args, kindFilter)
	}
	if tagFilter != "" {
		conds = append(conds, "(',' || m.tags || ',') LIKE ?")
		args = append(args, "%,"+tagFilter+",%")
	}

	q := `
		SELECT m.id, m.scope, m.workspace, m.kind, m.key, m.content, m.tags, m.source, m.session_id,
		       m.pinned, m.locked, m.use_count, m.created_at, m.updated_at, m.last_used_at
		FROM memories_fts
		JOIN memories m ON m.id = memories_fts.id
		WHERE ` + strings.Join(conds, " AND ") + `
		ORDER BY m.pinned DESC, bm25(memories_fts), m.updated_at DESC
		LIMIT ?
	`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEntries(rows)
}

func (s *Store) searchLikeLocked(queryText, scopeFilter, ws, kindFilter, tagFilter string, limit int) ([]Entry, error) {
	terms := strings.Fields(strings.ToLower(queryText))
	if len(terms) == 0 {
		return nil, nil
	}

	var conds []string
	var args []any
	if scopeFilter != "" {
		conds = append(conds, "scope = ?")
		args = append(args, scopeFilter)
		if scopeFilter != ScopeUser {
			conds = append(conds, "workspace = ?")
			args = append(args, ws)
		}
	} else {
		conds = append(conds, "(scope = ? OR workspace = ?)")
		args = append(args, ScopeUser, ws)
	}
	if kindFilter != "" {
		conds = append(conds, "kind = ?")
		args = append(args, kindFilter)
	}
	if tagFilter != "" {
		conds = append(conds, "(',' || tags || ',') LIKE ?")
		args = append(args, "%,"+tagFilter+",%")
	}

	for _, term := range terms {
		like := "%" + term + "%"
		conds = append(conds, "(LOWER(content) LIKE ? OR LOWER(key) LIKE ? OR LOWER(tags) LIKE ? OR LOWER(kind) LIKE ?)")
		args = append(args, like, like, like, like)
	}

	q := `
		SELECT id, scope, workspace, kind, key, content, tags, source, session_id,
		       pinned, locked, use_count, created_at, updated_at, last_used_at
		FROM memories
		WHERE ` + strings.Join(conds, " AND ") + `
		ORDER BY pinned DESC, use_count DESC, updated_at DESC
		LIMIT ?
	`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEntries(rows)
}

func scanEntries(rows *sql.Rows) ([]Entry, error) {
	var out []Entry
	for rows.Next() {
		var e Entry
		var tagsRaw string
		var pinned, locked int
		var lastUsed sql.NullTime
		if err := rows.Scan(
			&e.ID, &e.Scope, &e.Workspace, &e.Kind, &e.Key, &e.Content, &tagsRaw,
			&e.Source, &e.SessionID, &pinned, &locked, &e.UseCount, &e.CreatedAt, &e.UpdatedAt, &lastUsed,
		); err != nil {
			return nil, err
		}
		e.Tags = splitTags(tagsRaw)
		e.Pinned = pinned == 1
		e.Locked = locked == 1
		if lastUsed.Valid {
			t := lastUsed.Time
			e.LastUsedAt = &t
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// buildFTSQuery sanitizes free-form text into a safe FTS5 query joining tokens with OR/AND.
func buildFTSQuery(raw string) string {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return ""
	}
	var tokens []string
	for _, f := range fields {
		cleaned := strings.Map(func(r rune) rune {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
				return r
			default:
				return -1
			}
		}, f)
		if cleaned != "" {
			tokens = append(tokens, `"`+cleaned+`"`)
		}
	}
	if len(tokens) == 0 {
		return ""
	}
	return strings.Join(tokens, " OR ")
}

// syncMirrorsLocked writes human-readable USER.md or workspaces/<hash>/MEMORY.md mirrors.
func (s *Store) syncMirrorsLocked(scope, workspace string) error {
	switch scope {
	case ScopeUser:
		rows, err := s.db.Query(`
			SELECT id, scope, workspace, kind, key, content, tags, source, session_id, pinned, locked, use_count, created_at, updated_at, last_used_at
			FROM memories WHERE scope = ? ORDER BY pinned DESC, updated_at DESC
		`, ScopeUser)
		if err != nil {
			return err
		}
		entries, err := scanEntries(rows)
		rows.Close()
		if err != nil {
			return err
		}
		body := renderMarkdownMirror("# Perrin User Memory (USER.md)", "", entries)
		return writePrivateFileAtomic(s.UserMarkdownPath(), []byte(body))

	case ScopeWorkspace, ScopeLearning:
		if workspace == "" {
			return nil
		}
		rows, err := s.db.Query(`
			SELECT id, scope, workspace, kind, key, content, tags, source, session_id, pinned, locked, use_count, created_at, updated_at, last_used_at
			FROM memories WHERE workspace = ? AND scope IN (?, ?) ORDER BY scope ASC, pinned DESC, updated_at DESC
		`, workspace, ScopeWorkspace, ScopeLearning)
		if err != nil {
			return err
		}
		entries, err := scanEntries(rows)
		rows.Close()
		if err != nil {
			return err
		}
		body := renderMarkdownMirror("# Perrin Workspace Memory (MEMORY.md)", workspace, entries)
		return writePrivateFileAtomic(s.WorkspaceMarkdownPath(workspace), []byte(body))
	}
	return nil
}

func renderMarkdownMirror(title, workspace string, entries []Entry) string {
	var sb strings.Builder
	sb.WriteString(title + "\n\n")
	if workspace != "" {
		sb.WriteString("Workspace: `" + workspace + "`\n\n")
	}
	sb.WriteString("<!-- Managed by Perrin persistent memory store. Use /memory or `perrin memory` to inspect or manage entries. -->\n\n")
	if len(entries) == 0 {
		sb.WriteString("_No entries recorded._\n")
		return sb.String()
	}
	for _, e := range entries {
		sb.WriteString(fmt.Sprintf("- **%s** (`%s`, `%s`", e.ID, e.Scope, e.Kind))
		if e.Key != "" {
			sb.WriteString(", key=`" + e.Key + "`")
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
			sb.WriteString(" _(tags: " + strings.Join(e.Tags, ", ") + ")_")
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	return os.Chmod(dir, 0o700)
}

func chmodPrivateFile(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	return os.Chmod(path, 0o600)
}

func chmodIfExists(path string, mode os.FileMode) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	return os.Chmod(path, mode)
}

func writePrivateFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := ensurePrivateDir(dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if runtime.GOOS != "windows" {
		_ = tmp.Chmod(0o600)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return chmodPrivateFile(path)
}
