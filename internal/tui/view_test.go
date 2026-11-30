package tui

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/trebaud/mori/v2/internal"
	"github.com/trebaud/mori/v2/internal/git"
)

func testWorktrees(n int) []internal.Worktree {
	wts := make([]internal.Worktree, 0, n)
	for i := 1; i <= n; i++ {
		wts = append(wts, internal.Worktree{
			Path:        "/home/t/.mori/worktrees/repo/wt",
			Branch:      "feat/" + strings.Repeat("x", i),
			DisplayPath: "~/.mori/worktrees/repo/wt",
			Head:        "bbbbbbb",
			Subject:     "teach the parser about " + strings.Repeat("nested ", i) + "groups",
			Dirty:       i,
			Ahead:       i,
			LastCommit:  time.Now().Add(-time.Duration(i) * time.Minute),
		})
	}
	return wts
}

func newTestModel(t *testing.T, n, width, height int) model {
	t.Helper()
	ApplyTheme(true)
	m := newModel(testWorktrees(n), "~/repo", "main")
	m.archived = map[string]bool{}
	m.width, m.height = width, height
	m.applyFilter()
	return m
}

// Every worktree is exactly one line, selected or not. A selected row that
// grew a second line pushed everything under it down and back on every
// keypress, and the list rippled as the cursor moved.
func TestRenderRowIsAlwaysOneLine(t *testing.T) {
	m := newTestModel(t, 4, 80, 30)
	cols := m.rowColumns(80)
	for i := range m.filtered {
		if row := m.renderRow(i, 80, cols); strings.Contains(row, "\n") {
			t.Errorf("row %d is more than one line: %q", i, plain(row))
		}
	}
}

// No row spells its path out; the caret alone says which one is selected.
func TestRowsCarryNoPath(t *testing.T) {
	m := newTestModel(t, 4, 80, 30)
	m.cursor = 2
	cols := m.rowColumns(80)

	selected := plain(m.renderRow(2, 80, cols))
	if !strings.HasPrefix(selected, cursorGlyph) {
		t.Errorf("selected row does not start with the cursor: %q", selected)
	}
	for _, i := range []int{0, 2} {
		row := plain(m.renderRow(i, 80, cols))
		if want := m.worktrees[m.filtered[i]].DisplayPath; strings.Contains(row, want) {
			t.Errorf("row %d spelled out its path: %q", i, row)
		}
	}
	if strings.Contains(plain(m.renderRow(0, 80, cols)), cursorGlyph) {
		t.Errorf("unselected row drew a cursor")
	}
}

// The path moved out of the list, but it did not leave: the one-column layout
// keeps it at a fixed row of its own.
func TestSelectedPathSitsBelowTheList(t *testing.T) {
	m := newTestModel(t, 4, 80, 30)
	m.cursor = 2

	line := plain(m.renderSelectedPath(80))
	if want := m.worktrees[m.filtered[2]].DisplayPath; !strings.Contains(line, want) {
		t.Errorf("the path line is missing %q: %q", want, line)
	}
}

// The list viewport must never change height, or the footer would jump as
// worktrees are created, filtered, or removed.
func TestRenderCardsFillsListHeight(t *testing.T) {
	for _, n := range []int{0, 1, 4, 40} {
		for _, height := range []int{14, 24, 25, 50} {
			m := newTestModel(t, n, 80, height)
			if got := len(m.renderRows(80)); got != m.listHeight() {
				t.Errorf("n=%d height=%d: got %d rows, want %d", n, height, got, m.listHeight())
			}
		}
	}
}

func TestRenderCardsShowsScrollHint(t *testing.T) {
	m := newTestModel(t, 40, 80, 24)
	out := strings.Join(m.renderRows(80), "\n")
	if !strings.Contains(out, "below") {
		t.Errorf("expected a scroll hint when worktrees overflow the viewport:\n%s", out)
	}

	m.cursor = len(m.filtered) - 1
	m.adjustScroll()
	out = strings.Join(m.renderRows(80), "\n")
	if !strings.Contains(out, "above") {
		t.Errorf("expected an above hint once scrolled to the end:\n%s", out)
	}
}

