package tui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/trebaud/mori/v2/internal"
	"github.com/trebaud/mori/v2/internal/git"
)

var errAny = errors.New("boom")

// created returns the model as it stands just after a successful create, with
// the sweep armed and waiting for the row to arrive.
func created(t *testing.T, branch string) model {
	t.Helper()
	m := newTestModel(t, 3, 80, 24)
	m.mode = modeCreating
	m.creatingBranch = branch
	next, _ := m.Update(worktreeCreatedMsg{})
	return next.(model)
}

// The sweep waits for the refresh that carries its row: a highlight started
// while git is still being queried would be half spent before the worktree it
// points at was on screen.
func TestSweepStartsWhenTheRowArrives(t *testing.T) {
	m := created(t, "feat/new")
	if m.sweepBranch != "feat/new" || m.sweepFrame != 0 {
		t.Fatalf("create armed the sweep as %q frame %d", m.sweepBranch, m.sweepFrame)
	}

	wts := append(testWorktrees(3), internal.Worktree{
		Branch: "feat/new", Path: "/w", DisplayPath: "~/w", Head: "ccccccc", LastCommit: time.Now(),
	})
	next, cmd := m.Update(refreshedMsg{worktrees: wts})
	m = next.(model)

	if cmd == nil {
		t.Fatal("the refresh carrying the new worktree did not start the sweep")
	}
	if got := m.worktrees[m.filtered[m.cursor]].Branch; got != "feat/new" {
		t.Errorf("caret sits on %q, want the worktree just created", got)
	}

	// The sweep runs once and then gets out of the way.
	for i := 0; i <= sweepFrames; i++ {
		next, cmd = m.Update(sweepTickMsg{})
		m = next.(model)
	}
	if m.sweepBranch != "" || cmd != nil {
		t.Errorf("sweep still running after %d frames: %q", sweepFrames+1, m.sweepBranch)
	}
}

// Nothing to highlight is not something to keep waiting on.
func TestSweepDropsAWorktreeItCannotSee(t *testing.T) {
	m := created(t, "feat/new")
	next, cmd := m.Update(refreshedMsg{worktrees: testWorktrees(3)})
	if m = next.(model); m.sweepBranch != "" || cmd != nil {
		t.Errorf("sweep held on to %q, which is not in the list", m.sweepBranch)
	}
}

// A failed create has nothing to point at.
func TestFailedCreateDoesNotSweep(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.mode = modeCreating
	m.creatingBranch = "feat/doomed"
	next, _ := m.Update(worktreeCreatedMsg{err: errAny})
	if got := next.(model).sweepBranch; got != "" {
		t.Errorf("armed a sweep for %q after the create failed", got)
	}
}

// The lit window travels the whole name and leaves it as it found it. Every
// frame must render the same columns, or the row would jitter as it sweeps.
func TestRenderSweepTravelsWithoutResizing(t *testing.T) {
	ApplyTheme(true)
	const label = "feat/parser"

	lit := 0
	for f := 0; f <= sweepFrames; f++ {
		out := renderSweep(label, f, textStyle)
		if got := plain(out); got != label {
			t.Fatalf("frame %d renders %q, want %q", f, got, label)
		}
		if lipgloss.Width(out) != lipgloss.Width(label) {
			t.Fatalf("frame %d is %d columns, want %d", f, lipgloss.Width(out), lipgloss.Width(label))
		}
		if strings.Contains(out, "\x1b[4m") || strings.Contains(out, ";4m") {
			lit++
		}
	}
	if lit < sweepFrames/2 {
		t.Errorf("only %d of %d frames lit anything", lit, sweepFrames+1)
	}
	if out := renderSweep(label, sweepFrames, textStyle); strings.Contains(out, ";4m") {
		t.Errorf("the last frame is still lit: %q", out)
	}
}

// The row is padded from the label's width, so a sweeping row has to stay
// exactly as wide as a still one.
func TestSweepingRowKeepsItsWidth(t *testing.T) {
	m := newTestModel(t, 4, 80, 24)
	cols := m.rowColumns(80)
	still := m.renderRow(1, 80, cols)

	m.sweepBranch = m.worktrees[m.filtered[1]].Branch
	for f := 0; f <= sweepFrames; f++ {
		m.sweepFrame = f
		row := m.renderRow(1, 80, cols)
		if plain(row) != plain(still) {
			t.Fatalf("frame %d: row reads %q, want %q", f, plain(row), plain(still))
		}
	}
}

// enter is the whole point of the session: it names a worktree and quits, and
// Run prints that path for the shell function to cd into.
func TestEnterPicksTheWorktreeUnderTheCursor(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.cursor = 2

	next, cmd := m.handleNormalKey("enter")
	m = next.(model)

	if cmd == nil {
		t.Fatal("enter did not quit")
	}
	if m.selected != m.filtered[2] {
		t.Fatalf("enter selected %d, want %d", m.selected, m.filtered[2])
	}
}

// With nothing on show there is nothing to hand back, and enter must not quit
// on an empty list — the user is one `esc` away from having a list again.
func TestEnterOnAnEmptyListDoesNothing(t *testing.T) {
	m := newTestModel(t, 0, 80, 24)

	next, cmd := m.handleNormalKey("enter")
	m = next.(model)

	if cmd != nil {
		t.Fatal("enter quit with nothing selected")
	}
	if m.selected != -1 {
		t.Fatalf("enter selected %d on an empty list", m.selected)
	}
}

// The detail pane offers the same pick as the row it floats over.
func TestEnterPicksFromTheDetailPane(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.mode = modeDetail
	m.cursor = 1

	next, cmd := m.handleDetailKey("enter")
	m = next.(model)

	if cmd == nil {
		t.Fatal("enter in the detail pane did not quit")
	}
	if m.selected != m.filtered[1] {
		t.Fatalf("detail enter selected %d, want %d", m.selected, m.filtered[1])
	}
}

