package internal

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const porcelain = `worktree /home/t/repo
HEAD 1111111111111111111111111111111111111111
branch refs/heads/main

worktree /home/t/.mori/worktrees/repo/feat-parser
HEAD 2222222222222222222222222222222222222222
branch refs/heads/feat/parser

worktree /home/t/.mori/worktrees/repo/spike
HEAD 3333333333333333333333333333333333333333
detached

worktree /home/t/bare
bare
`

func TestParseList(t *testing.T) {
	wts := parseList(porcelain)
	if len(wts) != 3 {
		t.Fatalf("got %d worktrees, want 3 (bare entries are skipped)", len(wts))
	}

	if wts[0].Branch != "main" || wts[0].Head != "1111111" {
		t.Errorf("main: got branch=%q head=%q", wts[0].Branch, wts[0].Head)
	}
	// Branch names with slashes must survive the refs/heads/ prefix strip.
	if wts[1].Branch != "feat/parser" {
		t.Errorf("got branch %q, want feat/parser", wts[1].Branch)
	}
	if !wts[2].Detached || wts[2].Branch != "" {
		t.Errorf("detached: got detached=%v branch=%q", wts[2].Detached, wts[2].Branch)
	}
}

func TestLabel(t *testing.T) {
	cases := []struct {
		wt   Worktree
		want string
	}{
		{Worktree{Branch: "feat/parser"}, "feat/parser"},
		{Worktree{Head: "abc1234", Detached: true}, "(detached abc1234)"},
		{Worktree{}, "(detached)"},
	}
	for _, c := range cases {
		if got := c.wt.Label(); got != c.want {
			t.Errorf("Label() = %q, want %q", got, c.want)
		}
	}
}

func TestDisplayPath(t *testing.T) {
	const main, home = "/home/t/repo", "/home/t"
	cases := []struct{ path, want string }{
		{"/home/t/repo", "~/repo"},
		{"/home/t/.mori/worktrees/repo/feat", "~/.mori/worktrees/repo/feat"},
		// Worktrees created before they moved out of the repo read better
		// relative to it.
		{"/home/t/repo/.claude/worktrees/legacy", ".claude/worktrees/legacy"},
		{"/srv/wt", "/srv/wt"},
		// A sibling whose name merely starts with home's is not under it.
		{"/home/tomato/wt", "/home/tomato/wt"},
	}
	for _, c := range cases {
		if got := displayPath(c.path, main, home); got != c.want {
			t.Errorf("displayPath(%q) = %q, want %q", c.path, got, c.want)
		}
	}
}

func TestSortIndices(t *testing.T) {
	now := time.Now()
	wts := []Worktree{
		{Branch: "zeta", Created: now.Add(-time.Minute)},
		{Branch: "main", IsMain: true, LastCommit: now},
		{Branch: "alpha", Created: now.Add(-24 * time.Hour)},
		{Branch: "beta", Created: now.Add(-time.Hour)},
	}

	order := func(mode SortMode) []string {
		idx := []int{0, 1, 2, 3}
		SortIndices(wts, idx, mode)
		out := make([]string, len(idx))
		for i, j := range idx {
			out[i] = wts[j].Branch
		}
		return out
	}

	// The main worktree leads in every mode, whatever its own dates say.
	cases := []struct {
		mode SortMode
		want []string
	}{
		{SortCreated, []string{"main", "zeta", "beta", "alpha"}},
		{SortName, []string{"main", "alpha", "beta", "zeta"}},
	}
	for _, c := range cases {
		got := order(c.mode)
		for i := range c.want {
			if got[i] != c.want[i] {
				t.Errorf("sort %s: got %v, want %v", c.mode, got, c.want)
				break
			}
		}
	}
}

func TestSortModeNextCycles(t *testing.T) {
	if m := SortCreated.Next().Next(); m != SortCreated {
		t.Errorf("Next() did not cycle back to created after 2 steps, got %v", m)
	}
}

func TestAgePrefersCreationTime(t *testing.T) {
	now := time.Now()
	created := Worktree{LastCommit: now.Add(-9 * time.Hour), Created: now.Add(-time.Minute)}
	if got := created.Age(); !got.Equal(created.Created) {
		t.Errorf("Age() = %v, want the creation time %v", got, created.Created)
	}
	// The main working tree has no creation time; it falls back to HEAD.
	main := Worktree{LastCommit: now.Add(-9 * time.Hour)}
	if got := main.Age(); !got.Equal(main.LastCommit) {
		t.Errorf("Age() = %v, want the HEAD timestamp %v", got, main.LastCommit)
	}
}

func TestMergedAndLastActive(t *testing.T) {
	for _, tc := range []struct {
		wt   Worktree
		want bool
	}{
		{Worktree{Branch: "done", Behind: 4}, true},
		{Worktree{Branch: "wip", Ahead: 1, Behind: 4}, false},
		{Worktree{Branch: "fresh"}, false},
		{Worktree{Branch: "main", IsMain: true, Behind: 4}, false},
		{Worktree{Behind: 4}, false},
	} {
		if got := tc.wt.Merged(); got != tc.want {
			t.Errorf("%+v: Merged() = %v, want %v", tc.wt, got, tc.want)
		}
	}

	old, recent := time.Now().Add(-30*24*time.Hour), time.Now().Add(-time.Hour)
	if got := (Worktree{Created: recent, LastCommit: old}).LastActive(); !got.Equal(recent) {
		t.Errorf("a fresh worktree off an old commit was dated %v", got)
	}
	if got := (Worktree{Created: old, LastCommit: recent}).LastActive(); !got.Equal(recent) {
		t.Errorf("a recent commit in an old worktree was dated %v", got)
	}
}

// An existing local branch is checked out as it is; a remote one becomes a
// local branch that tracks it.
func TestCheckoutWorktree(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	upstream := t.TempDir()
	run(upstream, "init", "-q", "-b", "main")
	run(upstream, "commit", "-q", "--allow-empty", "-m", "root")
	run(upstream, "branch", "pushed")

	repo, _ := filepath.EvalSymlinks(t.TempDir())
	run(repo, "clone", "-q", upstream, ".")
	run(repo, "branch", "parked")

	local, err := CheckoutWorktree(repo, "parked", "", nil)
	if err != nil {
		t.Fatalf("checking out a local branch: %v", err)
	}
	if got := run(local.Dir, "branch", "--show-current"); got != "parked" {
		t.Errorf("the local checkout is on %q", got)
	}

	tracked, err := CheckoutWorktree(repo, "pushed", "origin/pushed", nil)
	if err != nil {
		t.Fatalf("tracking a remote branch: %v", err)
	}
	if got := run(tracked.Dir, "rev-parse", "--abbrev-ref", "@{upstream}"); got != "origin/pushed" {
		t.Errorf("the tracking checkout follows %q", got)
	}
}
