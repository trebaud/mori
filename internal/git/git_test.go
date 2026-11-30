package git

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestParseNumstat(t *testing.T) {
	got := parseNumstat("24\t6\tinternal/tui/utils.go\n-\t-\tlogo.png\n0\t2\tREADME.md\n")
	want := []FileChange{
		{Path: "internal/tui/utils.go", Added: 24, Deleted: 6},
		{Path: "logo.png", Binary: true},
		{Path: "README.md", Deleted: 2},
	}
	if len(got) != len(want) {
		t.Fatalf("parsed %d changes, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
	if parseNumstat("") != nil {
		t.Error("empty output parsed into changes")
	}
}

func TestBucketDays(t *testing.T) {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	stamp := func(day, hour int) string {
		return strconv.FormatInt(start.AddDate(0, 0, day).Add(time.Duration(hour)*time.Hour).Unix(), 10)
	}
	out := strings.Join([]string{stamp(0, 1), stamp(0, 23), stamp(2, 12), stamp(-1, 5), stamp(3, 0)}, "\n")
	got := bucketDays(out, start, 3)
	if want := []int{2, 0, 1}; !slices.Equal(got, want) {
		t.Errorf("bucketed %v, want %v", got, want)
	}
}

func TestParseBranches(t *testing.T) {
	out := "refs/heads/main\x1f\nrefs/heads/feat/x\x1f\n" +
		"refs/remotes/origin/HEAD\x1frefs/remotes/origin/main\nrefs/remotes/origin/fix-y\x1f\n"
	local, remote := parseBranches(out)
	if want := []string{"main", "feat/x"}; !slices.Equal(local, want) {
		t.Errorf("local %v, want %v", local, want)
	}
	if want := []string{"origin/fix-y"}; !slices.Equal(remote, want) {
		t.Errorf("remote %v, want %v", remote, want)
	}
}