// OSC 52 can be swallowed without a word, so the yank message must not claim
// the clipboard took anything — it spells the path out instead.
func TestYankMessageCarriesThePath(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)

	next, _ := m.handleNormalKey("y")
	m = next.(model)

	if m.statusMsg == nil {
		t.Fatal("y left no status message")
	}
	if want := m.worktrees[m.filtered[m.cursor]].DisplayPath; !strings.Contains(m.statusMsg.text, want) {
		t.Errorf("yank message %q does not carry the path %q", m.statusMsg.text, want)
	}
	if strings.Contains(m.statusMsg.text, "clipboard") {
		t.Errorf("yank message claims the clipboard worked: %q", m.statusMsg.text)
	}
}

// `y` yanks a path one mode over. Binding it to "delete" as well would put an
// unrecoverable action under a key the hand already reaches for.
func TestDeleteConfirmationIgnoresY(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.worktrees[m.filtered[0]].Dirty = 0
	m.cursor = 0
	next, _ := m.handleNormalKey("d")
	m = next.(model)

	for _, key := range []string{"y", "Y"} {
		after, cmd := m.handleDeleteKey(tea.KeyPressMsg{}, key)
		if cmd != nil {
			t.Fatalf("%q started a removal from the confirmation", key)
		}
		if after.(model).mode != modeConfirmDelete {
			t.Fatalf("%q left the confirmation", key)
		}
	}
}

// The main working tree is in the list now, and `d` on it must say why it is
// not going anywhere rather than open a confirmation that leads nowhere.
func TestDeleteRefusesTheMainWorktree(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.worktrees[m.filtered[0]].IsMain = true
	m.cursor = 0

	next, _ := m.handleNormalKey("d")
	m = next.(model)
	if m.mode != modeNormal {
		t.Fatal("`d` opened a confirmation on the main worktree")
	}
	if m.statusMsg == nil || !strings.Contains(m.statusMsg.text, "main worktree") {
		t.Fatalf("no reason given, status is %+v", m.statusMsg)
	}
}

// deleteTarget is an index, and a refresh can slide a different worktree under
// it between the keypress and the confirmation. Main is the one row where that
// would be unrecoverable, so the removal checks again on the way out.
func TestConfirmedDeleteRechecksForMain(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.worktrees[m.filtered[1]].Dirty = 0
	m.cursor = 1
	next, _ := m.handleNormalKey("d")
	m = next.(model)

	m.worktrees[m.filtered[1]].IsMain = true
	after, cmd := m.handleDeleteKey(tea.KeyPressMsg{}, "enter")
	if cmd != nil {
		t.Fatal("enter removed the main worktree")
	}
	if after.(model).mode != modeNormal {
		t.Fatal("the confirmation stayed open")
	}
}

// A clean worktree is a checkout away from coming back, so enter is enough.
func TestEnterDeletesACleanWorktree(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.worktrees[m.filtered[1]].Dirty = 0
	m.cursor = 1
	next, _ := m.handleNormalKey("d")
	m = next.(model)

	if m.deleteNeedsName {
		t.Fatal("a clean worktree asked for its name to be typed")
	}
	after, cmd := m.handleDeleteKey(tea.KeyPressMsg{}, "enter")
	if cmd == nil {
		t.Fatal("enter did not remove the clean worktree")
	}
	if after.(model).mode != modeNormal {
		t.Fatal("the confirmation stayed open after enter")
	}
}

// A dirty one holds until its branch name is typed out: those files are the
// one thing undo cannot bring back.
func TestDirtyWorktreeNeedsItsNameTyped(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.cursor = 0
	wt := m.worktrees[m.filtered[0]]
	if wt.Dirty == 0 {
		t.Fatal("test fixture is not dirty")
	}
	next, _ := m.handleNormalKey("d")
	m = next.(model)

	if !m.deleteNeedsName {
		t.Fatal("a dirty worktree went without asking for its name")
	}
	if _, cmd := m.handleDeleteKey(tea.KeyPressMsg{}, "enter"); cmd != nil {
		t.Fatal("enter removed a dirty worktree on an empty confirmation")
	}

	m.textInput.SetValue(wt.Label()[:2])
	if _, cmd := m.handleDeleteKey(tea.KeyPressMsg{}, "enter"); cmd != nil {
		t.Fatal("enter removed a dirty worktree on a half-typed name")
	}

	m.textInput.SetValue(wt.Label())
	if _, cmd := m.handleDeleteKey(tea.KeyPressMsg{}, "enter"); cmd == nil {
		t.Fatal("the typed-out name did not release the removal")
	}
}

// A removal arms undo, and `u` spends it exactly once.
func TestUndoRestoresTheLastRemoval(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)

	if _, cmd := m.handleNormalKey("u"); cmd != nil {
		t.Fatal("u did something with nothing to restore")
	}

	next, _ := m.Update(worktreeRemovedMsg{removed: &removedWorktree{
		branch: "feat/gone", path: "/w/feat/gone", displayPath: "~/w/feat/gone",
	}})
	m = next.(model)
	if m.undo == nil {
		t.Fatal("a removal left nothing to undo")
	}
	if !strings.Contains(m.statusMsg.text, "u to restore") {
		t.Errorf("the removal did not offer the undo: %q", m.statusMsg.text)
	}

	after, cmd := m.handleNormalKey("u")
	m = after.(model)
	if cmd == nil {
		t.Fatal("u did not start a restore")
	}
	if m.undo != nil {
		t.Error("u left the undo armed for a second spend")
	}
}

// A detached worktree has no branch to check back out, so nothing is offered.
func TestDetachedRemovalArmsNoUndo(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	next, _ := m.Update(worktreeRemovedMsg{})
	if next.(model).undo != nil {
		t.Fatal("a removal with no branch armed the undo anyway")
	}
}