// Every line of the list is padded to exactly the terminal width, so the
// columns line up down the list whatever each row is carrying.
func TestRenderRowsShareWidth(t *testing.T) {
	for _, width := range []int{44, 60, 80, 120} {
		m := newTestModel(t, 4, width, 30)
		cols := m.rowColumns(width)
		for i := range m.filtered {
			if got := lipgloss.Width(m.renderRow(i, width, cols)); got != width {
				t.Errorf("width=%d row=%d: %d columns, want %d", width, i, got, width)
			}
		}
	}
}

// A narrow terminal drops columns from the right rather than squeezing the
// branch name away.
func TestNarrowRowsShedColumns(t *testing.T) {
	wide := newTestModel(t, 4, 120, 30).rowColumns(120)
	if wide.subject == 0 || wide.sync == 0 || wide.age == 0 {
		t.Fatalf("a wide terminal should keep every column: %+v", wide)
	}
	narrow := newTestModel(t, 4, minViewWidth, 30).rowColumns(minViewWidth)
	if narrow.branch < minBranchWidth && narrow.subject != 0 {
		t.Errorf("narrow terminal kept the subject while starving the branch: %+v", narrow)
	}
}

// The column labels only earn their row if they sit exactly over the values
// they name, at every width and whichever columns the width has shed.
func TestColumnHeaderAlignsWithRows(t *testing.T) {
	for _, width := range []int{44, 60, 80, 120} {
		m := newTestModel(t, 3, width, 30)
		c := m.rowColumns(width)
		header := plain(m.renderColumnHeader(c))
		row := plain(m.renderRow(0, width, c))
		wt := m.worktrees[m.filtered[0]]

		// col is where sub starts, in display columns rather than bytes.
		col := func(t *testing.T, s, sub string) int {
			t.Helper()
			i := strings.Index(s, sub)
			if i < 0 {
				t.Fatalf("width=%d: %q is missing from %q", width, sub, s)
			}
			return lipgloss.Width(s[:i])
		}

		if strings.Contains(header, "…") {
			t.Errorf("width=%d: a column label was truncated: %q", width, header)
		}
		// branch and the subject are left-aligned: their left edges line up.
		if got, want := col(t, header, labelBranch), col(t, row, m.rowLabel(wt)); got != want {
			t.Errorf("width=%d: branch label at column %d, value at %d", width, got, want)
		}
		if c.subject > 0 {
			head := truncate(wt.Subject, c.subject)
			head = strings.TrimSuffix(head, "…")
			if got, want := col(t, header, labelSubject), col(t, row, head); got != want {
				t.Errorf("width=%d: subject label at column %d, value at %d", width, got, want)
			}
		}
		// changes is right-aligned: the right edges line up instead.
		changes := gitStateText(wt)
		got := col(t, header, labelChanges) + lipgloss.Width(labelChanges)
		want := col(t, row, changes) + lipgloss.Width(changes)
		if got != want {
			t.Errorf("width=%d: changes label ends at column %d, value at %d", width, got, want)
		}
	}
}

func TestViewNeverExceedsTerminalWidth(t *testing.T) {
	modes := map[string]inputMode{
		"normal": modeNormal,
		"search": modeSearch,
		"create": modeCreate,
		"delete": modeConfirmDelete,
		"detail": modeDetail,
	}
	for name, mode := range modes {
		// n=0 covers the empty state, which centers itself rather than
		// following the columns.
		for _, n := range []int{0, 6} {
			for _, width := range []int{50, 80, 120} {
				m := newTestModel(t, n, width, 24)
				m.mode = mode
				m.detailCommits = testCommits(6)
				m.textInput.Placeholder = "filter by branch or path…"
				m.syncInputWidth()
				for _, line := range strings.Split(m.View().Content, "\n") {
					if w := lipgloss.Width(line); w > width {
						t.Errorf("%s n=%d width=%d: line of %d columns: %q", name, n, width, w, line)
					}
				}
			}
		}
	}
}

