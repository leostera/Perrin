package skills

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	StateActive   = "active"
	StateStale    = "stale"
	StateArchived = "archived"

	OriginAgent = "agent"
	OriginLearn = "learn"
	OriginUser  = "user"

	ActorAgent   = "agent"
	ActorCurator = "curator"
	ActorUser    = "user"

	MaxSkillBytes         = 32 * 1024
	DefaultMaxIndexChars  = 3000
	archiveDirName        = ".archive"
	blobsDirName          = ".blobs"
	usageFileName         = ".usage.json"
	ledgerFileName        = ".ledger.jsonl"
	curatorStateFileName  = ".curator.json"
	skillManifestFileName = "SKILL.md"
)

var (
	ErrNotFound = errors.New("skill not found")
	ErrExists   = errors.New("skill already exists")
	ErrLocked   = errors.New("skill is locked; unlock it via /skills or `perrin skills unlock` first")
	ErrPinned   = errors.New("skill is pinned; unpin it before archiving")
	validNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
)

// UsageRecord tracks per-skill lifecycle, provenance, pinning, locking, and usage telemetry.
type UsageRecord struct {
	UseCount      int        `json:"use_count"`
	ViewCount     int        `json:"view_count"`
	PatchCount    int        `json:"patch_count"`
	CreatedBy     string     `json:"created_by,omitempty"`
	State         string     `json:"state"`
	Pinned        bool       `json:"pinned"`
	Locked        bool       `json:"locked"`
	CreatedAt     time.Time  `json:"created_at"`
	LastUsedAt    *time.Time `json:"last_used_at,omitempty"`
	LastViewedAt  *time.Time `json:"last_viewed_at,omitempty"`
	LastPatchedAt *time.Time `json:"last_patched_at,omitempty"`
	ArchivedAt    *time.Time `json:"archived_at,omitempty"`
}

// LastActivityAt returns the latest recorded activity timestamp for inactivity checks.
func (u UsageRecord) LastActivityAt() time.Time {
	latest := u.CreatedAt
	for _, ts := range []*time.Time{u.LastUsedAt, u.LastViewedAt, u.LastPatchedAt} {
		if ts != nil && ts.After(latest) {
			latest = *ts
		}
	}
	return latest
}

// Skill is a parsed reusable procedural skill backed by SKILL.md.
type Skill struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Tags        []string    `json:"tags,omitempty"`
	Triggers    []string    `json:"triggers,omitempty"`
	Body        string      `json:"body"`
	Raw         string      `json:"-"`
	Path        string      `json:"path"`
	Source      string      `json:"source"` // "managed" or "workspace"
	Usage       UsageRecord `json:"usage"`
}

// CreateInput specifies a new skill to create.
type CreateInput struct {
	Name        string
	Description string
	Body        string
	Tags        []string
	Triggers    []string
	CreatedBy   string
	Actor       string
	SessionID   string
	Reason      string
}

// LedgerEntry records one auditable skill mutation with content-addressed before/after hashes.
type LedgerEntry struct {
	ID         string    `json:"id"`
	Timestamp  time.Time `json:"timestamp"`
	Actor      string    `json:"actor"`
	Action     string    `json:"action"`
	Skill      string    `json:"skill"`
	Reason     string    `json:"reason,omitempty"`
	SessionID  string    `json:"session_id,omitempty"`
	BeforeHash string    `json:"before_hash,omitempty"`
	AfterHash  string    `json:"after_hash,omitempty"`
}

// Store manages agentSkills-compatible SKILL.md directories, usage telemetry,
// content-addressed audit ledger, and deterministic curator lifecycle.
type Store struct {
	dir    string
	redact func(string) string
	mu     sync.RWMutex
}

// Open initializes or opens a skills store rooted at dir.
func Open(dir string, redact func(string) string) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("skills directory cannot be empty")
	}
	if err := ensurePrivateDir(dir); err != nil {
		return nil, fmt.Errorf("failed to create skills directory %s: %w", dir, err)
	}
	return &Store{
		dir:    dir,
		redact: redact,
	}, nil
}