// The pane follows the cursor, but only after it stops: a held-down `j` must
// not fork a `git log` for every row it passes.
func TestPaneFollowsTheCursorOnceItSettles(t *testing.T) {
	m := newTestModel(t, 4, 160, 30)
	if !m.splitView() {
		t.Fatal("a 160-column terminal did not split")
	}

	next, cmd := m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(model)
	if cmd == nil {
		t.Fatal("moving the cursor scheduled no history load")
	}
	want := m.worktrees[m.filtered[m.cursor]].Label()
	if m.detailBranch != want {
		t.Fatalf("the pane points at %q, want %q", m.detailBranch, want)
	}
	if m.detailLoading {
		t.Error("the pane started loading before the debounce elapsed")
	}

	// The load that the first move scheduled arrives after a second move.
	stale := detailWantedMsg{seq: m.detailSeq, branch: m.detailBranch, path: "/w"}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(model)
	if after, cmd := m.Update(stale); cmd != nil || after.(model).detailLoading {
		t.Error("a stale history request survived the cursor moving on")
	}

	fresh := detailWantedMsg{seq: m.detailSeq, branch: m.detailBranch, path: "/w"}
	after, cmd := m.Update(fresh)
	if cmd == nil || !after.(model).detailLoading {
		t.Error("the current history request was dropped")
	}
}

// On a narrow terminal `i` floats the detail; on a wide one the detail is
// already there, so the key folds the pane away instead.
func TestDetailKeyTogglesThePaneWhenThereIsOne(t *testing.T) {
	wide := newTestModel(t, 4, 160, 30)
	next, _ := wide.handleNormalKey("i")
	wide = next.(model)
	if wide.mode == modeDetail {
		t.Error("a wide terminal floated a second copy of the pane")
	}
	if wide.paneOpen {
		t.Error("i did not fold the pane away")
	}
	next, _ = wide.handleNormalKey("i")
	if !next.(model).paneOpen {
		t.Error("i did not bring the pane back")
	}

	narrow := newTestModel(t, 4, 80, 30)
	next, _ = narrow.handleNormalKey("i")
	if next.(model).mode != modeDetail {
		t.Error("a narrow terminal did not float the detail")
	}
}

// A hook that fails holds the card open with what it wrote. The four-second
// status line it used to get was never room to say why npm fell over.
func TestFailedHookHoldsTheCardOpen(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.mode = modeCreating
	m.creatingBranch = "feat/new"
	m.creatingSteps = []creatingStep{
		{name: "Creating branch from main", cmd: "git worktree add …", state: stepSucceeded},
		{name: "install deps", cmd: "npm install", state: stepRunning},
	}

	next, _ := m.Update(stepCompletedMsg{
		name: "install deps", success: false, output: "npm ERR! code ELOCKVERIFY\nnpm ERR! stale lockfile",
	})
	m = next.(model)
	if got := m.creatingSteps[1].output; !strings.Contains(got, "ELOCKVERIFY") {
		t.Fatalf("the failed step kept no output: %q", got)
	}

	next, _ = m.Update(worktreeCreatedMsg{warnings: []string{"install deps"}})
	m = next.(model)
	if m.mode != modeCreating || !m.creatingDone {
		t.Fatalf("the card closed over a failed hook: mode=%v done=%v", m.mode, m.creatingDone)
	}
	if card := plain(m.renderCreatingCard(80)); !strings.Contains(card, "stale lockfile") {
		t.Errorf("the card does not show what the step wrote:\n%s", card)
	}

	after, cmd := m.handleCreatingKey("esc")
	if cmd == nil {
		t.Error("dismissing the card did not refresh the list")
	}
	if after.(model).mode != modeNormal {
		t.Error("esc did not dismiss the card")
	}
}

// A create that goes fine closes on its own — no keystroke to collect.
func TestCleanCreateClosesItsOwnCard(t *testing.T) {
	m := created(t, "feat/new")
	if m.mode != modeNormal || m.creatingDone {
		t.Fatalf("a clean create held its card open: mode=%v done=%v", m.mode, m.creatingDone)
	}
}

// Nothing gets out of a create that is still running but a hard quit.
func TestRunningCreateTakesNoKeys(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.mode = modeCreating
	m.creatingSteps = []creatingStep{{name: "install deps", cmd: "npm i", state: stepRunning}}

	for _, key := range []string{"esc", "enter", "q"} {
		after, cmd := m.handleCreatingKey(key)
		if cmd != nil || after.(model).mode != modeCreating {
			t.Errorf("%q got out of a running create", key)
		}
	}
	if _, cmd := m.handleCreatingKey("ctrl+c"); cmd == nil {
		t.Error("ctrl+c did not quit a running create")
	}
}

// A list that keeps coming back the same earns a longer wait. Every beat is
// four git processes per worktree, and a repository nobody is touching should
// not cost that every fifteen seconds forever.
func TestUnchangedListBacksOff(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	wts := testWorktrees(3)

	next, _ := m.Update(refreshedMsg{worktrees: wts})
	m = next.(model)
	if m.refreshInterval != refreshEvery {
		t.Fatalf("the first list moved the beat to %v", m.refreshInterval)
	}

	for i := 0; i < 8; i++ {
		next, _ = m.Update(refreshedMsg{worktrees: wts})
		m = next.(model)
	}
	if m.refreshInterval <= refreshEvery {
		t.Errorf("eight identical lists left the beat at %v", m.refreshInterval)
	}
	if m.refreshInterval > refreshMax {
		t.Errorf("the beat ran past its cap: %v", m.refreshInterval)
	}

	changed := testWorktrees(3)
	changed[0].Dirty++
	next, _ = m.Update(refreshedMsg{worktrees: changed})
	if got := next.(model).refreshInterval; got != refreshEvery {
		t.Errorf("a changed list left the beat at %v", got)
	}
}