// An over-wide input row pushed the card's right border out of alignment.
func TestOverlayCardRowsShareWidth(t *testing.T) {
	for _, width := range []int{50, 80, 120} {
		m := newTestModel(t, 3, width, 24)
		m.mode = modeCreate
		m.textInput.Placeholder = "branch name"
		m.syncInputWidth()

		m.detailCommits = testCommits(6)
		cards := map[string]string{
			"create": m.renderCreateCard(width),
			"delete": m.renderDeleteCard(width),
			"detail": m.renderDetailCard(width),
		}
		for name, card := range cards {
			rows := strings.Split(card, "\n")
			want := lipgloss.Width(rows[0])
			for i, row := range rows {
				if got := lipgloss.Width(row); got != want {
					t.Errorf("%s width=%d: row %d is %d columns, want %d:\n%s",
						name, width, i, got, want, plain(card))
					break
				}
			}
		}
	}
}

func testCommits(n int) []git.Commit {
	cs := make([]git.Commit, 0, n)
	for i := 1; i <= n; i++ {
		cs = append(cs, git.Commit{
			// Ten columns, not seven: git abbreviates a sha to whatever is
			// unambiguous in the repository, and a big one runs long.
			SHA:     fmt.Sprintf("%010d", i),
			Subject: "commit subject " + strings.Repeat("long ", i),
			When:    time.Now().Add(-time.Duration(i) * time.Hour),
		})
	}
	return cs
}

// The detail pane floats over the list, so it has to fit the terminal it
// floats in — otherwise the compositor clips its bottom border away.
func TestDetailCardFitsTerminalHeight(t *testing.T) {
	for _, height := range []int{minViewHeight, 16, 20, 24, 40, 60} {
		m := newTestModel(t, 6, 80, height)
		m.mode = modeDetail
		m.detailCommits = testCommits(detailCommitLimit)
		card := m.renderDetailCard(80)
		if got := lipgloss.Height(card); got > height {
			t.Errorf("height=%d: card is %d rows:\n%s", height, got, plain(card))
		}
	}
}

// The pane exists to spell out what the row only had glyphs for: the full
// path, the git state in words, and the commits behind the branch.
func TestDetailCardShowsStateAndHistory(t *testing.T) {
	m := newTestModel(t, 6, 80, 40)
	m.mode = modeDetail
	m.cursor = 2
	m.detailCommits = testCommits(3)
	wt := m.worktrees[m.filtered[2]]

	out := plain(m.renderDetailCard(80))
	for _, want := range []string{
		wt.Label(), wt.DisplayPath, wt.Head,
		"uncommitted", "main ─┬─", "3 ahead", "history", "0000000001",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("detail pane is missing %q:\n%s", want, out)
		}
	}
}

// A worktree whose history has not arrived yet, or has none, still renders a
// well-formed card rather than a heading over nothing.
func TestDetailCardWithoutHistory(t *testing.T) {
	for name, setup := range map[string]func(*model){
		"loading": func(m *model) { m.detailLoading = true },
		"empty":   func(m *model) {},
		"error":   func(m *model) { m.detailErr = errors.New("reading history: exit 128") },
	} {
		m := newTestModel(t, 3, 80, 24)
		m.mode = modeDetail
		setup(&m)
		rows := strings.Split(m.renderDetailCard(80), "\n")
		want := lipgloss.Width(rows[0])
		for i, row := range rows {
			if got := lipgloss.Width(row); got != want {
				t.Fatalf("%s: row %d is %d columns, want %d", name, i, got, want)
			}
		}
		for _, row := range rows {
			if strings.TrimSpace(plain(row)) == "history" {
				t.Errorf("%s: drew a history heading with no commits", name)
			}
		}
	}
}

// The history block measures its own sha and age columns. renderFrame clips
// an overlong line, so a subject sized against a guessed prefix would still
// look square — it would just lose its last words for no reason. Check the
// lines before the frame ever sees them.
func TestDetailHistoryLinesFitInnerWidth(t *testing.T) {
	const innerW = 60
	m := newTestModel(t, 3, 80, 40)
	m.detailCommits = testCommits(4)
	// Subjects longer than the pane can hold: a column sized too wide only
	// shows up once the text is long enough to reach the border.
	for i := range m.detailCommits {
		m.detailCommits[i].Subject = "commit subject " + strings.Repeat("long ", 20)
	}
	// A short sha among long ones: the column is as wide as the widest, and
	// the narrow one is padded up to it rather than shifting its subject left.
	m.detailCommits[2].SHA = "abc1234"

	// Every pane line opens with a one-column left margin, which sits outside
	// the innerW its content is sized against.
	const budget = innerW + 1

	var subjectCol = -1
	for _, ln := range m.detailHistoryLines(innerW) {
		if got := lipgloss.Width(ln.text); got > budget {
			t.Errorf("history line is %d columns, want at most %d:\n%s", got, budget, plain(ln.text))
		}
		if at := strings.Index(plain(ln.text), "commit subject"); at >= 0 {
			if subjectCol >= 0 && at != subjectCol {
				t.Errorf("subject starts at column %d, want %d:\n%s", at, subjectCol, plain(ln.text))
			}
			subjectCol = at
		}
	}
	if subjectCol < 0 {
		t.Fatal("no commit subjects rendered")
	}
}

