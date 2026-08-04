package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

const usage = `ges - gnu entry system

Usage:
  ges                                      launch the interactive TUI job
                                          browser (jobs -> files -> pager)
  ges submit [--use-stdout-stderr] [--entry-name <name>] <./executable | entry-name>
                                          submit a job, print its job number
                                          (stderr shares stdout unless the flag
                                          keeps them in separate files;
                                          --entry-name overrides the
                                          registered entry name)
  ges --inline [--use-stdout-stderr] [--entry-name <name>] "<shell command>"
                                          create an entry wrapping the given
                                          shell command in a generated script,
                                          then submit it (--entry-name gives
                                          it a readable name instead of the
                                          generated one)
  ges jobs                                list jobs and their status
  ges log <job-number> [--dd <name>]      print a job's stdout (or, with
                                          --dd, the named file from its
                                          spool directory), like cat
  ges tail [-f] [-n <lines>] <job-number> [--dd <name>]
                                          print the last <lines> (default 10)
                                          of a job's stdout (or, with --dd,
                                          the named spool file); -f keeps
                                          streaming new output until the job
                                          finishes
  ges kill <job-number>                   stop a running job
  ges purge <job-number>                  delete a job's spooled output
  ges purge --tag <tag>                   delete every job tagged <tag>
  ges entry                               list registered entries
`

// isPathLike reports whether the argument refers to a filesystem path rather
// than a bare entry name.
func isPathLike(s string) bool {
	return strings.ContainsRune(s, '/')
}

// validEntryName reports whether name is safe to use as an entry (and, for
// inline jobs, generated script) name: non-empty, and not a path component
// that could escape the entry/inline directory.
func validEntryName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsRune(name, '/')
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == runJobCmd {
		runJobSupervisor(os.Args[2:])
		return
	}

	w, err := NewWorkspace()
	if err != nil {
		fatal(err)
	}

	if len(os.Args) < 2 {
		if err := runTUI(w); err != nil {
			fatal(err)
		}
		return
	}

	cmd, args := os.Args[1], os.Args[2:]
	switch cmd {
	case "submit":
		target, separate, entryName := parseSubmitArgs(args)
		if target == "" {
			fmt.Fprintln(os.Stderr, "usage: ges submit [--use-stdout-stderr] [--entry-name <name>] <./executable | entry-name>")
			os.Exit(2)
		}
		if entryName != "" && !validEntryName(entryName) {
			fmt.Fprintf(os.Stderr, "invalid --entry-name %q\n", entryName)
			os.Exit(2)
		}
		err = w.cmdSubmit(target, separate, entryName)
	case "--inline":
		command, separate, entryName := parseSubmitArgs(args)
		if command == "" {
			fmt.Fprintln(os.Stderr, `usage: ges --inline [--use-stdout-stderr] [--entry-name <name>] "<shell command>"`)
			os.Exit(2)
		}
		if entryName != "" && !validEntryName(entryName) {
			fmt.Fprintf(os.Stderr, "invalid --entry-name %q\n", entryName)
			os.Exit(2)
		}
		err = w.cmdInline(command, separate, entryName)
	case "jobs":
		err = w.cmdJobs()
	case "log":
		target, ddName := parseLogArgs(args)
		if target == "" {
			fmt.Fprintln(os.Stderr, "usage: ges log <job-number> [--dd <name>]")
			os.Exit(2)
		}
		err = w.cmdLog(target, ddName)
	case "tail":
		target, ddName, follow, lines := parseTailArgs(args)
		if target == "" {
			fmt.Fprintln(os.Stderr, "usage: ges tail [-f] [-n <lines>] <job-number> [--dd <name>]")
			os.Exit(2)
		}
		err = w.cmdTail(target, ddName, follow, lines)
	case "kill":
		requireArg(args, "kill <job-number>")
		err = w.cmdKill(args[0])
	case "purge":
		requireArg(args, "purge <job-number> | purge --tag <tag>")
		if args[0] == "--tag" {
			requireArg(args[1:], "purge --tag <tag>")
			err = w.cmdPurgeTag(args[1])
		} else {
			err = w.cmdPurge(args[0])
		}
	case "entry":
		err = w.cmdEntry()
	case "-h", "--help", "help":
		fmt.Print(usage)
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n%s", cmd, usage)
		os.Exit(2)
	}

	if err != nil {
		fatal(err)
	}
}

// parseSubmitArgs extracts the submit target, whether stdout/stderr should be
// kept in separate files (--use-stdout-stderr), and an optional entry name
// override (--entry-name <name>). Returns an empty target if none was
// supplied.
func parseSubmitArgs(args []string) (target string, separate bool, entryName string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "--use-stdout-stderr":
			separate = true
		case "--entry-name":
			i++
			if i < len(args) {
				entryName = args[i]
			}
		default:
			if target == "" {
				target = a
			}
		}
	}
	return target, separate, entryName
}

// parseLogArgs extracts the log target (job number) and an optional --dd
// <name> spool file override.
func parseLogArgs(args []string) (target, ddName string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "--dd":
			i++
			if i < len(args) {
				ddName = args[i]
			}
		default:
			if target == "" {
				target = a
			}
		}
	}
	return target, ddName
}

// parseTailArgs extracts the tail target (job number), an optional --dd
// <name> spool file override, whether to follow (-f), and the number of
// lines to show (-n <lines>, default 10).
func parseTailArgs(args []string) (target, ddName string, follow bool, lines int) {
	lines = 10
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "-f", "--follow":
			follow = true
		case "--dd":
			i++
			if i < len(args) {
				ddName = args[i]
			}
		case "-n", "--lines":
			i++
			if i < len(args) {
				if n, err := strconv.Atoi(args[i]); err == nil && n >= 0 {
					lines = n
				}
			}
		default:
			if target == "" {
				target = a
			}
		}
	}
	return target, ddName, follow, lines
}

func requireArg(args []string, hint string) {
	if len(args) < 1 {
		fmt.Fprintf(os.Stderr, "usage: ges %s\n", hint)
		os.Exit(2)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "ges:", err)
	os.Exit(1)
}
