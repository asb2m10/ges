package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// cmdSubmit registers an entry and spawns a detached job. When separateStreams
// is true, stdout and stderr are written to distinct files; otherwise they
// share a single "stdout" file descriptor. entryNameOverride, if non-empty,
// takes precedence over both the script's own "entry-name" directive and its
// base file name when registering a new entry (it has no effect when
// resubmitting an existing entry by name).
func (w *Workspace) cmdSubmit(arg string, separateStreams bool, entryNameOverride string) error {
	var target, entryName string
	var tags, dds []string
	if isPathLike(arg) {
		abs, err := filepath.Abs(arg)
		if err != nil {
			return err
		}
		if _, err := os.Stat(abs); err != nil {
			return fmt.Errorf("cannot submit %q: %w", arg, err)
		}
		target = abs
		// Inspect the script for a "## ges" configuration block; an
		// "entry-name" directive overrides the registered entry name, and a
		// "tags" directive is copied onto every job submitted from it.
		cfg, err := parseEntryConfig(abs)
		if err != nil {
			return err
		}
		entryName = filepath.Base(arg)
		if cfg != nil {
			if cfg.Name != "" {
				entryName = cfg.Name
			}
			tags = cfg.Tags
			dds = cfg.DDs
		}
		if entryNameOverride != "" {
			entryName = entryNameOverride
		}
		if err := w.registerEntry(entryName, target, cfg); err != nil {
			return err
		}
	} else {
		// Submit an existing entry by name.
		entryName = arg
		resolved, err := w.resolveEntry(entryName)
		if err != nil {
			return err
		}
		if _, err := os.Stat(resolved); err != nil {
			return fmt.Errorf("cannot submit %q: %w", entryName, err)
		}
		target = resolved
		tags = w.resolveEntryTags(entryName)
		dds = w.resolveEntryDDs(entryName)
	}

	num, err := w.nextJobNumber()
	if err != nil {
		return err
	}
	dir := w.JobDir(num, entryName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	self, err := os.Executable()
	if err != nil {
		return err
	}
	streamFlag := "0"
	if separateStreams {
		streamFlag = "1"
	}

	// Each "dd" directive links a file of the same name sitting alongside the
	// target script into the job's environment. Resolve the full paths now,
	// while the target's directory is at hand, and hand them to the
	// supervisor as "ddname=/full/path" pairs.
	ddPairs := make([]string, len(dds))
	for i, name := range dds {
		ddPairs[i] = name + "=" + filepath.Join(filepath.Dir(target), name)
	}

	// Re-exec ges as the detached supervisor for this job: it starts the
	// target, waits on it, and writes sysmsg/spec. Running
	// the target directly here wouldn't let us observe its end-of-job
	// exit code/CPU time without ges itself blocking on it, which would
	// defeat the "submit returns immediately" contract.
	cmd := exec.Command(self, runJobCmd, dir, target, streamFlag, strings.Join(tags, ","), strings.Join(ddPairs, ","))
	cmd.Stdin = nil
	// Detach from the controlling terminal / session.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	if err := cmd.Start(); err != nil {
		return err
	}
	// Release the supervisor so it is fully detached.
	_ = cmd.Process.Release()

	fmt.Println(formatJobNumber(num))
	return nil
}

// cmdInline creates an entry from a shell command given as a single string
// (e.g. `ges --inline "find . -name 'ok'"`): it writes the command into a
// generated "#!/bin/sh" script under the workspace's inline directory, then
// submits that script exactly as `ges submit ./script` would, registering it
// as a plain entry and launching the job. entryName, if non-empty, is used as
// both the generated script's file name and the registered entry name
// instead of the default "inline-<unix-nanoseconds>".
func (w *Workspace) cmdInline(command string, separateStreams bool, entryName string) error {
	if strings.TrimSpace(command) == "" {
		return errors.New("--inline requires a non-empty command")
	}

	name := entryName
	if name == "" {
		name = fmt.Sprintf("inline-%d", time.Now().UnixNano())
	}
	path := filepath.Join(w.InlineDir(), name)
	script := "#!/bin/sh\n" + command + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		return err
	}

	return w.cmdSubmit(path, separateStreams, "")
}

// cmdJobs lists jobs and their status.
func (w *Workspace) cmdJobs() error {
	jobs, err := w.listJobs()
	if err != nil {
		return err
	}
	fmt.Printf("%-8s %-20s %-8s %s\n", "JOB", "ENTRY", "STATUS", "PID")
	for _, j := range jobs {
		status, pid := "done", ""
		if j.Running() {
			status, pid = "running", fmt.Sprint(j.PID)
		}
		fmt.Printf("%-8s %-20s %-8s %s\n", formatJobNumber(j.Number), j.Entry, status, pid)
	}
	return nil
}