func TestTruncate(t *testing.T) {
	cases := []struct {
		in   string
		w    int
		want string
	}{
		{"feat/parser", 20, "feat/parser"},
		{"feat/parser", 11, "feat/parser"},
		{"feat/parser", 6, "feat/…"},
		{"héllo", 3, "hé…"},
		{"anything", 0, ""},
	}
	for _, c := range cases {
		if got := truncate(c.in, c.w); got != c.want {
			t.Errorf("truncate(%q, %d) = %q, want %q", c.in, c.w, got, c.want)
		}
	}
}

var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// plain strips styling. bubbles renders the placeholder's first character
// separately as the virtual cursor, so the text is only contiguous once the
// escape sequences between spans are gone.
func plain(s string) string { return ansiPattern.ReplaceAllString(s, "") }

// bubbles copies the placeholder into a buffer of Width+1 runes, so an input
// left at width 0 renders exactly one character of it ("b" for "branch name").
func TestPromptPlaceholdersRenderInFull(t *testing.T) {
	for _, width := range []int{50, 80, 120} {
		create := newTestModel(t, 3, width, 24)
		create.mode = modeCreate
		create.textInput.Placeholder = "branch name"
		create.syncInputWidth()
		if got := plain(create.renderCreateCard(width)); !strings.Contains(got, "branch name") {
			t.Errorf("width=%d: create card lost its placeholder:\n%s", width, got)
		}

		search := newTestModel(t, 3, width, 24)
		search.mode = modeSearch
		search.textInput.Placeholder = "filter by branch or path…"
		search.syncInputWidth()
		if got := plain(search.renderStatusLine()); !strings.Contains(got, "filter by branch or path…") {
			t.Errorf("width=%d: search line lost its placeholder: %q", width, got)
		}
	}
}

// A terminal wide enough gets two columns. Nothing may run past the content
// width, and the pane's right border must land on the same column as the last
// character of the top bar — the layout has one right edge, not two.
func TestSplitLayoutColumnsLineUp(t *testing.T) {
	for _, width := range []int{splitMinWidth, 140, 160, 240} {
		m := newTestModel(t, 4, width, 30)
		if !m.splitView() {
			t.Fatalf("width=%d did not split", width)
		}
		edge := m.listWidth() + paneGap + m.paneWidth()
		if edge != m.contentWidth()-1 {
			t.Errorf("width=%d: the two columns span %d of %d", width, edge, m.contentWidth())
		}
		for i, ln := range strings.Split(m.View().Content, "\n") {
			if got := lipgloss.Width(ln); got > m.contentWidth() {
				t.Errorf("width=%d line %d runs to %d columns, past %d: %q",
					width, i, got, m.contentWidth(), plain(ln))
			}
			if got := lipgloss.Width(strings.TrimRight(plain(ln), " ")); got > edge {
				t.Errorf("width=%d line %d has ink at column %d, past the edge at %d: %q",
					width, i, got, edge, plain(ln))
			}
		}
	}
}

// Below splitMinWidth there is one column and no pane.
func TestNarrowTerminalKeepsOneColumn(t *testing.T) {
	m := newTestModel(t, 4, splitMinWidth-1, 30)
	if m.splitView() {
		t.Fatal("a terminal under splitMinWidth split anyway")
	}
	if m.paneWidth() != 0 {
		t.Errorf("a one-column layout reserved %d columns for a pane", m.paneWidth())
	}
	if m.listWidth() != m.contentWidth() {
		t.Errorf("the list got %d of %d columns", m.listWidth(), m.contentWidth())
	}
}