// Anything the user does means look again soon.
func TestAKeypressResetsTheBeat(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.refreshInterval = refreshMax

	next, _ := m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if got := next.(model).refreshInterval; got != refreshEvery {
		t.Errorf("a keypress left the beat at %v", got)
	}
}

// An unfocused window is not polled, and regaining focus looks immediately.
func TestBlurredWindowIsNotPolled(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)

	next, _ := m.Update(tea.BlurMsg{})
	m = next.(model)
	if m.focused {
		t.Fatal("a blur left the window focused")
	}
	// The tick still reschedules itself; it just does not query git. A single
	// command back means the beat and nothing else.
	if _, cmd := m.Update(tickMsg(time.Now())); cmd == nil {
		t.Error("the beat stopped entirely while blurred")
	}

	next, cmd := m.Update(tea.FocusMsg{})
	m = next.(model)
	if !m.focused || cmd == nil {
		t.Error("regaining focus did not look again")
	}
	if m.refreshInterval != refreshEvery {
		t.Errorf("regaining focus left the beat at %v", m.refreshInterval)
	}
}

// mori draws before it knows what to draw, and says so.
func TestFirstFrameSaysItIsStillLooking(t *testing.T) {
	m := newModel(nil, "~/repo", "main")
	m.width, m.height = 80, 24
	if !m.loading {
		t.Fatal("a model built with no worktrees did not start out loading")
	}
	if out := plain(m.View().Content); !strings.Contains(out, "counting the trees") {
		t.Errorf("the first frame does not say it is still looking:\n%s", out)
	}

	next, _ := m.Update(refreshedMsg{worktrees: testWorktrees(2)})
	if next.(model).loading {
		t.Error("the first list did not clear the loading state")
	}
}

// The filter is a guess at a half-remembered name, so the runes need only
// appear in order.
func TestFuzzyFilterFindsScatteredRunes(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.worktrees = []internal.Worktree{
		{Branch: "feat/parser", Path: "/a", DisplayPath: "~/a"},
		{Branch: "chore/deps", Path: "/b", DisplayPath: "~/b"},
		{Branch: "feature-flags", Path: "/c", DisplayPath: "~/c"},
	}

	for _, tc := range []struct{ query, want string }{
		{"fp", "feat/parser"},     // a rune per word
		{"parser", "feat/parser"}, // the run itself
		{"deps", "chore/deps"},    // after the slash
		{"featureflags", "feature-flags"},
	} {
		m.textInput.SetValue(tc.query)
		m.lastQuery = "sentinel"
		m.applyFilter()
		if len(m.filtered) == 0 {
			t.Errorf("%q matched nothing", tc.query)
			continue
		}
		if got := m.worktrees[m.filtered[0]].Branch; got != tc.want {
			t.Errorf("%q ranked %q first, want %q", tc.query, got, tc.want)
		}
	}

	m.textInput.SetValue("zzz")
	m.lastQuery = "sentinel"
	m.applyFilter()
	if len(m.filtered) != 0 {
		t.Errorf("a query matching nothing kept %d worktrees", len(m.filtered))
	}
}

// A run of adjacent runes is the hit that feels right, so it must outrank the
// same letters scattered through a longer name.
func TestFuzzyRankingPrefersTheTighterHit(t *testing.T) {
	tight, _, ok := fuzzyMatch("parser", "parse")
	if !ok {
		t.Fatal("the exact run did not match")
	}
	loose, _, ok2 := fuzzyMatch("please-add-real-server-endpoint", "parse")
	if !ok2 {
		t.Fatal("the scattered runes did not match")
	}
	_, tightScore, _ := fuzzyMatch("parser", "parse")
	_, looseScore, _ := fuzzyMatch("please-add-real-server-endpoint", "parse")
	if tightScore <= looseScore {
		t.Errorf("the tight hit scored %d, the loose one %d", tightScore, looseScore)
	}
	if len(tight) != 5 || len(loose) != 5 {
		t.Errorf("a five-rune query matched %d and %d positions", len(tight), len(loose))
	}
}

// A query that sits whole at the end of a name must be found there, not
// stitched together from a stray first rune earlier on: `search` in
// `thomas/fix-search` is the run at the end, and it has to outrank the same
// letters scattered through another branch.
func TestFuzzyFindsARunAtTheEnd(t *testing.T) {
	positions, _, ok := fuzzyMatch("thomas/fix-search", "search")
	if !ok {
		t.Fatal("the run at the end did not match")
	}
	if want := []int{11, 12, 13, 14, 15, 16}; !slices.Equal(positions, want) {
		t.Errorf("matched %v, want the run at %v", positions, want)
	}

	m := newTestModel(t, 2, 80, 24)
	m.worktrees = []internal.Worktree{
		{Branch: "sre/each-route-check", Path: "/a", DisplayPath: "~/a"},
		{Branch: "thomas/fix-search", Path: "/b", DisplayPath: "~/b"},
	}
	m.textInput.SetValue("search")
	m.lastQuery = "sentinel"
	m.applyFilter()
	if got := m.worktrees[m.filtered[m.cursor]].Branch; got != "thomas/fix-search" {
		t.Errorf("the cursor landed on %q", got)
	}
}

// A branch hit beats the same query found in a path: you are usually naming
// a branch.
func TestBranchHitsOutrankPathHits(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.worktrees = []internal.Worktree{
		{Branch: "chore/deps", Path: "/a", DisplayPath: "~/work/parser/a"},
		{Branch: "feat/parser", Path: "/b", DisplayPath: "~/b"},
	}
	m.textInput.SetValue("parser")
	m.lastQuery = "sentinel"
	m.applyFilter()

	if len(m.filtered) != 2 {
		t.Fatalf("expected both worktrees, got %d", len(m.filtered))
	}
	if got := m.worktrees[m.filtered[0]].Branch; got != "feat/parser" {
		t.Errorf("the path hit ranked first: %q", got)
	}
}

