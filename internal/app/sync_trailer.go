package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// EnvAs is the environment variable a writer says who it is in: one word a
// person, a session or a thread chose, which `sync` puts in its commit
// (syncTrailer's as=). An environment variable and not a flag: the name
// belongs to the session that runs furrow, not to one command.
const EnvAs = "FURROW_AS"

// validWriterName reports whether name can stand in the trailer: one word,
// with no whitespace and no control character. furrow reads nothing into the
// name; the one rule keeps it one field of the line.
func validWriterName(name string) bool {
	if name == "" {
		return false
	}
	return !strings.ContainsFunc(name, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
}

// syncTrailer is the attribution line a sync auto-commit appends below its
// subject: `Furrow-sync: host=<h> pid=<n> via=<comm<comm<…> as=<name>
// dir=<board>`. It
// exists because a shared board's sync commits are otherwise indistinguishable
// — author and committer are the same configured identity on every machine, so
// when three identical "sync via furrow" commits appeared that nobody
// remembered running, git could not say which machine, checkout, or launcher
// made them, and a wrong guess ("another operator on this checkout") was
// reported to the user as fact (t-zrjf). host answers the multi-machine
// question; pid separates concurrent executions on one host; via — the
// parent-process chain, child-most first — is what tells an agent-launched
// sync from a human terminal's, the distinction that incident actually needed.
// as is the name the syncing process ran under (EnvAs), present only when one
// is set: several sessions share one checkout, one pid namespace and one
// launcher, and the name is the only field that tells them apart. It names
// who SYNCED — one sync commits every writer's pending shards, so it is not
// the author of each change. dir comes last because a path may contain spaces and every field before it
// stays machine-splittable. Each field is best-effort: one that cannot be read
// is omitted rather than failing or slowing the sync.
func syncTrailer(ctx context.Context, as, dir string) string {
	// Attribution is telemetry: the ps(1) hops behind via= get one second in
	// total and are dropped past it, so a stalled ps can never stall a sync
	// (t-cdx9 — they ran with no ctx and no deadline).
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	parts := make([]string, 0, 4)
	if h, err := os.Hostname(); err == nil && h != "" {
		parts = append(parts, "host="+h)
	}
	parts = append(parts, "pid="+strconv.Itoa(os.Getpid()))
	if chain := parentChain(ctx, 4); len(chain) > 0 {
		parts = append(parts, "via="+strings.Join(chain, "<"))
	}
	if validWriterName(as) {
		parts = append(parts, "as="+as)
	}
	if dir != "" {
		parts = append(parts, "dir="+dir)
	}
	return "Furrow-sync: " + strings.Join(parts, " ")
}

// parentChain walks the process ancestry starting at this process's parent,
// child-most first, capped at max hops — e.g. ["zsh", "node", "launchd"]. One
// comm level is not enough on its own: an agent's shell and a human's are both
// "zsh", and only the level above separates them. Linux reads /proc (file
// reads, no subprocess); elsewhere it asks ps(1) per hop. Any failure ends the
// walk with what was gathered — attribution is telemetry, never a reason a
// sync could fail or stall.
func parentChain(ctx context.Context, max int) []string {
	var chain []string
	pid := os.Getppid()
	for range max {
		if pid <= 1 {
			break
		}
		name, ppid, ok := procInfo(ctx, pid)
		if !ok {
			break
		}
		chain = append(chain, name)
		pid = ppid
	}
	return chain
}

// procInfo resolves one pid to its short command name and parent pid. The name
// is space-normalized (runs of whitespace become one "_"): macOS comms carry
// spaces ("Code Helper (Plu"), and a space inside via= would break the
// trailer's contract that every field before dir splits on spaces.
func procInfo(ctx context.Context, pid int) (name string, ppid int, ok bool) {
	if runtime.GOOS == "linux" {
		if name, ppid, ok = procInfoStat(pid); ok {
			return name, ppid, true
		}
		// /proc can be absent or masked in odd sandboxes — fall through to ps.
	}
	// #nosec G204 -- fixed binary name; the only variable is a pid rendered
	// from an int.
	out, err := exec.CommandContext(ctx, "ps", "-o", "ppid=,ucomm=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return "", 0, false
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 {
		return "", 0, false
	}
	p, err := strconv.Atoi(fields[0])
	if err != nil {
		return "", 0, false
	}
	return normalizeComm(strings.Join(fields[1:], " ")), p, true
}

// normalizeComm collapses runs of whitespace in a command name to one "_" so a
// comm can never split the space-separated trailer fields.
func normalizeComm(s string) string {
	return strings.Join(strings.Fields(s), "_")
}

// procInfoStat parses /proc/<pid>/stat: `pid (comm) state ppid …`. comm may
// itself contain spaces or parens, so the name ends at the LAST ')'.
func procInfoStat(pid int) (name string, ppid int, ok bool) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", 0, false
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	j := strings.IndexByte(s, '(')
	if i < 0 || j < 0 || j >= i {
		return "", 0, false
	}
	fields := strings.Fields(s[i+1:])
	if len(fields) < 2 {
		return "", 0, false
	}
	p, err := strconv.Atoi(fields[1])
	if err != nil {
		return "", 0, false
	}
	return normalizeComm(s[j+1 : i]), p, true
}
