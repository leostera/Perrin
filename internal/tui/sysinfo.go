package tui

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/mevarx/Perrin/internal/safetext"
)

type systemStatus struct {
	ramUsedBytes  uint64
	ramTotalBytes uint64
	ramPercent    float64
	hasRAM        bool

	batPercent  int
	batCharging bool
	hasBattery  bool

	gitBranch    string
	gitStaged    int
	gitModified  int
	gitUntracked int
	gitChanges   []string
	gitTotal     int
	hasGit       bool
}

type sysStatusMsg struct {
	status systemStatus
}

func (m *Model) refreshSystemStatusCmd() tea.Cmd {
	root := m.workspaceRoot
	return func() tea.Msg {
		return sysStatusMsg{status: collectSystemStatus(root)}
	}
}

func collectSystemStatus(workspaceRoot string) systemStatus {
	var st systemStatus
	if used, total, pct, ok := readRAMInfo(); ok {
		st.ramUsedBytes = used
		st.ramTotalBytes = total
		st.ramPercent = pct
		st.hasRAM = true
	}
	if pct, charging, ok := readBatteryInfo(); ok {
		st.batPercent = pct
		st.batCharging = charging
		st.hasBattery = true
	}
	st.readGitStatus(workspaceRoot)
	return st
}

func (st *systemStatus) readGitStatus(root string) {
	if strings.TrimSpace(root) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", root, "-c", "core.quotePath=false", "status", "--porcelain=v1", "-b", "--", ".")
	out, err := cmd.Output()
	if err != nil {
		return
	}
	st.hasGit = true
	lines := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n")
	for i, line := range lines {
		if i == 0 && strings.HasPrefix(line, "## ") {
			head := strings.TrimPrefix(line, "## ")
			head = strings.TrimPrefix(head, "No commits yet on ")
			if b, _, found := strings.Cut(head, "..."); found {
				head = b
			} else if b, _, found := strings.Cut(head, " "); found {
				head = b
			}
			st.gitBranch = safetext.Sanitize(strings.TrimSpace(head))
			continue
		}
		if len(line) < 4 {
			continue
		}
		x, y := line[0], line[1]
		st.gitTotal++
		if len(st.gitChanges) < 5 {
			status := strings.TrimSpace(line[:2])
			if status == "??" {
				status = "?"
			}
			path := line[3:]
			// Unquote ordinary spaced paths but keep control characters escaped.
			if strings.HasPrefix(path, `"`) && !strings.Contains(path, `\`) {
				if name, err := strconv.Unquote(path); err == nil {
					path = name
				}
			}
			st.gitChanges = append(st.gitChanges, status+" "+safetext.Sanitize(path))
		}
		if x == '?' && y == '?' {
			st.gitUntracked++
			continue
		}
		if x != ' ' {
			st.gitStaged++
		}
		if y != ' ' {
			st.gitModified++
		}
	}
	if st.gitBranch == "" {
		st.gitBranch = "HEAD"
	}
}