// Dir returns the store root directory.
func (s *Store) Dir() string {
	if s == nil {
		return ""
	}
	return s.dir
}

// ValidateName enforces safe, lowercase skill identifiers with no path traversal.
func ValidateName(name string) error {
	name = strings.TrimSpace(name)
	if !validNameRe.MatchString(name) {
		return fmt.Errorf("invalid skill name %q (use 1-64 lowercase letters, digits, '-' or '_', starting with letter or digit)", name)
	}
	return nil
}

func (s *Store) redactText(in string) string {
	if s == nil || s.redact == nil || in == "" {
		return in
	}
	return s.redact(in)
}

func (s *Store) skillDir(name string) string {
	return filepath.Join(s.dir, name)
}

func (s *Store) skillFile(name string) string {
	return filepath.Join(s.dir, name, skillManifestFileName)
}

func (s *Store) archiveSkillDir(name string) string {
	return filepath.Join(s.dir, archiveDirName, name)
}

func (s *Store) archiveSkillFile(name string) string {
	return filepath.Join(s.dir, archiveDirName, name, skillManifestFileName)
}

func (s *Store) usagePath() string {
	return filepath.Join(s.dir, usageFileName)
}

func (s *Store) ledgerPath() string {
	return filepath.Join(s.dir, ledgerFileName)
}

func (s *Store) curatorStatePath() string {
	return filepath.Join(s.dir, curatorStateFileName)
}

func (s *Store) blobPath(hash string) string {
	return filepath.Join(s.dir, blobsDirName, hash)
}