// The pane is as tall as the list beside it, whatever it has to say.
func TestPaneFillsTheListHeight(t *testing.T) {
	for _, height := range []int{minViewHeight, 20, 24, 50} {
		m := newTestModel(t, 4, 160, height)
		want := 1 + m.listHeight() // the column header, then the rows
		if got := len(m.renderPane(m.paneWidth(), want)); got != want {
			t.Errorf("height=%d: pane is %d lines, want %d", height, got, want)
		}
	}
}

// With nothing to list there is nothing to describe, so the empty state gets
// the whole width back.
func TestEmptyListDropsThePane(t *testing.T) {
	m := newTestModel(t, 0, 160, 24)
	if m.splitView() {
		t.Error("an empty list still drew a pane beside itself")
	}
}

// The list keeps exactly the same number of rows either way; the pane is paid
// for out of the width, not the height.
func TestBothLayoutsFillTheListHeight(t *testing.T) {
	for _, width := range []int{80, 160} {
		for _, n := range []int{0, 1, 4, 40} {
			m := newTestModel(t, n, width, 30)
			if got := len(m.renderRows(m.listWidth())); got != m.listHeight() {
				t.Errorf("width=%d n=%d: %d rows, want %d", width, n, got, m.listHeight())
			}
		}
	}
}

// The worktree you launched from is marked: knowing where you already are is
// half of deciding where to go.
func TestTheCurrentWorktreeIsMarked(t *testing.T) {
	m := newTestModel(t, 3, 80, 30)
	here := m.worktrees[m.filtered[1]]
	m.hereRoot = here.Path
	// The fixture shares one path across every worktree, so give this one its own.
	m.worktrees[m.filtered[1]].Path = here.Path + "/here"
	m.hereRoot = here.Path + "/here"

	if got := m.rowLabel(m.worktrees[m.filtered[1]]); !strings.HasPrefix(got, hereGlyph) {
		t.Errorf("the current worktree is unmarked: %q", got)
	}
	if got := m.rowLabel(m.worktrees[m.filtered[0]]); strings.HasPrefix(got, hereGlyph) {
		t.Errorf("another worktree wears the mark: %q", got)
	}

	var state string
	for _, f := range m.detailFields(m.worktrees[m.filtered[1]]) {
		if f.label == "state" {
			state = f.value
		}
	}
	if state != "you are here" {
		t.Errorf("the detail says %q, want %q", state, "you are here")
	}
}

// The main working tree is listed among the linked ones, so it carries a mark
// of its own — it is the one row `d` will not take. Standing in it wins: where
// you are is the more useful thing to know.
func TestMainWorktreeIsMarked(t *testing.T) {
	m := newTestModel(t, 3, 80, 30)
	main := &m.worktrees[m.filtered[0]]
	main.IsMain = true

	if got := m.rowLabel(*main); !strings.HasPrefix(got, mainGlyph) {
		t.Errorf("the main worktree row is %q, want it marked with %q", got, mainGlyph)
	}
	var state string
	for _, f := range m.detailFields(*main) {
		if f.label == "state" {
			state = f.value
		}
	}
	if state != "the main worktree" {
		t.Errorf("the detail says %q, want %q", state, "the main worktree")
	}

	m.hereRoot = main.Path
	if got := m.rowLabel(*main); !strings.HasPrefix(got, hereGlyph) {
		t.Errorf("standing in main, the row is %q, want the here mark", got)
	}
}

// With no current worktree — git could not say where mori was launched from —
// nothing is marked.
func TestNoMarkWithoutACurrentWorktree(t *testing.T) {
	m := newTestModel(t, 3, 80, 30)
	for _, i := range m.filtered {
		if strings.HasPrefix(m.rowLabel(m.worktrees[i]), hereGlyph) {
			t.Errorf("a row is marked with no current worktree set")
		}
	}
}

// The styled sync column must measure exactly the same as the plain one it
// is padded against, or the columns to its left drift row by row.
func TestStyledSyncKeepsTheColumnWidth(t *testing.T) {
	for _, wt := range []internal.Worktree{
		{Ahead: 2, Behind: 4}, {Ahead: 12}, {Behind: 7}, {},
	} {
		text := syncText(wt)
		styled := plain(syncStyled(wt, mutedStyle))
		if styled != text {
			t.Errorf("%+v: styled sync reads %q, plain reads %q", wt, styled, text)
		}
	}
}

