// Package git wraps the git CLI with the small set of queries mori needs.
package git

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// IsRepo returns true if path contains a .git directory (not a worktree .git file).
func IsRepo(path string) bool {
	info, err := os.Stat(filepath.Join(path, ".git"))
	if err != nil {
		return false
	}
	return info.IsDir()
}

// FindMainRepo returns the main repository root for any path inside a repo or worktree.
func FindMainRepo(path string) (string, error) {
	out, err := exec.Command("git", "-C", path, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return "", fmt.Errorf("not a git repository: %w", err)
	}
	// --git-common-dir returns the .git directory; the repo root is its parent.
	return filepath.Dir(strings.TrimSpace(string(out))), nil
}

var (
	defaultBranchMu    sync.RWMutex
	defaultBranchCache = make(map[string]string)
)

// DefaultBranch returns the repository's default branch name (e.g. "main" or
// "master") by checking origin/HEAD, then probing for common branch names.
// Results are cached per repo path for the lifetime of the process.
func DefaultBranch(repo string) string {
	defaultBranchMu.RLock()
	cached, ok := defaultBranchCache[repo]
	defaultBranchMu.RUnlock()
	if ok {
		return cached
	}

	branch := defaultBranchUncached(repo)

	defaultBranchMu.Lock()
	defaultBranchCache[repo] = branch
	defaultBranchMu.Unlock()
	return branch
}

func defaultBranchUncached(repo string) string {
	out, err := exec.Command("git", "-C", repo, "symbolic-ref", "refs/remotes/origin/HEAD").Output()
	if err == nil {
		parts := strings.Split(strings.TrimSpace(string(out)), "/")
		if len(parts) > 0 {
			return parts[len(parts)-1]
		}
	}
	for _, name := range []string{"main", "master"} {
		if exec.Command("git", "-C", repo, "rev-parse", "--verify", "--quiet", name).Run() == nil {
			return name
		}
	}
	return "main"
}

// WorktreeRoot returns the root of the working tree containing path, or "".
// Which worktree you are standing in is a fact about the directory, not the
// branch: a detached worktree has no branch to compare, and two worktrees can
// briefly share a name during a rename.
func WorktreeRoot(path string) string {
	out, err := exec.Command("git", "-C", path, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return ""
	}
	root := strings.TrimSpace(string(out))
	// git reports resolved paths, so resolve ours before anything compares them.
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		return resolved
	}
	return root
}

// CurrentBranch returns the branch name for the working directory.
func CurrentBranch() string {
	out, err := exec.Command("git", "branch", "--show-current").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// WorktreeList returns the raw porcelain output of git worktree list.
func WorktreeList(repo string) (string, error) {
	out, err := exec.Command("git", "-C", repo, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// HasCommits returns true if the repo has at least one commit.
func HasCommits(repo string) (bool, error) {
	out, err := exec.Command("git", "-C", repo, "rev-list", "--count", "HEAD").Output()
	if err != nil {
		return false, nil
	}
	return strings.TrimSpace(string(out)) != "0", nil
}

// AddWorktree creates a new worktree at dir on a new branch based on baseBranch.
func AddWorktree(repo, dir, branch, baseBranch string) error {
	cmd := exec.Command("git", "-C", repo, "worktree", "add", dir, "-b", branch, baseBranch)
	if out, err := cmd.CombinedOutput(); err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("%s", msg)
		}
		return err
	}
	return nil
}

// AttachWorktree creates a worktree at dir checking out a branch that already
// exists. `git worktree remove` deletes the directory but leaves the branch
// alone, so this is what puts a removed worktree back.
func AttachWorktree(repo, dir, branch string) error {
	cmd := exec.Command("git", "-C", repo, "worktree", "add", dir, branch)
	if out, err := cmd.CombinedOutput(); err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("%s", msg)
		}
		return err
	}
	return nil
}

// RemoveWorktree removes a git worktree. If force is true, --force is passed.
func RemoveWorktree(path string, force bool) error {
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, path)
	if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("%s", msg)
		}
		return err
	}
	return nil
}

// DirtyCount returns the number of files with uncommitted changes (staged,
// unstaged, or untracked) in the worktree at path.
func DirtyCount(path string) int {
	// --no-optional-locks: mori polls this in the background, and a status
	// that refreshes the index takes index.lock — which is how a `git commit`
	// typed in that worktree at the same moment fails.
	out, err := exec.Command("git", "--no-optional-locks", "-C", path, "status", "--porcelain").Output()
	if err != nil {
		return 0
	}
	trimmed := strings.TrimRight(string(out), "\n")
	if trimmed == "" {
		return 0
	}
	return strings.Count(trimmed, "\n") + 1
}

