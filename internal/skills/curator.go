package skills

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// CuratorConfig governs deterministic skill lifecycle maintenance.
type CuratorConfig struct {
	Enabled          bool
	IntervalHours    int
	StaleAfterDays   int
	ArchiveAfterDays int
}

// DefaultCuratorConfig returns safe default curator settings.
func DefaultCuratorConfig() CuratorConfig {
	return CuratorConfig{
		Enabled:          true,
		IntervalHours:    168, // 7 days
		StaleAfterDays:   14,
		ArchiveAfterDays: 30,
	}
}

type curatorState struct {
	LastRunAt *time.Time `json:"last_run_at,omitempty"`
	Paused    bool       `json:"paused,omitempty"`
}

// CuratorReport summarizes one deterministic curator maintenance pass.
type CuratorReport struct {
	Now            time.Time `json:"now"`
	DryRun         bool      `json:"dry_run"`
	FirstRunSeeded bool      `json:"first_run_seeded"`
	SkippedReason  string    `json:"skipped_reason,omitempty"`
	Checked        int       `json:"checked"`
	MarkedStale    []string  `json:"marked_stale,omitempty"`
	Archived       []string  `json:"archived,omitempty"`
	Protected      []string  `json:"protected,omitempty"`
}

// SkillLRU reports least-recently-used managed skills for status inspection.
type SkillLRU struct {
	Name         string    `json:"name"`
	State        string    `json:"state"`
	UseCount     int       `json:"use_count"`
	LastActivity time.Time `json:"last_activity"`
}

// CuratorStatus summarizes the managed and unmanaged skill library state.
type CuratorStatus struct {
	ManagedTotal      int        `json:"managed_total"`
	Active            int        `json:"active"`
	Stale             int        `json:"stale"`
	Archived          int        `json:"archived"`
	Unmanaged         int        `json:"unmanaged"`
	Pinned            []string   `json:"pinned,omitempty"`
	Locked            []string   `json:"locked,omitempty"`
	LastRunAt         *time.Time `json:"last_run_at,omitempty"`
	Paused            bool       `json:"paused"`
	LeastRecentlyUsed []SkillLRU `json:"least_recently_used,omitempty"`
}