// A rebuild the cursor did not ask for — a background refresh, an archive
// toggle — must leave it on the same worktree. Otherwise a reordered list can
// slide a different one under a key about to be pressed.
func TestCursorHoldsItsWorktreeAcrossARefresh(t *testing.T) {
	m := newTestModel(t, 4, 80, 24)
	m.sortMode = internal.SortCreated
	m.applyFilter()
	m.cursor = 2
	want := m.worktrees[m.filtered[2]].Branch

	// The same worktrees, reordered by a fresh commit on the last one.
	wts := testWorktrees(4)
	wts[3].LastCommit = time.Now().Add(time.Hour)
	next, _ := m.Update(refreshedMsg{worktrees: wts})
	m = next.(model)

	if got := m.worktrees[m.filtered[m.cursor]].Branch; got != want {
		t.Errorf("the refresh moved the cursor from %q to %q", want, got)
	}
}

// A worktree removed behind the TUI's back shrinks the list under the cursor.
// The cursor's worktree has to be named from the list it was chosen in: read
// through the new one, an index into the old list ran off the end.
func TestCursorSurvivesARefreshThatDropsAWorktree(t *testing.T) {
	m := newTestModel(t, 4, 80, 24)
	m.cursor = 3
	want := m.worktrees[m.filtered[3]].Branch

	wts := testWorktrees(4)
	wts = append(wts[:1], wts[2:]...)
	next, _ := m.Update(refreshedMsg{worktrees: wts})
	m = next.(model)

	if got := m.worktrees[m.filtered[m.cursor]].Branch; got != want {
		t.Errorf("the refresh moved the cursor from %q to %q", want, got)
	}
}

// Typing is different: a new query puts the cursor on the best match rather
// than chasing whatever it was on.
func TestANewQueryMovesTheCursorToTheBestMatch(t *testing.T) {
	m := newTestModel(t, 4, 80, 24)
	m.cursor = 3

	m.textInput.SetValue("feat/x")
	m.applyFilter()
	if m.cursor != 0 {
		t.Errorf("a new query left the cursor at %d, want the top match", m.cursor)
	}
}

// The floating detail is a preview to walk the list with, not something to
// open and shut on every row.
func TestDetailCardFollowsTheCursor(t *testing.T) {
	m := newTestModel(t, 4, 80, 24) // too narrow to split, so `i` floats it
	next, _ := m.Update(tea.KeyPressMsg{Code: 'i', Text: "i"})
	m = next.(model)
	if m.mode != modeDetail {
		t.Fatal("i did not float the detail")
	}
	first := m.detailBranch

	next, cmd := m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(model)
	if m.cursor != 1 {
		t.Fatalf("j did not move the cursor under the card: %d", m.cursor)
	}
	if m.mode != modeDetail {
		t.Fatal("j closed the card")
	}
	if m.detailBranch == first {
		t.Errorf("the card still describes %q after the cursor moved", first)
	}
	if cmd == nil {
		t.Error("moving under the card scheduled no history load")
	}
}

// `N` stacks a worktree on the branch under the cursor; `n` cuts from the
// repository default.
func TestCreateBaseFollowsTheKey(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.cursor = 1
	under := m.worktrees[m.filtered[1]].Branch

	next, _ := m.handleNormalKey("n")
	if got := next.(model).createBase; got != m.baseBranch {
		t.Errorf("n cut from %q, want the default %q", got, m.baseBranch)
	}

	next, _ = m.handleNormalKey("N")
	stacked := next.(model)
	if stacked.createBase != under {
		t.Errorf("N cut from %q, want %q", stacked.createBase, under)
	}

	// tab swaps between the two without leaving the card.
	next, _ = stacked.handleCreateKey(tea.KeyPressMsg{}, "tab")
	if got := next.(model).createBase; got != m.baseBranch {
		t.Errorf("tab left the base at %q, want %q", got, m.baseBranch)
	}
	next, _ = next.(model).handleCreateKey(tea.KeyPressMsg{}, "tab")
	if got := next.(model).createBase; got != under {
		t.Errorf("tab did not swap back to %q, got %q", under, got)
	}
}

// A detached worktree has no branch to cut from, so N falls back.
func TestNFallsBackForADetachedWorktree(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.worktrees[m.filtered[0]].Branch = ""
	m.cursor = 0

	next, _ := m.handleNormalKey("N")
	if got := next.(model).createBase; got != m.baseBranch {
		t.Errorf("N off a detached worktree cut from %q, want %q", got, m.baseBranch)
	}
}

// The card says what is wrong with a name while you type it, rather than
// letting git fail a second later with the same news.
func TestCreateCardRefusesAnImpossibleName(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	taken := m.worktrees[m.filtered[0]].Branch

	for _, name := range []string{
		"feat parser", "feat..parser", "feat/../x", "-dashed",
		"trailing.", "ends.lock", "@", "a//b", "/leading", "trailing/",
		"has~tilde", "has:colon", "has?q", taken,
	} {
		if m.branchProblem(name) == "" {
			t.Errorf("%q was accepted", name)
		}
	}
	for _, name := range []string{"", "feat/parser", "fix-123", "v2.1", "a.b/c"} {
		if p := m.branchProblem(name); p != "" {
			t.Errorf("%q was refused: %s", name, p)
		}
	}
}