// Behind is picked out of the muted run; ahead keeps the row's own style.
func TestBehindIsColoured(t *testing.T) {
	behind := syncStyled(internal.Worktree{Behind: 2}, mutedStyle)
	if want := behindStyle.Render("↓2"); !strings.Contains(behind, want) {
		t.Errorf("the behind count is not picked out: %q", behind)
	}
	ahead := syncStyled(internal.Worktree{Ahead: 2}, mutedStyle)
	if want := mutedStyle.Render("↑2"); !strings.Contains(ahead, want) {
		t.Errorf("the ahead count lost the row's style: %q", ahead)
	}
}

// The help lists every key mori has, which is more than a short terminal has
// rows. It must never run off the bottom: the compositor would clip the
// border and the footer with it.
func TestHelpFitsTheTerminal(t *testing.T) {
	for _, width := range []int{minViewWidth, 60, 80, 100, 110, 140, 200} {
		for _, height := range []int{minViewHeight, 14, 20, 24, 40} {
			m := newTestModel(t, 3, width, height)
			m.showHelp = true
			out := m.View().Content
			lines := strings.Split(out, "\n")
			if len(lines) > height {
				t.Errorf("%dx%d: help is %d lines", width, height, len(lines))
			}
			for i, ln := range lines {
				if got := lipgloss.Width(ln); got > width {
					t.Errorf("%dx%d: help line %d is %d columns: %q", width, height, i, got, plain(ln))
				}
			}
		}
	}
}

// Whatever the terminal, every key is reachable — folded into a second column
// where there is width for one, scrolled to where there is not.
func TestEveryKeybindingIsReachable(t *testing.T) {
	var want []string
	for _, s := range helpSections {
		for _, kv := range s.keys {
			want = append(want, kv[1])
		}
	}

	for _, size := range [][2]int{{80, 14}, {80, 24}, {110, 24}, {200, 40}} {
		m := newTestModel(t, 3, size[0], size[1])
		m.showHelp = true

		seen := map[string]bool{}
		for i := 0; i < 40; i++ {
			for _, ln := range strings.Split(plain(m.View().Content), "\n") {
				for _, d := range want {
					if strings.Contains(ln, d) {
						seen[d] = true
					}
				}
			}
			next, _ := m.handleNormalKey("j")
			m = next.(model)
		}
		for _, d := range want {
			if !seen[d] {
				t.Errorf("%dx%d: %q is never reachable", size[0], size[1], d)
			}
		}
	}
}

// The scroll hint appears exactly when there is something to scroll to.
func TestHelpScrollHintTracksTheOverflow(t *testing.T) {
	tall := newTestModel(t, 3, 200, 50)
	tall.showHelp = true
	if _, more := tall.helpBody(); more {
		t.Error("a terminal with room to spare offered a scroll")
	}
	short := newTestModel(t, 3, 80, 14)
	short.showHelp = true
	if _, more := short.helpBody(); !more {
		t.Error("a short terminal did not offer a scroll")
	}
	if !strings.Contains(plain(short.View().Content), "j/k scroll") {
		t.Error("the scroll is not named in the footer")
	}
}

// The graph draws the row's ↑ and ↓ as two lines forking off the base, and
// has nothing to say about the base itself or a branch level with it.
func TestDivergenceGraph(t *testing.T) {
	wt := internal.Worktree{Branch: "feat/x", Ahead: 1, Behind: 3}
	lines := divergenceLines(wt, "main", 40)
	if len(lines) != 2 {
		t.Fatalf("drew %d lines, want 2", len(lines))
	}
	top, bottom := plain(lines[0]), plain(lines[1])
	if strings.Count(top, "○") != 3 || !strings.Contains(top, "3 behind") || !strings.HasPrefix(top, " main ─┬─") {
		t.Errorf("base line: %q", top)
	}
	if strings.Count(bottom, "●") != 1 || !strings.Contains(bottom, "1 ahead") {
		t.Errorf("branch line: %q", bottom)
	}
	if col := func(s, r string) int { return len([]rune(s[:strings.Index(s, r)])) }; col(top, "┬") != col(bottom, "└") {
		t.Errorf("the fork does not line up:\n%s\n%s", top, bottom)
	}

	far := divergenceLines(internal.Worktree{Branch: "old", Behind: 300}, "main", 40)
	if got := plain(far[0]); strings.Count(got, "○") > 8 || !strings.Contains(got, "⋯") || !strings.Contains(got, "300 behind") {
		t.Errorf("a long run was not capped: %q", got)
	}

	for _, wt := range []internal.Worktree{
		{Branch: "main", IsMain: true, Behind: 2},
		{Branch: "level"},
	} {
		if got := divergenceLines(wt, "main", 40); got != nil {
			t.Errorf("%s drew a graph: %q", wt.Branch, got)
		}
	}
}