// resolveSpoolFile locates a job by number and resolves which file in its
// spool directory to read: "stdout" by default, or "<ddName>" when one is
// given (letting a script's own output files, dropped alongside stdout via
// GES_SPOOL_DIR, be read the same way).
func (w *Workspace) resolveSpoolFile(arg, ddName string) (*Job, string, error) {
	num, err := parseJobNumber(arg)
	if err != nil {
		return nil, "", err
	}
	j, err := w.findJob(num)
	if err != nil {
		return nil, "", err
	}
	name := "stdout"
	if ddName != "" {
		if !validEntryName(ddName) {
			return nil, "", fmt.Errorf("invalid --dd %q", ddName)
		}
		name = ddName
	}
	return j, filepath.Join(j.Dir, name), nil
}

// cmdLog prints the full contents of a job's stdout (or, with ddName set, the
// named file in its spool directory) to stdout, like `cat`.
func (w *Workspace) cmdLog(arg, ddName string) error {
	_, path, err := w.resolveSpoolFile(arg, ddName)
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(os.Stdout, f)
	return err
}

// cmdTail prints the last `lines` lines of a job's stdout (or, with ddName
// set, the named file in its spool directory), like `tail -n`. When follow is
// true, it then keeps streaming appended output as the job runs, like
// `tail -f`, stopping once the job has finished and no more data arrives.
func (w *Workspace) cmdTail(arg, ddName string, follow bool, lines int) error {
	j, path, err := w.resolveSpoolFile(arg, ddName)
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	data, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	if _, err := os.Stdout.WriteString(lastLines(string(data), lines)); err != nil {
		return err
	}
	if !follow {
		return nil
	}

	for {
		chunk, err := io.ReadAll(f)
		if err != nil {
			return err
		}
		if len(chunk) > 0 {
			if _, err := os.Stdout.Write(chunk); err != nil {
				return err
			}
			continue
		}
		fresh, err := w.findJob(j.Number)
		if err == nil && !fresh.Running() {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// lastLines returns the last n newline-terminated (or trailing partial)
// lines of s, preserving their original line endings.
func lastLines(s string, n int) string {
	if n <= 0 || s == "" {
		return ""
	}
	parts := strings.SplitAfter(s, "\n")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	if len(parts) > n {
		parts = parts[len(parts)-n:]
	}
	return strings.Join(parts, "")
}

// cmdKill stops a running job.
func (w *Workspace) cmdKill(arg string) error {
	num, err := parseJobNumber(arg)
	if err != nil {
		return err
	}
	j, err := w.findJob(num)
	if err != nil {
		return err
	}
	if !j.Running() {
		fmt.Printf("job %s is not running\n", formatJobNumber(num))
		return nil
	}
	if err := syscall.Kill(j.PID, syscall.SIGTERM); err != nil {
		return err
	}
	fmt.Printf("job %s killed\n", formatJobNumber(num))
	return nil
}

// cmdPurge deletes a job's spooled output.
func (w *Workspace) cmdPurge(arg string) error {
	num, err := parseJobNumber(arg)
	if err != nil {
		return err
	}
	j, err := w.findJob(num)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(j.Dir); err != nil {
		return err
	}
	fmt.Printf("job %s purged\n", formatJobNumber(num))
	return nil
}

// cmdPurgeTag deletes the spooled output of every job carrying the given tag.
func (w *Workspace) cmdPurgeTag(tag string) error {
	jobs, err := w.listJobs()
	if err != nil {
		return err
	}
	purged := 0
	for _, j := range jobs {
		if !j.HasTag(tag) {
			continue
		}
		if err := os.RemoveAll(j.Dir); err != nil {
			return err
		}
		fmt.Printf("job %s purged\n", formatJobNumber(j.Number))
		purged++
	}
	if purged == 0 {
		fmt.Printf("no jobs tagged %q\n", tag)
	}
	return nil
}

// cmdEntry lists registered entries.
func (w *Workspace) cmdEntry() error {
	entries, err := os.ReadDir(w.EntryDir())
	if err != nil {
		return err
	}
	for _, e := range entries {
		target, _ := w.resolveEntry(e.Name())
		suffix := ""
		if e.IsDir() {
			suffix = " [configured]"
		}
		if tags := w.resolveEntryTags(e.Name()); len(tags) > 0 {
			suffix += "  tags=" + strings.Join(tags, ",")
		}
		if dds := w.resolveEntryDDs(e.Name()); len(dds) > 0 {
			suffix += "  dd=" + strings.Join(dds, ",")
		}
		fmt.Printf("%-20s -> %s%s\n", e.Name(), target, suffix)
	}
	return nil
}
