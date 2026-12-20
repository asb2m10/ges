package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// Workspace holds the on-disk paths ges operates on:
//   - entries and inline scripts under the XDG data dir
//     ($XDG_DATA_HOME/ges or ~/.local/share/ges)
//   - jobs and the job counter under the XDG state dir
//     ($XDG_STATE_HOME/ges or ~/.local/state/ges)
type Workspace struct {
	DataDir  string
	StateDir string
}

// NewWorkspace resolves the data and state directories and ensures the
// required directory structure exists.
func NewWorkspace() (*Workspace, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	w := &Workspace{
		DataDir:  filepath.Join(xdgDataHome(home), "ges"),
		StateDir: filepath.Join(xdgStateHome(home), "ges"),
	}
	for _, dir := range []string{w.EntryDir(), w.InlineDir(), w.JobsDir()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	return w, nil
}

// xdgDataHome returns $XDG_DATA_HOME, or ~/.local/share if unset/empty.
func xdgDataHome(home string) string {
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return dir
	}
	return filepath.Join(home, ".local", "share")
}

// xdgStateHome returns $XDG_STATE_HOME, or ~/.local/state if unset/empty.
func xdgStateHome(home string) string {
	if dir := os.Getenv("XDG_STATE_HOME"); dir != "" {
		return dir
	}
	return filepath.Join(home, ".local", "state")
}

func (w *Workspace) EntryDir() string    { return filepath.Join(w.DataDir, "entry") }
func (w *Workspace) JobsDir() string     { return filepath.Join(w.StateDir, "jobs") }
func (w *Workspace) CounterFile() string { return filepath.Join(w.StateDir, "jobcounter") }

// InlineDir holds the generated shell scripts backing "ges --inline" entries.
func (w *Workspace) InlineDir() string { return filepath.Join(w.DataDir, "inline") }

// EntryLink returns the symlink path for a registered entry.
func (w *Workspace) EntryLink(name string) string {
	return filepath.Join(w.EntryDir(), name)
}

// JobDir returns the spool directory for a job number + entry name.
func (w *Workspace) JobDir(jobNumber uint32, entry string) string {
	return filepath.Join(w.JobsDir(), fmt.Sprintf("%s-%s", formatJobNumber(jobNumber), entry))
}