// LastCommit returns the timestamp and subject of HEAD in the worktree at
// path. The zero time and an empty subject are returned when there is no
// commit or git fails. Both come out of one `git log`: the subject is the
// only thing that tells two week-old branches apart at a glance, and it is
// not worth a second process per worktree to fetch.
func LastCommit(path string) (time.Time, string) {
	// A unit separator, not a space: a subject may hold anything a person typed.
	out, err := exec.Command("git", "-C", path, "log", "-1", "--format=%ct%x1f%s").Output()
	if err != nil {
		return time.Time{}, ""
	}
	fields := strings.SplitN(strings.TrimRight(string(out), "\n"), "\x1f", 2)
	if len(fields) != 2 {
		return time.Time{}, ""
	}
	secs, err := strconv.ParseInt(strings.TrimSpace(fields[0]), 10, 64)
	if err != nil {
		return time.Time{}, fields[1]
	}
	return time.Unix(secs, 0), fields[1]
}

// CommitStamp is the timestamp and subject of one commit.
type CommitStamp struct {
	When    time.Time
	Subject string
}

// CommitStamps returns the timestamp and subject of each of shas, keyed by the
// full sha, from a single `git log`. Worktrees are listed by the dozen and
// most of them sit on a commit another one shares; one process for all of them
// is what keeps a long list from costing a process per row.
func CommitStamps(repo string, shas []string) (map[string]CommitStamp, error) {
	cmd := exec.Command("git", "-C", repo, "log", "--no-walk=unsorted", "--stdin",
		"--format=%H%x1f%ct%x1f%s")
	cmd.Stdin = strings.NewReader(strings.Join(shas, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	stamps := make(map[string]CommitStamp, len(shas))
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		fields := strings.SplitN(line, "\x1f", 3)
		if len(fields) != 3 {
			continue
		}
		st := CommitStamp{Subject: fields[2]}
		if secs, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
			st.When = time.Unix(secs, 0)
		}
		stamps[fields[0]] = st
	}
	return stamps, nil
}

// BranchesAheadBehind counts, for every local branch, the commits it is ahead
// of and behind base — keyed by branch name, from a single `for-each-ref`.
// It needs git 2.41 for %(ahead-behind); older gits return an error, and the
// caller falls back to asking per worktree.
func BranchesAheadBehind(repo, base string) (map[string][2]int, error) {
	out, err := exec.Command("git", "-C", repo, "for-each-ref",
		"--format=%(refname)%1f%(ahead-behind:"+base+")", "refs/heads/").Output()
	if err != nil {
		return nil, err
	}
	counts := make(map[string][2]int)
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		ref, ab, ok := strings.Cut(line, "\x1f")
		if !ok {
			continue
		}
		fields := strings.Fields(ab)
		if len(fields) != 2 {
			continue
		}
		ahead, err1 := strconv.Atoi(fields[0])
		behind, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil {
			continue
		}
		counts[strings.TrimPrefix(ref, "refs/heads/")] = [2]int{ahead, behind}
	}
	return counts, nil
}

// AheadBehind counts commits the worktree's HEAD is ahead of and behind the
// repository's default branch. Both are 0 when the branch is the default one,
// has no merge base, or git fails.
func AheadBehind(path, base string) (ahead, behind int) {
	out, err := exec.Command("git", "-C", path, "rev-list", "--left-right", "--count", base+"...HEAD").Output()
	if err != nil {
		return 0, 0
	}
	fields := strings.Fields(strings.TrimSpace(string(out)))
	if len(fields) != 2 {
		return 0, 0
	}
	behind, _ = strconv.Atoi(fields[0])
	ahead, _ = strconv.Atoi(fields[1])
	return ahead, behind
}

// Created returns when the linked worktree at path was created, read from the
// mtime of its `.git` file. Git writes that file once, at `git worktree add`,
// and never touches it again, so it dates the worktree itself rather than the
// commit it happens to point at. The zero time is returned for the main
// working tree — where `.git` is a directory whose mtime moves with every
// git operation — and when the file cannot be read.
func Created(path string) time.Time {
	info, err := os.Stat(filepath.Join(path, ".git"))
	if err != nil || info.IsDir() {
		return time.Time{}
	}
	return info.ModTime()
}

// Commit is one entry of a worktree's history.
type Commit struct {
	SHA     string
	Subject string
	When    time.Time
}

// RecentCommits returns the newest n commits reachable from HEAD in the
// worktree at path. A repository with no commits yields no commits and no
// error — an empty history is a state to display, not a failure.
func RecentCommits(path string, n int) ([]Commit, error) {
	// Unit separators, not spaces: a subject may hold anything a person typed.
	out, err := exec.Command("git", "-C", path, "log", "-n", strconv.Itoa(n),
		"--format=%h%x1f%s%x1f%ct").Output()
	if err != nil {
		if ok, _ := HasCommits(path); !ok {
			return nil, nil
		}
		return nil, fmt.Errorf("reading history: %w", err)
	}

	var commits []Commit
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		fields := strings.Split(line, "\x1f")
		if len(fields) != 3 {
			continue
		}
		c := Commit{SHA: fields[0], Subject: fields[1]}
		if secs, err := strconv.ParseInt(fields[2], 10, 64); err == nil {
			c.When = time.Unix(secs, 0)
		}
		commits = append(commits, c)
	}
	return commits, nil
}