// The pane lists the uncommitted files with their counts and a bar, and caps
// the list with a line for the rest.
func TestPaneListsUncommittedFiles(t *testing.T) {
	m := newTestModel(t, 2, 140, 40)
	var changes []git.FileChange
	for i := range detailFileLimit + 2 {
		changes = append(changes, git.FileChange{Path: fmt.Sprintf("f%d.go", i), Added: i + 1})
	}
	changes[0] = git.FileChange{Path: "new.txt", Untracked: true}
	m.detailChanges = changes

	var text []string
	for _, ln := range m.detailFileLines(40) {
		text = append(text, plain(ln.text))
	}
	got := strings.Join(text, "\n")
	for _, want := range []string{"files", "new.txt", "new", "+2", "━", "and 2 more"} {
		if !strings.Contains(got, want) {
			t.Errorf("file list is missing %q:\n%s", want, got)
		}
	}
	for _, ln := range text {
		if lipgloss.Width(ln) > 40 {
			t.Errorf("a file line overran the pane: %q", ln)
		}
	}

	m.detailChanges = nil
	if m.detailFileLines(40) != nil {
		t.Error("a clean worktree grew a file list")
	}
}

// A short list leaves rows empty in the one-column layout, and the graph
// takes the last of them. A list that fills the area keeps every row.
func TestNarrowLayoutTucksTheGraph(t *testing.T) {
	m := newTestModel(t, 2, 80, 24)
	m.worktrees[m.filtered[0]].Ahead, m.worktrees[m.filtered[0]].Behind = 2, 5
	m.cursor = 0
	if got := plain(m.viewList()); !strings.Contains(got, "5 behind") {
		t.Errorf("a short list left its spare rows empty:\n%s", got)
	}

	full := newTestModel(t, 30, 80, 24)
	full.worktrees[full.filtered[0]].Behind = 5
	full.cursor = 0
	if got := plain(full.viewList()); strings.Contains(got, "5 behind") {
		t.Errorf("the graph took rows a full list needed:\n%s", got)
	}
}

// The sparkline scales to the busiest day, keeps a one-commit day off the
// floor, draws nothing for a silent fortnight, and gives way in a narrow bar.
func TestActivitySparkline(t *testing.T) {
	if got := sparkline([]int{0, 0, 0}); got != "" {
		t.Errorf("a quiet fortnight drew %q", got)
	}
	got := []rune(plain(sparkline([]int{0, 1, 10})))
	if string(got) != "▁▂█" {
		t.Errorf("drew %q, want ▁▂█", string(got))
	}

	m := newTestModel(t, 2, 100, 24)
	m.activity = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14}
	if bar := plain(m.renderTopBar(100)); !strings.Contains(bar, "█") || !strings.Contains(bar, "worktrees") {
		t.Errorf("a wide bar lost the sparkline or the counts: %q", bar)
	}
	if bar := plain(m.renderTopBar(50)); strings.Contains(bar, "█") || !strings.Contains(bar, "worktrees") {
		t.Errorf("a narrow bar kept the sparkline over the counts: %q", bar)
	}
}

// A dissolving row is gone by the last frame, gutter aside.
func TestDissolveRowEndsBlank(t *testing.T) {
	row := "> feat/parser   ● 3  ↑2   12m  subject"
	if got := plain(dissolveRow(row, dissolveFrames)); strings.TrimSpace(got) != ">" {
		t.Errorf("the last frame left %q", got)
	}
	if got := plain(dissolveRow(row, 0)); strings.TrimSpace(got) == ">" {
		t.Error("the first frame was already blank")
	}
}