// List returns managed skills (and read-only workspace skills from .perrin/skills/ when present).
func (s *Store) List(workspaceRoot string, includeArchived bool) ([]Skill, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	usage, err := s.loadUsageLocked()
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool)
	var out []Skill

	// 1. Active/stale managed skills.
	entries, err := os.ReadDir(s.dir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		if ValidateName(name) != nil {
			continue
		}
		sk, err := loadSkillFromFile(name, s.skillFile(name), "managed", usage[name])
		if err != nil {
			continue
		}
		seen[name] = true
		out = append(out, sk)
	}

	// 2. Archived managed skills when requested.
	if includeArchived {
		archEntries, err := os.ReadDir(filepath.Join(s.dir, archiveDirName))
		if err == nil {
			for _, entry := range archEntries {
				name := entry.Name()
				if !entry.IsDir() || strings.HasPrefix(name, ".") || seen[name] {
					continue
				}
				if ValidateName(name) != nil {
					continue
				}
				u := usage[name]
				u.State = StateArchived
				sk, err := loadSkillFromFile(name, s.archiveSkillFile(name), "managed", u)
				if err != nil {
					continue
				}
				seen[name] = true
				out = append(out, sk)
			}
		}
	}

	// 3. Read-only workspace skills in <workspaceRoot>/.perrin/skills/ (never shadows managed).
	if strings.TrimSpace(workspaceRoot) != "" {
		wsDir := filepath.Join(workspaceRoot, ".perrin", "skills")
		if wsEntries, err := os.ReadDir(wsDir); err == nil {
			for _, entry := range wsEntries {
				name := entry.Name()
				if !entry.IsDir() || strings.HasPrefix(name, ".") || seen[name] {
					continue
				}
				if ValidateName(name) != nil {
					continue
				}
				path := filepath.Join(wsDir, name, skillManifestFileName)
				sk, err := loadSkillFromFile(name, path, "workspace", UsageRecord{State: StateActive, CreatedBy: OriginUser})
				if err != nil {
					continue
				}
				seen[name] = true
				out = append(out, sk)
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Usage.Pinned != out[j].Usage.Pinned {
			return out[i].Usage.Pinned
		}
		if out[i].Usage.State != out[j].Usage.State {
			return stateOrder(out[i].Usage.State) < stateOrder(out[j].Usage.State)
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func stateOrder(state string) int {
	switch state {
	case StateActive:
		return 0
	case StateStale:
		return 1
	case StateArchived:
		return 2
	default:
		return 3
	}
}

// View reads a skill by name and optionally records usage telemetry.
func (s *Store) View(name, workspaceRoot string, recordUsage bool) (*Skill, error) {
	if s == nil {
		return nil, ErrNotFound
	}
	if err := ValidateName(name); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	usage, err := s.loadUsageLocked()
	if err != nil {
		return nil, err
	}

	// Check active managed skills first.
	if sk, err := loadSkillFromFile(name, s.skillFile(name), "managed", usage[name]); err == nil {
		if recordUsage {
			now := time.Now().UTC()
			u := sk.Usage
			u.ViewCount++
			u.UseCount++
			u.LastViewedAt = &now
			u.LastUsedAt = &now
			if u.State == "" || u.State == StateStale {
				u.State = StateActive
			}
			usage[name] = u
			_ = s.saveUsageLocked(usage)
			sk.Usage = u
		}
		return &sk, nil
	}

	// Check read-only workspace skills.
	if strings.TrimSpace(workspaceRoot) != "" {
		wsPath := filepath.Join(workspaceRoot, ".perrin", "skills", name, skillManifestFileName)
		if sk, err := loadSkillFromFile(name, wsPath, "workspace", UsageRecord{State: StateActive, CreatedBy: OriginUser}); err == nil {
			return &sk, nil
		}
	}

	// Check archived skills (read-only view without unarchiving).
	if sk, err := loadSkillFromFile(name, s.archiveSkillFile(name), "managed", usage[name]); err == nil {
		sk.Usage.State = StateArchived
		return &sk, nil
	}

	return nil, ErrNotFound
}

// Create creates a new managed skill and records it in usage telemetry and audit ledger.
func (s *Store) Create(in CreateInput) (*Skill, error) {
	if s == nil {
		return nil, fmt.Errorf("skills store is not initialized")
	}
	name := strings.ToLower(strings.TrimSpace(in.Name))
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	desc := strings.TrimSpace(s.redactText(in.Description))
	if desc == "" {
		return nil, fmt.Errorf("skill description is required")
	}
	body := strings.TrimSpace(s.redactText(in.Body))
	if body == "" {
		return nil, fmt.Errorf("skill body is required")
	}
	raw := formatSkillMarkdown(name, desc, normalizeList(in.Tags), normalizeList(in.Triggers), body)
	if len(raw) > MaxSkillBytes {
		return nil, fmt.Errorf("skill is %d bytes; limit is %d", len(raw), MaxSkillBytes)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := os.Stat(s.skillFile(name)); err == nil {
		return nil, ErrExists
	}

	usage, err := s.loadUsageLocked()
	if err != nil {
		return nil, err
	}
	if u, ok := usage[name]; ok && u.Locked && in.Actor != ActorUser {
		return nil, ErrLocked
	}

	if err := writePrivateFileAtomic(s.skillFile(name), []byte(raw)); err != nil {
		return nil, fmt.Errorf("failed to write skill %q: %w", name, err)
	}

	now := time.Now().UTC()
	createdBy := strings.TrimSpace(in.CreatedBy)
	if createdBy == "" {
		createdBy = OriginLearn
	}
	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		actor = ActorAgent
	}
	u := UsageRecord{
		CreatedBy: createdBy,
		State:     StateActive,
		CreatedAt: now,
	}
	usage[name] = u
	if err := s.saveUsageLocked(usage); err != nil {
		return nil, err
	}

	afterHash := s.storeBlobLocked([]byte(raw))
	s.appendLedgerLocked(LedgerEntry{
		Actor:     actor,
		Action:    "create",
		Skill:     name,
		Reason:    in.Reason,
		SessionID: in.SessionID,
		AfterHash: afterHash,
	})

	sk, err := loadSkillFromFile(name, s.skillFile(name), "managed", u)
	if err != nil {
		return nil, err
	}
	return &sk, nil
}

// Edit replaces a managed skill's description/body/tags while enforcing lock guards and ledgering.
func (s *Store) Edit(name, description, body string, tags, triggers []string, actor, sessionID, reason string) (*Skill, error) {
	if s == nil {
		return nil, fmt.Errorf("skills store is not initialized")
	}
	name = strings.ToLower(strings.TrimSpace(name))
	if err := ValidateName(name); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	usage, err := s.loadUsageLocked()
	if err != nil {
		return nil, err
	}
	existing, err := loadSkillFromFile(name, s.skillFile(name), "managed", usage[name])
	if err != nil {
		return nil, ErrNotFound
	}
	if actor == "" {
		actor = ActorAgent
	}
	if existing.Usage.Locked && actor != ActorUser {
		return nil, ErrLocked
	}

	desc := existing.Description
	if strings.TrimSpace(description) != "" {
		desc = strings.TrimSpace(s.redactText(description))
	}
	newBody := existing.Body
	if strings.TrimSpace(body) != "" {
		newBody = strings.TrimSpace(s.redactText(body))
	}
	if tags == nil {
		tags = existing.Tags
	} else {
		tags = normalizeList(tags)
	}
	if triggers == nil {
		triggers = existing.Triggers
	} else {
		triggers = normalizeList(triggers)
	}

	raw := formatSkillMarkdown(name, desc, tags, triggers, newBody)
	if len(raw) > MaxSkillBytes {
		return nil, fmt.Errorf("skill is %d bytes; limit is %d", len(raw), MaxSkillBytes)
	}

	beforeHash := s.storeBlobLocked([]byte(existing.Raw))
	if err := writePrivateFileAtomic(s.skillFile(name), []byte(raw)); err != nil {
		return nil, fmt.Errorf("failed to edit skill %q: %w", name, err)
	}
	afterHash := s.storeBlobLocked([]byte(raw))

	now := time.Now().UTC()
	u := existing.Usage
	u.PatchCount++
	u.LastPatchedAt = &now
	if u.State == "" || u.State == StateStale {
		u.State = StateActive
	}
	usage[name] = u
	if err := s.saveUsageLocked(usage); err != nil {
		return nil, err
	}

	s.appendLedgerLocked(LedgerEntry{
		Actor:      actor,
		Action:     "edit",
		Skill:      name,
		Reason:     reason,
		SessionID:  sessionID,
		BeforeHash: beforeHash,
		AfterHash:  afterHash,
	})

	sk, err := loadSkillFromFile(name, s.skillFile(name), "managed", u)
	if err != nil {
		return nil, err
	}
	return &sk, nil
}

// Patch performs a targeted, unique find-and-replace inside a managed skill's SKILL.md.
func (s *Store) Patch(name, find, replace, actor, sessionID, reason string) (*Skill, error) {
	if s == nil {
		return nil, fmt.Errorf("skills store is not initialized")
	}
	name = strings.ToLower(strings.TrimSpace(name))
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	if find == "" {
		return nil, fmt.Errorf("find string cannot be empty")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	usage, err := s.loadUsageLocked()
	if err != nil {
		return nil, err
	}
	existing, err := loadSkillFromFile(name, s.skillFile(name), "managed", usage[name])
	if err != nil {
		return nil, ErrNotFound
	}
	if actor == "" {
		actor = ActorAgent
	}
	if existing.Usage.Locked && actor != ActorUser {
		return nil, ErrLocked
	}

	count := strings.Count(existing.Raw, find)
	if count == 0 {
		return nil, fmt.Errorf("find string not found in skill %q", name)
	}
	if count > 1 {
		return nil, fmt.Errorf("find string matched %d times in skill %q; supply more context", count, name)
	}

	redactedReplace := s.redactText(replace)
	updatedRaw := strings.Replace(existing.Raw, find, redactedReplace, 1)
	if len(updatedRaw) > MaxSkillBytes {
		return nil, fmt.Errorf("patched skill is %d bytes; limit is %d", len(updatedRaw), MaxSkillBytes)
	}

	beforeHash := s.storeBlobLocked([]byte(existing.Raw))
	if err := writePrivateFileAtomic(s.skillFile(name), []byte(updatedRaw)); err != nil {
		return nil, fmt.Errorf("failed to patch skill %q: %w", name, err)
	}
	afterHash := s.storeBlobLocked([]byte(updatedRaw))

	now := time.Now().UTC()
	u := existing.Usage
	u.PatchCount++
	u.LastPatchedAt = &now
	if u.State == "" || u.State == StateStale {
		u.State = StateActive
	}
	usage[name] = u
	if err := s.saveUsageLocked(usage); err != nil {
		return nil, err
	}

	s.appendLedgerLocked(LedgerEntry{
		Actor:      actor,
		Action:     "patch",
		Skill:      name,
		Reason:     reason,
		SessionID:  sessionID,
		BeforeHash: beforeHash,
		AfterHash:  afterHash,
	})

	sk, err := loadSkillFromFile(name, s.skillFile(name), "managed", u)
	if err != nil {
		return nil, err
	}
	return &sk, nil
}

// Archive moves a managed skill into .archive/ (recoverable). Refuses locked or pinned skills for non-user actors.
func (s *Store) Archive(name, actor, sessionID, reason string) error {
	if s == nil {
		return fmt.Errorf("skills store is not initialized")
	}
	name = strings.ToLower(strings.TrimSpace(name))
	if err := ValidateName(name); err != nil {
		return err
	}
	if actor == "" {
		actor = ActorAgent
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	return s.archiveLocked(name, actor, sessionID, reason)
}

func (s *Store) archiveLocked(name, actor, sessionID, reason string) error {
	usage, err := s.loadUsageLocked()
	if err != nil {
		return err
	}
	existing, err := loadSkillFromFile(name, s.skillFile(name), "managed", usage[name])
	if err != nil {
		return ErrNotFound
	}
	if existing.Usage.Locked && actor != ActorUser {
		return ErrLocked
	}
	if existing.Usage.Pinned && actor != ActorUser {
		return ErrPinned
	}

	beforeHash := s.storeBlobLocked([]byte(existing.Raw))
	archRoot := filepath.Join(s.dir, archiveDirName)
	if err := ensurePrivateDir(archRoot); err != nil {
		return err
	}
	dest := s.archiveSkillDir(name)
	_ = os.RemoveAll(dest)
	if err := os.Rename(s.skillDir(name), dest); err != nil {
		return fmt.Errorf("failed to archive skill %q: %w", name, err)
	}

	now := time.Now().UTC()
	u := existing.Usage
	u.State = StateArchived
	u.ArchivedAt = &now
	usage[name] = u
	if err := s.saveUsageLocked(usage); err != nil {
		return err
	}

	s.appendLedgerLocked(LedgerEntry{
		Actor:      actor,
		Action:     "archive",
		Skill:      name,
		Reason:     reason,
		SessionID:  sessionID,
		BeforeHash: beforeHash,
	})
	return nil
}

// Restore moves an archived skill back into the active skills tree.
func (s *Store) Restore(name, actor, sessionID string) (*Skill, error) {
	if s == nil {
		return nil, fmt.Errorf("skills store is not initialized")
	}
	name = strings.ToLower(strings.TrimSpace(name))
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	if actor == "" {
		actor = ActorUser
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := os.Stat(s.skillFile(name)); err == nil {
		return nil, ErrExists
	}
	archData, err := os.ReadFile(s.archiveSkillFile(name))
	if err != nil {
		return nil, ErrNotFound
	}
	if err := os.Rename(s.archiveSkillDir(name), s.skillDir(name)); err != nil {
		return nil, fmt.Errorf("failed to restore skill %q: %w", name, err)
	}

	usage, err := s.loadUsageLocked()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	u := usage[name]
	if u.CreatedAt.IsZero() {
		u.CreatedAt = now
	}
	u.State = StateActive
	u.ArchivedAt = nil
	u.LastUsedAt = &now
	usage[name] = u
	if err := s.saveUsageLocked(usage); err != nil {
		return nil, err
	}

	afterHash := s.storeBlobLocked(archData)
	s.appendLedgerLocked(LedgerEntry{
		Actor:     actor,
		Action:    "restore",
		Skill:     name,
		SessionID: sessionID,
		AfterHash: afterHash,
	})

	sk, err := loadSkillFromFile(name, s.skillFile(name), "managed", u)
	if err != nil {
		return nil, err
	}
	return &sk, nil
}

// SetPinned toggles whether a skill is protected from automatic archival and agent deletion.
func (s *Store) SetPinned(name string, pinned bool) error {
	return s.updateUsageFlag(name, func(u *UsageRecord) { u.Pinned = pinned })
}

// SetLocked toggles whether the agent is barred from modifying the skill at all.
func (s *Store) SetLocked(name string, locked bool) error {
	return s.updateUsageFlag(name, func(u *UsageRecord) { u.Locked = locked })
}

// Adopt hands an unmanaged or foreground-created skill over to the curator lifecycle
// without resetting its inactivity clock.
func (s *Store) Adopt(name string) error {
	if s == nil {
		return fmt.Errorf("skills store is not initialized")
	}
	name = strings.ToLower(strings.TrimSpace(name))
	if err := ValidateName(name); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := os.Stat(s.skillFile(name)); err != nil {
		return ErrNotFound
	}
	usage, err := s.loadUsageLocked()
	if err != nil {
		return err
	}
	u := usage[name]
	if u.CreatedAt.IsZero() {
		if info, statErr := os.Stat(s.skillFile(name)); statErr == nil {
			u.CreatedAt = info.ModTime().UTC()
		} else {
			u.CreatedAt = time.Now().UTC()
		}
	}
	if u.State == "" {
		u.State = StateActive
	}
	u.CreatedBy = OriginAgent
	usage[name] = u
	if err := s.saveUsageLocked(usage); err != nil {
		return err
	}
	s.appendLedgerLocked(LedgerEntry{
		Actor:  ActorUser,
		Action: "adopt",
		Skill:  name,
		Reason: "adopted into curator lifecycle",
	})
	return nil
}

func (s *Store) updateUsageFlag(name string, fn func(*UsageRecord)) error {
	if s == nil {
		return fmt.Errorf("skills store is not initialized")
	}
	name = strings.ToLower(strings.TrimSpace(name))
	if err := ValidateName(name); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	_, activeErr := os.Stat(s.skillFile(name))
	_, archErr := os.Stat(s.archiveSkillFile(name))
	if activeErr != nil && archErr != nil {
		return ErrNotFound
	}

	usage, err := s.loadUsageLocked()
	if err != nil {
		return err
	}
	u := usage[name]
	if u.CreatedAt.IsZero() {
		u.CreatedAt = time.Now().UTC()
	}
	if u.State == "" {
		if activeErr == nil {
			u.State = StateActive
		} else {
			u.State = StateArchived
		}
	}
	fn(&u)
	usage[name] = u
	return s.saveUsageLocked(usage)
}

// RenderIndexPrompt builds a compact progressive-disclosure skill catalog for the system prompt.
func (s *Store) RenderIndexPrompt(workspaceRoot string, maxChars int) (string, error) {
	if s == nil {
		return "", nil
	}
	if maxChars <= 0 {
		maxChars = DefaultMaxIndexChars
	}
	all, err := s.List(workspaceRoot, false)
	if err != nil {
		return "", err
	}
	if len(all) == 0 {
		return "", nil
	}

	var sb strings.Builder
	sb.WriteString("Use `skill_view` to load a skill's full instructions before applying it.\n")
	included := 0
	for _, sk := range all {
		line := fmt.Sprintf("- %s: %s", sk.Name, strings.Join(strings.Fields(sk.Description), " "))
		if len(sk.Tags) > 0 {
			line += " [" + strings.Join(sk.Tags, ", ") + "]"
		}
		if sb.Len()+len(line)+1 > maxChars && included > 0 {
			sb.WriteString(fmt.Sprintf("... (%d additional skills available via skill_view)\n", len(all)-included))
			break
		}
		sb.WriteString(line)
		sb.WriteByte('\n')
		included++
	}
	return strings.TrimSpace(sb.String()), nil
}

// Ledger returns audit ledger entries newest-first, optionally filtered by skill name.
func (s *Store) Ledger(skillFilter string, limit int) ([]LedgerEntry, error) {
	if s == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 20
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	entries, err := s.readLedgerLocked()
	if err != nil {
		return nil, err
	}
	filter := strings.ToLower(strings.TrimSpace(skillFilter))
	var out []LedgerEntry
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if filter != "" && strings.ToLower(e.Skill) != filter {
			continue
		}
		out = append(out, e)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// Rollback reverts a single ledger entry using the content-addressed blob store.
// Before mutating, it captures the current state into a new rollback ledger entry
// so a rollback itself can be undone.
func (s *Store) Rollback(entryID string) (*LedgerEntry, error) {
	if s == nil {
		return nil, fmt.Errorf("skills store is not initialized")
	}
	entryID = strings.TrimSpace(entryID)
	if entryID == "" {
		return nil, fmt.Errorf("ledger entry id is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	entries, err := s.readLedgerLocked()
	if err != nil {
		return nil, err
	}
	var target *LedgerEntry
	for i := range entries {
		if entries[i].ID == entryID {
			e := entries[i]
			target = &e
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("ledger entry %q not found", entryID)
	}
	if err := ValidateName(target.Skill); err != nil {
		return nil, err
	}

	// Capture current live state for reversibility.
	var currentHash string
	if curData, err := os.ReadFile(s.skillFile(target.Skill)); err == nil {
		currentHash = s.storeBlobLocked(curData)
	}

	usage, err := s.loadUsageLocked()
	if err != nil {
		return nil, err
	}

	if target.BeforeHash == "" {
		// Target created or restored the skill; rolling back removes the live copy.
		_ = os.RemoveAll(s.skillDir(target.Skill))
		delete(usage, target.Skill)
		if err := s.saveUsageLocked(usage); err != nil {
			return nil, err
		}
	} else {
		blobData, err := os.ReadFile(s.blobPath(target.BeforeHash))
		if err != nil {
			return nil, fmt.Errorf("cannot restore blob %s: %w", target.BeforeHash, err)
		}
		if err := writePrivateFileAtomic(s.skillFile(target.Skill), blobData); err != nil {
			return nil, fmt.Errorf("failed to restore skill %q: %w", target.Skill, err)
		}
		// Remove any stale archived copy if restoring from an archive mutation.
		_ = os.RemoveAll(s.archiveSkillDir(target.Skill))
		u := usage[target.Skill]
		now := time.Now().UTC()
		if u.CreatedAt.IsZero() {
			u.CreatedAt = now
		}
		u.State = StateActive
		u.ArchivedAt = nil
		usage[target.Skill] = u
		if err := s.saveUsageLocked(usage); err != nil {
			return nil, err
		}
	}

	rec := s.appendLedgerLocked(LedgerEntry{
		Actor:      ActorUser,
		Action:     "rollback",
		Skill:      target.Skill,
		Reason:     "rollback " + target.ID,
		BeforeHash: currentHash,
		AfterHash:  target.BeforeHash,
	})
	return &rec, nil
}

// --- persistence & parsing helpers ---

func (s *Store) loadUsageLocked() (map[string]UsageRecord, error) {
	data, err := os.ReadFile(s.usagePath())
	if err != nil {
		if os.IsNotExist(err) {
			return make(map[string]UsageRecord), nil
		}
		return nil, fmt.Errorf("failed to read skills usage telemetry: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return make(map[string]UsageRecord), nil
	}
	var usage map[string]UsageRecord
	if err := json.Unmarshal(data, &usage); err != nil {
		return nil, fmt.Errorf("damaged skills usage file %s: %w", s.usagePath(), err)
	}
	if usage == nil {
		usage = make(map[string]UsageRecord)
	}
	return usage, nil
}

func (s *Store) saveUsageLocked(usage map[string]UsageRecord) error {
	data, err := json.MarshalIndent(usage, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writePrivateFileAtomic(s.usagePath(), data)
}

func (s *Store) storeBlobLocked(data []byte) string {
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	path := s.blobPath(hash)
	if _, err := os.Stat(path); err == nil {
		return hash
	}
	_ = writePrivateFileAtomic(path, data)
	return hash
}

func (s *Store) appendLedgerLocked(entry LedgerEntry) LedgerEntry {
	if entry.ID == "" {
		entry.ID = generateID("led")
	}
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return entry
	}
	line = append(line, '\n')
	_ = ensurePrivateDir(s.dir)
	f, err := os.OpenFile(s.ledgerPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return entry
	}
	defer f.Close()
	if runtime.GOOS != "windows" {
		_ = f.Chmod(0o600)
	}
	_, _ = f.Write(line)
	return entry
}

func (s *Store) readLedgerLocked() ([]LedgerEntry, error) {
	f, err := os.Open(s.ledgerPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var entries []LedgerEntry
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var e LedgerEntry
		if err := json.Unmarshal([]byte(line), &e); err == nil {
			entries = append(entries, e)
		}
	}
	return entries, scanner.Err()
}

func loadSkillFromFile(name, path, source string, u UsageRecord) (Skill, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Skill{}, err
	}
	raw := string(data)
	desc, tags, triggers, body := parseSkillMarkdown(raw)
	if desc == "" {
		desc = firstNonEmptyLine(body)
	}
	if u.State == "" {
		u.State = StateActive
	}
	if u.CreatedAt.IsZero() {
		if info, statErr := os.Stat(path); statErr == nil {
			u.CreatedAt = info.ModTime().UTC()
		}
	}
	return Skill{
		Name:        name,
		Description: desc,
		Tags:        tags,
		Triggers:    triggers,
		Body:        body,
		Raw:         raw,
		Path:        path,
		Source:      source,
		Usage:       u,
	}, nil
}

func formatSkillMarkdown(name, description string, tags, triggers []string, body string) string {
	var sb strings.Builder
	sb.WriteString("---\n")
	sb.WriteString("name: " + name + "\n")
	sb.WriteString("description: " + singleLine(description) + "\n")
	if len(tags) > 0 {
		sb.WriteString("tags: [" + strings.Join(tags, ", ") + "]\n")
	}
	if len(triggers) > 0 {
		sb.WriteString("triggers: [" + strings.Join(triggers, ", ") + "]\n")
	}
	sb.WriteString("---\n\n")
	sb.WriteString(strings.TrimSpace(body))
	sb.WriteByte('\n')
	return sb.String()
}

func parseSkillMarkdown(raw string) (description string, tags, triggers []string, body string) {
	trimmed := strings.TrimLeft(raw, "\ufeff")
	if !strings.HasPrefix(trimmed, "---\n") && !strings.HasPrefix(trimmed, "---\r\n") {
		return "", nil, nil, strings.TrimSpace(trimmed)
	}
	lines := strings.Split(trimmed, "\n")
	endIdx := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			endIdx = i
			break
		}
	}
	if endIdx < 0 {
		return "", nil, nil, strings.TrimSpace(trimmed)
	}
	for _, line := range lines[1:endIdx] {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		val = strings.Trim(val, `"'`)
		switch key {
		case "description":
			description = val
		case "tags":
			tags = parseInlineList(val)
		case "triggers":
			triggers = parseInlineList(val)
		}
	}
	body = strings.TrimSpace(strings.Join(lines[endIdx+1:], "\n"))
	return description, tags, triggers, body
}

func parseInlineList(raw string) []string {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "[")
	raw = strings.TrimSuffix(raw, "]")
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	var out []string
	for _, p := range parts {
		item := strings.TrimSpace(strings.Trim(p, `"'`))
		if item != "" {
			out = append(out, item)
		}
	}
	return normalizeList(out)
}

func normalizeList(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		for _, part := range strings.Split(raw, ",") {
			item := strings.ToLower(strings.TrimSpace(part))
			if item == "" || seen[item] {
				continue
			}
			seen[item] = true
			out = append(out, item)
		}
	}
	return out
}

func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(line, "#"))
		if line != "" {
			if len(line) > 120 {
				return strings.ToValidUTF8(line[:120], "") + "..."
			}
			return line
		}
	}
	return ""
}

func generateID(prefix string) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s_%s_%s", prefix, time.Now().UTC().Format("20060102150405"), hex.EncodeToString(b))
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
	if runtime.GOOS != "windows" {
		return os.Chmod(path, 0o600)
	}
	return nil
}
