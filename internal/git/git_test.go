package git

import "testing"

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