// FileChange is one uncommitted file in a worktree: lines added and deleted
// against HEAD, or Untracked for a file git has never seen. Binary files
// report no line counts.
type FileChange struct {
	Path      string
	Added     int
	Deleted   int
	Binary    bool
	Untracked bool
}

// Changes lists the uncommitted files of the worktree at path, tracked ones
// first with their line counts against HEAD, then the untracked ones. Two
// processes — `git diff --numstat` cannot see untracked files — run side by
// side. A repository with no commits has no HEAD to diff against, so it
// reports its untracked files alone.
func Changes(path string) ([]FileChange, error) {
	var (
		tracked, untracked       []byte
		trackedErr, untrackedErr error
		wg                       sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		// --no-renames keeps one path per line; -z would too, but a rename
		// is two files changed as far as anyone deciding to delete is concerned.
		tracked, trackedErr = exec.Command("git", "--no-optional-locks", "-C", path,
			"diff", "--numstat", "--no-renames", "HEAD").Output()
	}()
	go func() {
		defer wg.Done()
		untracked, untrackedErr = exec.Command("git", "--no-optional-locks", "-C", path,
			"ls-files", "--others", "--exclude-standard").Output()
	}()
	wg.Wait()
	if untrackedErr != nil {
		return nil, fmt.Errorf("reading changes: %w", untrackedErr)
	}

	var changes []FileChange
	if trackedErr == nil {
		changes = parseNumstat(string(tracked))
	} else if ok, _ := HasCommits(path); ok {
		return nil, fmt.Errorf("reading changes: %w", trackedErr)
	}
	for _, line := range strings.Split(strings.TrimRight(string(untracked), "\n"), "\n") {
		if line != "" {
			changes = append(changes, FileChange{Path: line, Untracked: true})
		}
	}
	return changes, nil
}

// parseNumstat reads `git diff --numstat` lines: added, deleted, path, tab
// separated, with "-" for both counts on a binary file.
func parseNumstat(out string) []FileChange {
	var changes []FileChange
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) != 3 {
			continue
		}
		fc := FileChange{Path: fields[2]}
		if fields[0] == "-" && fields[1] == "-" {
			fc.Binary = true
		} else {
			fc.Added, _ = strconv.Atoi(fields[0])
			fc.Deleted, _ = strconv.Atoi(fields[1])
		}
		changes = append(changes, fc)
	}
	return changes
}

// CommitsPerDay counts the commits on the repository's local branches for
// each of the last days days, oldest first, today last. One `git log` for
// all of them: it feeds a sparkline, not a report.
func CommitsPerDay(repo string, days int, now time.Time) ([]int, error) {
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).
		AddDate(0, 0, -(days - 1))
	out, err := exec.Command("git", "-C", repo, "log", "--branches",
		"--since="+strconv.FormatInt(start.Unix(), 10), "--format=%ct").Output()
	if err != nil {
		return nil, err
	}
	return bucketDays(string(out), start, days), nil
}

// bucketDays sorts unix timestamps, one per line, into days from start.
func bucketDays(out string, start time.Time, days int) []int {
	counts := make([]int, days)
	for _, line := range strings.Fields(out) {
		secs, err := strconv.ParseInt(line, 10, 64)
		if err != nil {
			continue
		}
		t := time.Unix(secs, 0).In(start.Location())
		if t.Before(start) {
			continue
		}
		// Calendar days, not 24-hour spans, so a commit at 23:59 is
		// yesterday's even an hour after midnight.
		day := int(time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()).Sub(start).Hours()+12) / 24
		if day >= 0 && day < days {
			counts[day]++
		}
	}
	return counts
}

// Branches lists the repository's local branches and remote-tracking ones
// (as "origin/name"), most recently committed first, from one for-each-ref.
// The remotes' symbolic HEADs are left out: they name a branch, not one.
func Branches(repo string) (local, remote []string, err error) {
	out, err := exec.Command("git", "-C", repo, "for-each-ref", "--sort=-committerdate",
		"--format=%(refname)%1f%(symref)", "refs/heads", "refs/remotes").Output()
	if err != nil {
		return nil, nil, err
	}
	local, remote = parseBranches(string(out))
	return local, remote, nil
}

func parseBranches(out string) (local, remote []string) {
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		ref, symref, _ := strings.Cut(line, "\x1f")
		switch {
		case symref != "":
		case strings.HasPrefix(ref, "refs/heads/"):
			local = append(local, strings.TrimPrefix(ref, "refs/heads/"))
		case strings.HasPrefix(ref, "refs/remotes/"):
			remote = append(remote, strings.TrimPrefix(ref, "refs/remotes/"))
		}
	}
	return local, remote
}

// TrackWorktree creates a worktree at dir on a new local branch that tracks
// the remote-tracking branch remoteRef — how a branch someone else pushed
// becomes one you can work on.
func TrackWorktree(repo, dir, branch, remoteRef string) error {
	cmd := exec.Command("git", "-C", repo, "worktree", "add", "--track", "-b", branch, dir, remoteRef)
	if out, err := cmd.CombinedOutput(); err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("%s", msg)
		}
		return err
	}
	return nil
}