// SetCuratorPaused pauses or resumes automatic curator runs.
func (s *Store) SetCuratorPaused(paused bool) error {
	if s == nil {
		return fmt.Errorf("skills store is not initialized")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.loadCuratorStateLocked()
	st.Paused = paused
	return s.saveCuratorStateLocked(st)
}

// CuratorStatus reports current skill counts, pinned/locked lists, and LRU skills.
func (s *Store) CuratorStatus() (CuratorStatus, error) {
	if s == nil {
		return CuratorStatus{}, nil
	}
	all, err := s.List("", true)
	if err != nil {
		return CuratorStatus{}, err
	}

	s.mu.RLock()
	st := s.loadCuratorStateLocked()
	s.mu.RUnlock()

	status := CuratorStatus{
		LastRunAt: st.LastRunAt,
		Paused:    st.Paused,
	}
	var lru []SkillLRU
	for _, sk := range all {
		if sk.Source != "managed" {
			continue
		}
		if sk.Usage.Pinned {
			status.Pinned = append(status.Pinned, sk.Name)
		}
		if sk.Usage.Locked {
			status.Locked = append(status.Locked, sk.Name)
		}
		if sk.Usage.CreatedBy != OriginAgent {
			status.Unmanaged++
			continue
		}
		status.ManagedTotal++
		switch sk.Usage.State {
		case StateArchived:
			status.Archived++
		case StateStale:
			status.Stale++
			lru = append(lru, SkillLRU{Name: sk.Name, State: sk.Usage.State, UseCount: sk.Usage.UseCount, LastActivity: sk.Usage.LastActivityAt()})
		default:
			status.Active++
			lru = append(lru, SkillLRU{Name: sk.Name, State: StateActive, UseCount: sk.Usage.UseCount, LastActivity: sk.Usage.LastActivityAt()})
		}
	}

	sort.Slice(lru, func(i, j int) bool {
		return lru[i].LastActivity.Before(lru[j].LastActivity)
	})
	if len(lru) > 5 {
		lru = lru[:5]
	}
	status.LeastRecentlyUsed = lru
	return status, nil
}

// RunCurator executes the deterministic inactivity lifecycle pass:
//   - Only touches curator-managed skills (created_by == "agent").
//   - Never touches pinned or locked skills.
//   - Applies a grace floor for never-used skills (use_count == 0) until stale_after_days.
//   - On first automatic run (force == false), seeds last_run_at and defers real mutations.
func (s *Store) RunCurator(cfg CuratorConfig, now time.Time, dryRun, force bool) (CuratorReport, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	report := CuratorReport{Now: now, DryRun: dryRun}
	if s == nil {
		return report, nil
	}
	if cfg.IntervalHours <= 0 {
		cfg.IntervalHours = DefaultCuratorConfig().IntervalHours
	}
	if cfg.StaleAfterDays <= 0 {
		cfg.StaleAfterDays = DefaultCuratorConfig().StaleAfterDays
	}
	if cfg.ArchiveAfterDays <= 0 {
		cfg.ArchiveAfterDays = DefaultCuratorConfig().ArchiveAfterDays
	}
	if cfg.ArchiveAfterDays < cfg.StaleAfterDays {
		cfg.ArchiveAfterDays = cfg.StaleAfterDays
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	st := s.loadCuratorStateLocked()
	if !force {
		if !cfg.Enabled {
			report.SkippedReason = "curator disabled"
			return report, nil
		}
		if st.Paused {
			report.SkippedReason = "curator paused"
			return report, nil
		}
		if st.LastRunAt == nil {
			// First-run grace: seed last_run_at so the user has one full interval before pruning.
			report.FirstRunSeeded = true
			if !dryRun {
				t := now
				st.LastRunAt = &t
				_ = s.saveCuratorStateLocked(st)
			}
			return report, nil
		}
		interval := time.Duration(cfg.IntervalHours) * time.Hour
		if now.Sub(*st.LastRunAt) < interval {
			report.SkippedReason = "interval not elapsed"
			return report, nil
		}
	}

	usage, err := s.loadUsageLocked()
	if err != nil {
		return report, err
	}

	staleThreshold := time.Duration(cfg.StaleAfterDays) * 24 * time.Hour
	archiveThreshold := time.Duration(cfg.ArchiveAfterDays) * 24 * time.Hour

	entries, err := os.ReadDir(s.dir)
	if err != nil && !os.IsNotExist(err) {
		return report, err
	}

	changedUsage := false
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || strings.HasPrefix(name, ".") || ValidateName(name) != nil {
			continue
		}
		if _, err := os.Stat(s.skillFile(name)); err != nil {
			continue
		}
		u, ok := usage[name]
		if !ok || u.CreatedBy != OriginAgent {
			// Hand-written or foreground-created skills are never auto-pruned unless adopted.
			continue
		}
		report.Checked++
		if u.Pinned || u.Locked {
			report.Protected = append(report.Protected, name)
			continue
		}

		age := now.Sub(u.CreatedAt)
		idle := now.Sub(u.LastActivityAt())

		// Grace floor: never-used skills are not archived before stale_after_days.
		if idle >= archiveThreshold && (u.UseCount > 0 || age >= staleThreshold) {
			report.Archived = append(report.Archived, name)
			if !dryRun {
				if err := s.archiveLocked(name, ActorCurator, "", fmt.Sprintf("unused for %d days", int(idle.Hours()/24))); err == nil {
					// Reload usage map after archiveLocked saved it.
					if refreshed, rerr := s.loadUsageLocked(); rerr == nil {
						usage = refreshed
					}
				}
			}
			continue
		}

		if idle >= staleThreshold && u.State != StateStale {
			report.MarkedStale = append(report.MarkedStale, name)
			if !dryRun {
				u.State = StateStale
				usage[name] = u
				changedUsage = true
			}
		}
	}

	if !dryRun {
		if changedUsage {
			if err := s.saveUsageLocked(usage); err != nil {
				return report, err
			}
		}
		t := now
		st.LastRunAt = &t
		_ = s.saveCuratorStateLocked(st)
	}

	sort.Strings(report.MarkedStale)
	sort.Strings(report.Archived)
	sort.Strings(report.Protected)
	return report, nil
}

func (s *Store) loadCuratorStateLocked() curatorState {
	data, err := os.ReadFile(s.curatorStatePath())
	if err != nil {
		return curatorState{}
	}
	var st curatorState
	_ = json.Unmarshal(data, &st)
	return st
}

func (s *Store) saveCuratorStateLocked(st curatorState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writePrivateFileAtomic(s.curatorStatePath(), data)
}