// A refused name goes nowhere: enter must not start a create git will only
// reject.
func TestEnterHoldsOnAnImpossibleName(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	next, _ := m.handleNormalKey("n")
	m = next.(model)
	m.textInput.SetValue("feat parser")

	after, cmd := m.handleCreateKey(tea.KeyPressMsg{}, "enter")
	if cmd != nil || after.(model).mode != modeCreate {
		t.Error("enter started a create on an impossible name")
	}
	if card := plain(m.renderCreateCard(80)); !strings.Contains(card, "no space") {
		t.Errorf("the card does not say what is wrong:\n%s", card)
	}

	m.textInput.SetValue("feat/parser-2")
	if _, cmd := m.handleCreateKey(tea.KeyPressMsg{}, "enter"); cmd == nil {
		t.Error("a good name did not start a create")
	}
}

// A click lands on the row it is over — and the line arithmetic has to match
// what the view actually draws, so the mapping is checked against a render.
func TestClickSelectsTheRowUnderIt(t *testing.T) {
	m := newTestModel(t, 5, 80, 24)
	lines := strings.Split(m.View().Content, "\n")

	for i := range m.filtered {
		y := listTopLine + i - m.scrollOffset
		want := plain(m.renderRow(i, m.listWidth(), m.rowColumns(m.listWidth())))
		if got := plain(lines[y]); got != want {
			t.Fatalf("line %d is %q, not row %d %q", y, got, i, want)
		}
		next, _ := m.Update(tea.MouseClickMsg{X: 3, Y: y, Button: tea.MouseLeft})
		if got := next.(model).cursor; got != i {
			t.Errorf("a click on line %d selected row %d, want %d", y, got, i)
		}
	}
}

// Clicks outside the rows do nothing — the chrome is not a list.
func TestClicksOffTheListAreIgnored(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.cursor = 1

	for _, y := range []int{0, 1, 2, 3, listTopLine + 3, 22, 23} {
		next, _ := m.Update(tea.MouseClickMsg{X: 3, Y: y, Button: tea.MouseLeft})
		if got := next.(model).cursor; got != 1 {
			t.Errorf("a click on line %d moved the cursor to %d", y, got)
		}
	}
}

// Nothing under an overlay is clickable; those lines mean something else.
func TestClicksUnderAnOverlayAreIgnored(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.mode = modeCreate
	if got := m.rowAt(listTopLine); got != -1 {
		t.Errorf("a line under the create card mapped to row %d", got)
	}
	m.mode = modeNormal
	m.showHelp = true
	if got := m.rowAt(listTopLine); got != -1 {
		t.Errorf("a line of the help screen mapped to row %d", got)
	}
}

// The wheel moves the cursor, so the pane keeps describing what is under it.
func TestWheelMovesTheCursor(t *testing.T) {
	m := newTestModel(t, 20, 80, 24)

	next, _ := m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	m = next.(model)
	if m.cursor != wheelRows {
		t.Errorf("a wheel notch down moved the cursor to %d, want %d", m.cursor, wheelRows)
	}
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if got := next.(model).cursor; got != 0 {
		t.Errorf("a notch back up left the cursor at %d", got)
	}
}

// Drawing before the list arrives means keys can arrive before it too. They
// are held and replayed, not dropped: `mori` followed straight away by `G`
// then enter must land on the last worktree, not the first.
func TestKeysTypedDuringTheFirstLoadAreReplayed(t *testing.T) {
	m := newModel(nil, "~/repo", "main")
	m.width, m.height = 80, 24
	if !m.loading {
		t.Fatal("the model did not start out loading")
	}

	for _, key := range []tea.KeyPressMsg{
		{Code: 'j', Text: "j"}, {Code: 'j', Text: "j"},
	} {
		next, cmd := m.Update(key)
		m = next.(model)
		if cmd != nil {
			t.Error("a key during the load did something")
		}
	}
	if len(m.pendingKeys) != 2 {
		t.Fatalf("held %d keys, want 2", len(m.pendingKeys))
	}
	if m.cursor != 0 {
		t.Fatalf("a held key moved the cursor to %d", m.cursor)
	}

	next, _ := m.Update(refreshedMsg{worktrees: testWorktrees(4)})
	m = next.(model)
	if len(m.pendingKeys) != 0 {
		t.Error("the queue survived the replay")
	}
	if m.cursor != 2 {
		t.Errorf("the replayed keys left the cursor at %d, want 2", m.cursor)
	}
}

// Quitting is the exception: it must not wait for a list it is not going to
// look at.
func TestQuitDuringTheFirstLoadIsImmediate(t *testing.T) {
	m := newModel(nil, "~/repo", "main")
	m.width, m.height = 80, 24

	for _, key := range []tea.KeyPressMsg{{Code: 'q', Text: "q"}} {
		next, cmd := m.Update(key)
		if cmd == nil {
			t.Error("q waited for the list")
		}
		if len(next.(model).pendingKeys) != 0 {
			t.Error("q was queued instead of acted on")
		}
	}
}

// The quick list, with no change counts yet, is drawn the moment it lands,
// and the full one replaces it. Should the full one win the race, the quick
// one arriving after must not put the unknown counts back.
func TestQuickListDrawsFirstAndNeverReplacesTheFullOne(t *testing.T) {
	quick := testWorktrees(3)
	for i := range quick {
		quick[i].Dirty = internal.DirtyUnknown
	}

	m := newModel(nil, "~/repo", "main")
	m.width, m.height = 80, 24
	next, _ := m.Update(refreshedMsg{worktrees: quick, partial: true})
	m = next.(model)
	if m.loading || len(m.filtered) != 3 {
		t.Fatalf("the quick list was not drawn: loading=%v rows=%d", m.loading, len(m.filtered))
	}
	if m.fingerprint != "" {
		t.Error("the quick list set the fingerprint the full one backs off against")
	}

	next, _ = m.Update(refreshedMsg{worktrees: testWorktrees(3)})
	m = next.(model)
	next, _ = m.Update(refreshedMsg{worktrees: quick, partial: true})
	m = next.(model)
	for _, i := range m.filtered {
		if m.worktrees[i].Dirty == internal.DirtyUnknown {
			t.Fatal("a late quick list replaced the full one")
		}
	}
}

// Until the changes are counted, the confirmation cannot say what removing a
// worktree would lose, so `d` does not open it.
func TestDeleteWaitsForTheChangeCount(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.worktrees[m.filtered[0]].Dirty = internal.DirtyUnknown
	m.cursor = 0
	next, _ := m.handleNormalKey("d")
	m = next.(model)
	if m.mode == modeConfirmDelete {
		t.Fatal("d opened a confirmation for a worktree whose changes are uncounted")
	}
	if m.statusMsg == nil || !m.statusMsg.isError {
		t.Error("d said nothing about why it did not open")
	}
}

// A refresh that finds the list changed asks the pane to reload, and the pane
// keeps what it shows while the answer is out — no spinner flash for a file
// list that may well come back the same.
func TestChangedRefreshReloadsThePaneInPlace(t *testing.T) {
	m := newTestModel(t, 3, 140, 30)
	m.loading = false
	m.paneFollow()
	m.detailCommits = []git.Commit{{SHA: "abc", Subject: "x"}}

	wts := testWorktrees(3)
	wts[0].Dirty = 99
	next, cmd := m.Update(refreshedMsg{worktrees: wts})
	m = next.(model)
	if cmd == nil {
		t.Fatal("a changed list scheduled no reload")
	}
	wt := m.selectedWorktree()
	next, _ = m.Update(detailWantedMsg{seq: m.detailSeq, branch: wt.Label(), path: wt.Path})
	if m = next.(model); m.detailLoading {
		t.Error("the reload swapped the pane's contents for a spinner")
	}
	if m.detailCommits == nil {
		t.Error("the reload cleared the history it was replacing")
	}
}

// The prune card offers clean worktrees that are merged (ticked) or a month
// idle (unticked), and never main, the one you are in, or a dirty one.
func TestPruneOffersOnlyWhatIsSafe(t *testing.T) {
	m := newTestModel(t, 1, 80, 24)
	old := time.Now().Add(-60 * 24 * time.Hour)
	m.worktrees = []internal.Worktree{
		{Branch: "main", IsMain: true, Path: "/m", Behind: 0},
		{Branch: "merged", Path: "/a", Behind: 3, LastCommit: time.Now()},
		{Branch: "idle", Path: "/b", Ahead: 2, LastCommit: old},
		{Branch: "dirty-merged", Path: "/c", Behind: 3, Dirty: 2},
		{Branch: "busy", Path: "/d", Ahead: 1, LastCommit: time.Now()},
		{Branch: "here", Path: "/e", Behind: 3},
	}
	m.hereRoot = "/e"
	m.loading = false
	m.applyFilter()

	next, _ := m.handleKey(tea.KeyPressMsg{Code: 'P', Text: "P"})
	m = next.(model)
	if m.mode != modePrune {
		t.Fatalf("P did not open the prune card: %v", m.statusMsg)
	}
	got := map[string]bool{}
	for _, it := range m.pruneItems {
		got[it.wt.Branch] = it.checked
	}
	want := map[string]bool{"merged": true, "idle": false}
	if len(got) != len(want) || got["merged"] != true || got["idle"] != false {
		t.Errorf("offered %v, want %v", got, want)
	}

	// Enter removes only what is ticked, then the whole batch is one undo.
	next, cmd := m.handlePruneKey("enter")
	m = next.(model)
	if cmd == nil || m.mode != modeNormal {
		t.Fatal("enter did not start the prune")
	}
	next, _ = m.Update(worktreesPrunedMsg{removed: []removedWorktree{
		{branch: "merged", path: "/a"}, {branch: "other", path: "/x"},
	}})
	m = next.(model)
	if len(m.undo) != 2 {
		t.Fatalf("the prune armed %d undos, want 2", len(m.undo))
	}
	next, cmd = m.handleKey(tea.KeyPressMsg{Code: 'u', Text: "u"})
	if m = next.(model); cmd == nil || m.undo != nil {
		t.Error("u did not spend the whole prune at once")
	}
}

// Nothing ticked, nothing removed.
func TestPruneEnterWithNothingTickedDoesNothing(t *testing.T) {
	m := newTestModel(t, 1, 80, 24)
	m.mode = modePrune
	m.pruneItems = []pruneItem{{wt: internal.Worktree{Branch: "a"}}}
	if _, cmd := m.handlePruneKey("enter"); cmd != nil {
		t.Error("enter with nothing ticked removed something")
	}
	next, _ := m.handlePruneKey("a")
	if !next.(model).pruneItems[0].checked {
		t.Error("a did not tick everything")
	}
}

// Rows fade with idleness, except the ones in use.
func TestIdleRowsFade(t *testing.T) {
	m := newTestModel(t, 1, 80, 24)
	day := 24 * time.Hour
	for _, tc := range []struct {
		wt   internal.Worktree
		want fadeLevel
	}{
		{internal.Worktree{LastCommit: time.Now()}, fadeNone},
		{internal.Worktree{LastCommit: time.Now().Add(-20 * day)}, fadeIdle},
		{internal.Worktree{LastCommit: time.Now().Add(-40 * day)}, fadeDormant},
		{internal.Worktree{LastCommit: time.Now().Add(-40 * day), Dirty: 1}, fadeNone},
		{internal.Worktree{LastCommit: time.Now().Add(-40 * day), IsMain: true}, fadeNone},
		{internal.Worktree{LastCommit: time.Now().Add(-40 * day), Created: time.Now()}, fadeNone},
	} {
		if got := m.fade(tc.wt); got != tc.want {
			t.Errorf("%+v faded to %d, want %d", tc.wt, got, tc.want)
		}
	}
	if got := syncText(internal.Worktree{Branch: "x", Behind: 4}); got != mergedMark {
		t.Errorf("a merged branch's sync column says %q", got)
	}
}

// space labels the visible rows; a letter goes there and out, its capital
// only moves the cursor, and anything else just leaves the mode.
func TestJumpHints(t *testing.T) {
	press := func(m model, key string) (model, tea.Cmd) {
		next, cmd := m.Update(tea.KeyPressMsg{Code: []rune(key)[0], Text: key})
		return next.(model), cmd
	}
	m := newTestModel(t, 4, 80, 24)
	m.loading = false
	m.textInput.SetValue("feat")
	m.applyFilter()
	before := len(m.filtered)

	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	m = next.(model)
	if m.mode != modeJump {
		t.Fatalf("space did not enter jump mode (mode %d)", m.mode)
	}
	if !strings.Contains(plain(m.viewList()), "jump") {
		t.Error("jump mode does not say so")
	}
	if len(m.filtered) != before || m.query() != "feat" {
		t.Error("jump mode dropped the filter it was labelling")
	}

	moved, cmd := press(m, "S")
	if cmd != nil || moved.cursor != 1 || moved.mode != modeNormal {
		t.Errorf("S: cursor %d, mode %d, quit %v", moved.cursor, moved.mode, cmd != nil)
	}

	picked, cmd := press(m, "d")
	if cmd == nil || picked.selected != picked.filtered[2] {
		t.Errorf("d did not pick the third row: selected %d", picked.selected)
	}

	missed, cmd := press(m, "z")
	if cmd != nil || missed.mode != modeNormal || missed.selected != -1 {
		t.Error("a letter past the last row did something")
	}
}

// Confirming a delete starts the row dissolving; a list without the row ends
// it, and a failed removal brings the row back.
func TestDeleteDissolvesTheRow(t *testing.T) {
	m := newTestModel(t, 3, 80, 24)
	m.loading = false
	for i := range m.worktrees {
		m.worktrees[i].Path = fmt.Sprintf("/wt/%d", i)
	}
	m.cursor = 1
	wt := *m.selectedWorktree()
	m.mode = modeConfirmDelete
	m.deleteTarget = 1
	next, _ := m.handleDeleteKey(tea.KeyPressMsg{}, "enter")
	m = next.(model)
	if !m.dissolving[wt.Path] {
		t.Fatal("the confirmed row is not dissolving")
	}

	failed, _ := m.Update(worktreeRemovedMsg{err: errAny})
	if len(failed.(model).dissolving) != 0 {
		t.Error("a failed removal left the row dissolving")
	}

	m.setWorktrees(slices.Clone(m.worktrees))
	if !m.dissolving[wt.Path] {
		t.Error("a list still carrying the row stopped its dissolve")
	}
	var rest []internal.Worktree
	for _, w := range m.worktrees {
		if w.Path != wt.Path {
			rest = append(rest, w)
		}
	}
	m.setWorktrees(rest)
	if m.dissolving[wt.Path] {
		t.Error("a list without the row left it dissolving")
	}
}

// The create card completes local branches without a worktree and remote
// ones with no local stand-in, and what is typed decides what enter makes.
func TestCreateCompletesExistingBranches(t *testing.T) {
	wts := []internal.Worktree{{Branch: "main", IsMain: true}, {Branch: "busy"}}
	refs := createCandidates(wts,
		[]string{"main", "busy", "parked"},
		[]string{"origin/main", "origin/parked", "origin/pushed", "fork/pushed"})
	want := map[string]string{"parked": "", "pushed": "origin/pushed"}
	if len(refs) != len(want) || refs["parked"] != "" || refs["pushed"] != "origin/pushed" {
		t.Errorf("candidates %v, want %v", refs, want)
	}

	m := newTestModel(t, 2, 80, 24)
	m.loading = false
	next, _ := m.handleKey(tea.KeyPressMsg{Code: 'n', Text: "n"})
	next, _ = next.(model).Update(branchesMsg{local: []string{"parked"}, remote: []string{"origin/pushed"}})
	m = next.(model)
	for _, tc := range []struct {
		typed string
		want  createSource
	}{
		{"parked", createSource{existing: true}},
		{"pushed", createSource{existing: true, remoteRef: "origin/pushed"}},
		{"brand-new", createSource{base: m.createBase}},
	} {
		if got := m.createSourceFor(tc.typed); got != tc.want {
			t.Errorf("%q makes %+v, want %+v", tc.typed, got, tc.want)
		}
	}

	m.textInput.SetValue("pa")
	m.textInput.SetSuggestions(m.textInput.AvailableSuggestions())
	if !strings.Contains(plain(m.renderCreateCard(80)), "parked") {
		t.Error("the card does not offer the completion")
	}

	// Leaving the card leaves search completing nothing.
	next, _ = m.handleCreateKey(tea.KeyPressMsg{}, "esc")
	m = next.(model)
	if m.textInput.ShowSuggestions || len(m.textInput.AvailableSuggestions()) != 0 {
		t.Error("the branch names outlived the create card")
	}
}

// A query found whole late in a name outranks the same runes scattered with
// the first two at the front of another: being early should not be worth
// more than being the thing typed.
func TestWholeRunOutranksAnEarlyScatter(t *testing.T) {
	m := newTestModel(t, 2, 80, 24)
	m.worktrees = []internal.Worktree{
		{Branch: "sec-audit-fe-09-striga-onboarding", Path: "/a", DisplayPath: "~/a"},
		{Branch: "BR-22611-airfill-signup-seon", Path: "/b", DisplayPath: "~/b"},
	}
	m.textInput.SetValue("seon")
	m.lastQuery = "sentinel"
	m.applyFilter()
	if got := m.worktrees[m.filtered[0]].Branch; got != "BR-22611-airfill-signup-seon" {
		t.Errorf("seon ranked %q first", got)
	}
}
