package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/trebaud/mori/v2/internal"
	"github.com/trebaud/mori/v2/internal/git"
)

// View is the Elm view function — model in, string out. The base layer is
// always the worktree list (or the help screen); prompts float on top of it.
func (m model) View() tea.View {
	if m.width > 0 && (m.width < minViewWidth || m.height < minViewHeight) {
		return decorate(tea.NewView(m.viewTooSmall()))
	}

	// Below splitMinWidth this is the whole layout and it stops growing at
	// maxContentWidth, because past that a branch name and its age drift to
	// opposite ends of the screen with a void between them. Above it, the
	// spare columns go to a pane instead of into that void.
	width := m.contentWidth()

	base := m.viewList()
	if m.showHelp {
		base = m.viewHelp()
		width = m.helpWidth()
	}

	out := base
	switch m.mode {
	case modeCreate:
		out = overlay(base, m.renderCreateCard(width), width)
	case modeCreating:
		out = overlay(base, m.renderCreatingCard(width), width)
	case modeConfirmDelete:
		out = overlay(base, m.renderDeleteCard(width), width)
	case modeDetail:
		out = overlay(base, m.renderDetailCard(width), width)
	case modePrune:
		out = overlay(base, m.renderPruneCard(width), width)
	}

	return decorate(tea.NewView(out))
}

// decorate sets what every frame of the UI asks of the terminal. Focus
// reporting is the one that matters: a window nobody is looking at does not
// need a git query every fifteen seconds. Terminals that do not report it
// simply never send a BlurMsg, and mori keeps polling as it always did.
func decorate(v tea.View) tea.View {
	v.AltScreen = true
	v.ReportFocus = true
	// Cell motion, not all motion: mori wants clicks and the wheel, and has
	// nothing to do with a bare mouse move.
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

func (m model) viewTooSmall() string {
	msg := fmt.Sprintf("terminal too small (%d×%d) — need at least %d×%d",
		m.width, m.height, minViewWidth, minViewHeight)
	if m.height < 2 {
		return msg
	}
	return strings.Repeat("\n", (m.height-1)/2) + " " + mutedStyle.Render(msg)
}

// --- Base layout ---

func (m model) viewList() string {
	listW := m.listWidth()

	// A blank line under the brand, then the column labels: the labels are
	// the only separator the list needs, and they earn their row by naming
	// what each column of glyphs and numbers means.
	header := ""
	if len(m.filtered) > 0 {
		header = m.renderColumnHeader(m.rowColumns(listW))
	}
	body := append([]string{header}, m.renderRows(listW)...)

	// The top bar and the footer span both columns; only the list and the
	// pane sit side by side.
	if m.splitView() {
		body = joinColumns(body, m.renderPane(m.paneWidth(), len(body)), listW)
	} else {
		body = m.tuckDivergence(body, listW)
	}

	lines := []string{"", m.renderTopBar(m.contentWidth()), ""}
	lines = append(lines, body...)
	if !m.splitView() {
		lines = append(lines, m.renderSelectedPath(listW))
	}
	lines = append(lines, m.renderStatusLine(), m.renderFooter(m.contentWidth()))
	return strings.Join(lines, "\n")
}

// tuckDivergence gives the one-column layout a little of what the pane would
// have said. A short list leaves rows empty under it; when there are enough
// of them, the selected worktree's divergence graph sits in the last ones,
// just over its path, with a blank row between it and the list. A list long
// enough to need those rows keeps them, and the layout never moves.
func (m model) tuckDivergence(body []string, width int) []string {
	wt := m.selectedWorktree()
	if wt == nil {
		return body
	}
	graph := divergenceLines(*wt, m.baseBranch, width)
	if graph == nil {
		return body
	}
	blank := 0
	for i := len(body) - 1; i >= 0 && body[i] == ""; i-- {
		blank++
	}
	if blank < len(graph)+1 {
		return body
	}
	return append(body[:len(body)-len(graph):len(body)-len(graph)], graph...)
}

// joinColumns sets the pane beside the list, line for line. The list has
// already been padded to listW by the row renderer; the header and the empty
// state have not, so every line is padded again here.
func joinColumns(left, right []string, listW int) []string {
	out := make([]string, 0, max(len(left), len(right)))
	gap := strings.Repeat(" ", paneGap)
	for i := 0; i < max(len(left), len(right)); i++ {
		var l, r string
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		out = append(out, padRight(l, listW)+gap+r)
	}
	return out
}

// renderSelectedPath is the one-column layout's home for the full path of the
// worktree under the cursor. It sits at a fixed row above the status line —
// under the row it belongs to, it moved every line below the cursor by one on
// every keypress, and the list rippled as you scrolled.
func (m model) renderSelectedPath(width int) string {
	wt := m.selectedWorktree()
	if wt == nil {
		return ""
	}
	path := truncate(wt.DisplayPath, max(0, width-2))
	// A query that hit the path and not the branch left the row with nothing
	// lit at all, which read as a filter that had stopped working. Mark it
	// here, where the path actually is.
	return " " + highlightQuery(path, m.query(), pathStyle, markMatch(pathStyle))
}

// brand is the wordmark. The asterism is three marks in a clearing — a very
// small forest, which is what "mori" means and what a set of worktrees is.
const brand = "⁂ mori"

func (m model) renderTopBar(width int) string {
	// The brand, two spaces, and the line's own margins are fixed overhead.
	label := truncate(m.repoLabel, max(0, width-lipgloss.Width(brand)-4))
	left := brandStyle.Render(brand) + "  " + mutedStyle.Render(label)

	n := len(m.filtered)
	summary := fmt.Sprintf("%d worktrees", n)
	if n == 1 {
		summary = "1 worktree"
	}
	right := mutedStyle.Render(summary)
	if d := m.dirtyCount(); d > 0 {
		right += mutedStyle.Render(" · ") + dirtyStyle.Render(fmt.Sprintf("%d dirty", d))
	}
	// The sparkline is decoration over the counts, so it is the part that
	// goes when the bar is short of room.
	if spark := sparkline(m.activity); spark != "" &&
		lipgloss.Width(left)+lipgloss.Width(spark)+2+lipgloss.Width(right)+1 <= width-2 {
		right = spark + "  " + right
	}

	return padBetween(left, right, width)
}

// sparkLevels are the eight heights a sparkline cell can take.
var sparkLevels = []rune("▁▂▃▄▅▆▇█")

// sparkline draws commits per day, oldest first, as one cell a day scaled to
// the busiest. A quiet day is the bottom step, dimmed; any commit at all is
// at least the second, so one commit never looks like none.
func sparkline(days []int) string {
	most := 0
	for _, n := range days {
		most = max(most, n)
	}
	if most == 0 {
		return ""
	}
	var b strings.Builder
	for _, n := range days {
		if n == 0 {
			b.WriteString(dimStyle.Render(string(sparkLevels[0])))
			continue
		}
		level := 1 + n*(len(sparkLevels)-2)/most
		b.WriteString(brandStyle.Render(string(sparkLevels[level])))
	}
	return b.String()
}

// renderRows renders the scrolling viewport of worktree rows, padded to a
// fixed height so the footer never shifts as worktrees come and go. Every
// worktree is exactly one line, selected or not.
func (m model) renderRows(width int) []string {
	height := m.listHeight()
	var lines []string

	if len(m.filtered) == 0 {
		lines = append(lines, m.renderEmpty(width, height)...)
	} else {
		cols := m.rowColumns(width)
		end := min(m.scrollOffset+m.visibleRows(), len(m.filtered))
		for i := m.scrollOffset; i < end; i++ {
			lines = append(lines, m.renderRow(i, width, cols))
		}
		if hint := scrollHint(m.scrollOffset, len(m.filtered)-end); hint != "" {
			lines = append(lines, "  "+columnStyle.Render(hint))
		}
	}

	for len(lines) < height {
		lines = append(lines, "")
	}
	return lines[:height]
}

// scrollHint describes off-screen worktrees above and below the viewport.
func scrollHint(above, below int) string {
	var parts []string
	if above > 0 {
		parts = append(parts, fmt.Sprintf("↑ %d above", above))
	}
	if below > 0 {
		parts = append(parts, fmt.Sprintf("↓ %d below", below))
	}
	return strings.Join(parts, " · ")
}

// renderEmpty draws the empty state centered across the list area and a third
// of the way down it, where the eye already is rather than pinned under the
// header. Nothing to list means nothing else to align to, so this is the one
// place the layout leaves its columns behind.
func (m model) renderEmpty(width, height int) []string {
	mark := brandStyle.Render("⁂")
	msg, hint := "this clearing is empty", []keyHint{{key: "n", label: "plant a worktree"}}
	switch {
	case m.loading:
		// Nothing is known yet — not that there is nothing. Saying the
		// clearing is empty before looking would be a lie half the time.
		mark = brandStyle.Render(forestFrames[m.animFrame%len(forestFrames)])
		msg, hint = "counting the trees…", nil
	case m.query() != "":
		mark = mutedStyle.Render("∅")
		msg = "nothing grows under “" + truncate(m.query(), max(8, width-24)) + "”"
		hint = []keyHint{{key: "esc", label: "clear the filter"}}
	}

	block := []string{mark, "", mutedStyle.Render(msg)}
	if hint != nil {
		block = append(block, "", renderHints(hint))
	}

	lines := make([]string, 0, height)
	for i := 0; i < max(0, (height-len(block))/3); i++ {
		lines = append(lines, "")
	}
	for _, ln := range block {
		lines = append(lines, center(ln, width))
	}
	return lines
}

// --- Rows ---

// rowPalette is the style set one row draws with. Selection is carried by the
// caret in the gutter and by the branch name taking the accent — the other
// columns read the same selected or not, so a moving cursor never repaints
// half the list.
type rowPalette struct {
	name, meta, head, dirty, clean lipgloss.Style
	nameMatch                      lipgloss.Style
}

func newRowPalette(selected bool) rowPalette {
	p := rowPalette{
		name:  textStyle,
		meta:  mutedStyle,
		head:  dimStyle,
		dirty: dirtyStyle,
		clean: cleanStyle,
	}
	if selected {
		p.name = selectedStyle
	}
	p.nameMatch = markMatch(p.name)
	return p
}

// rowColumns holds the width of each column. A zero width hides the column:
// a narrow terminal sheds the commit subject first, then the ahead/behind
// counts, then the age, rather than squeezing the branch name down to nothing.
type rowColumns struct {
	branch, state, sync, age, subject int
	slack                             int // spare columns, held after the branch
}

// minBranchWidth is the narrowest a branch column may get before the row
// starts dropping columns to its right.
const minBranchWidth = 18

// minSubjectWidth is the least a commit subject can be given and still say
// something. Under it the column is dropped and the row keeps the width.
const minSubjectWidth = 24

// Column labels. They are measured into the column widths alongside the
// content, so a label never gets truncated by the rows beneath it.
const (
	labelBranch  = "branch"
	labelChanges = "changes"
	labelSync    = "sync"
	// The age is the worktree's, not the commit's — which is worth spelling
	// out now that the column beside it carries a commit.
	labelAge     = "created"
	labelSubject = "last commit"
)

// fixedWidth is what every column except the branch costs, gaps included.
func (c rowColumns) fixedWidth() int {
	w := 0
	for _, col := range []struct{ gap, width int }{
		{1, c.state}, {1, c.sync}, {2, c.age}, {2, c.subject},
	} {
		if col.width > 0 {
			w += col.gap + col.width
		}
	}
	return w
}

// rowColumns measures the columns against every worktree on show, not just
// the visible slice, so they stay put while the list scrolls.
//
// The branch takes only the width it needs. What is left over goes to the
// commit subject, which is the column that can use it — a sentence reads
// better long. When there is not enough left for a subject worth reading, the
// spare columns are held as slack after the branch instead, which pushes the
// remaining columns against the right edge as one block rather than leaving
// them adrift in the middle.
func (m model) rowColumns(width int) rowColumns {
	c := rowColumns{
		state:   len(labelChanges),
		sync:    len(labelSync),
		age:     len(labelAge),
		subject: minSubjectWidth,
	}
	natural := len(labelBranch)
	for _, i := range m.filtered {
		wt := m.worktrees[i]
		natural = max(natural, lipgloss.Width(m.rowLabel(wt)))
		c.state = max(c.state, lipgloss.Width(gitStateText(wt)))
		c.sync = max(c.sync, lipgloss.Width(syncText(wt)))
		c.age = max(c.age, lipgloss.Width(relativeTime(wt.Age())))
	}

	// The bar costs 2 columns and the row keeps a 1-column right margin.
	avail := func() int { return width - 3 - c.fixedWidth() }
	for _, drop := range []*int{&c.subject, &c.sync, &c.age} {
		if avail() >= minBranchWidth {
			break
		}
		*drop = 0
	}
	c.branch = max(6, min(natural, avail()))

	// Hand the leftovers to the subject if it is still standing, otherwise
	// hold them after the branch.
	if spare := avail() - c.branch; c.subject > 0 {
		c.subject += max(0, spare)
	} else {
		c.slack = max(0, spare)
	}
	return c
}

// renderColumnHeader labels the grid. It is built from the same cells as a
// worktree row — same widths, same gaps, same alignment — so the labels sit
// exactly over the values they name.
func (m model) renderColumnHeader(c rowColumns) string {
	row := cell(labelBranch, c.branch, gutterWidth, false, columnStyle)
	row += cell(labelChanges, c.state, 1+c.slack, true, columnStyle)
	row += cell(labelSync, c.sync, 1, true, columnStyle)
	row += cell(labelAge, c.age, 2, true, columnStyle)
	row += cell(labelSubject, c.subject, 2, false, columnStyle)
	return row
}

// hereGlyph marks the worktree mori was launched from; mainGlyph marks the
// main working tree, which is in the list but is not one of the disposable
// directories around it — `d` will not take it.
const (
	hereGlyph = "◆"
	mainGlyph = "⌂"
)

// rowLabel is what the branch column shows for a worktree. The glyphs go in
// front of the name rather than in the gutter, which belongs to the cursor —
// and they are measured into the column width with everything else, so a
// marked row still lines up.
func (m model) rowLabel(wt internal.Worktree) string {
	switch {
	case m.isHere(wt):
		return hereGlyph + " " + wt.Label()
	case wt.IsMain:
		return mainGlyph + " " + wt.Label()
	case m.archived[wt.Branch]:
		return "◌ " + wt.Label()
	}
	return wt.Label()
}

// gitStateText and syncText are the plain forms of the two git columns. The
// columns are measured on these, then rendered from them.
//
// A clean worktree is the common case and the uninteresting one, so it says
// so with a single dot: the eye should catch the rows carrying work, not read
// the word "clean" five times on the way down.
func gitStateText(wt internal.Worktree) string {
	if wt.Dirty == internal.DirtyUnknown {
		return "…"
	}
	if wt.Dirty > 0 {
		return fmt.Sprintf("● %d", wt.Dirty)
	}
	return "·"
}

func syncText(wt internal.Worktree) string {
	switch {
	case wt.Merged():
		// Behind, but with nothing of its own: the count is not the news.
		return mergedMark
	case wt.Ahead > 0 && wt.Behind > 0:
		return fmt.Sprintf("↑%d ↓%d", wt.Ahead, wt.Behind)
	case wt.Ahead > 0:
		return fmt.Sprintf("↑%d", wt.Ahead)
	case wt.Behind > 0:
		return fmt.Sprintf("↓%d", wt.Behind)
	}
	return ""
}

// syncStyled draws what syncText measures, picking the behind count out of
// the muted run around it. Being behind is the one thing on a row that is
// about work someone else did, and the one thing you can act on without
// opening the worktree.
func syncStyled(wt internal.Worktree, base lipgloss.Style) string {
	if wt.Merged() {
		return successStyle.Render(mergedMark)
	}
	ahead := base.Render(fmt.Sprintf("↑%d", wt.Ahead))
	behind := behindStyle.Render(fmt.Sprintf("↓%d", wt.Behind))
	switch {
	case wt.Ahead > 0 && wt.Behind > 0:
		return ahead + " " + behind
	case wt.Ahead > 0:
		return ahead
	case wt.Behind > 0:
		return behind
	}
	return ""
}

// mergedMark stands in the sync column for a branch with nothing left that
// the base does not have.
const mergedMark = "✓ merged"

// A worktree nobody has touched in a while fades: first muted, then faint.
// The list keeps its order — fading is not sorting — but the eye skips the
// rows that have gone quiet and lands on the ones in use. Work in progress
// never fades, and neither does the main worktree or the one you are in.
const (
	idleAfter    = 14 * 24 * time.Hour
	dormantAfter = 30 * 24 * time.Hour
)

type fadeLevel int

const (
	fadeNone fadeLevel = iota
	fadeIdle
	fadeDormant
)

func (m model) fade(wt internal.Worktree) fadeLevel {
	if wt.IsMain || m.isHere(wt) || wt.Dirty > 0 {
		return fadeNone
	}
	switch age := time.Since(wt.LastActive()); {
	case wt.LastActive().IsZero():
		return fadeNone
	case age > dormantAfter:
		return fadeDormant
	case age > idleAfter:
		return fadeIdle
	}
	return fadeNone
}

// cursorGlyph marks the selected row, and gutterWidth is the column it and
// the header's leading gap both reserve for it.
const (
	cursorGlyph = ">"
	gutterWidth = 2
)

// renderRow draws one worktree as a row of aligned columns:
//
//	> feat/parser          ● 3  ↑2   12m  size the pane's columns instead of…
//
// One line, always. The full path lives at a fixed spot below the list, or in
// the side pane — anywhere but here, where it used to push every row beneath
// the cursor down a line and back again as the selection moved.
func (m model) renderRow(idx, width int, c rowColumns) string {
	wt := m.worktrees[m.filtered[idx]]
	selected := idx == m.cursor
	p := newRowPalette(selected)
	// The cursor brings a faded row back to full strength: it is the one
	// being read.
	if !selected {
		switch m.fade(wt) {
		case fadeIdle:
			p.name = mutedStyle
		case fadeDormant:
			p.name, p.meta, p.head = dimStyle.Foreground(colMuted), dimStyle, dimStyle
		}
		p.nameMatch = markMatch(p.name)
	}

	gutter := strings.Repeat(" ", gutterWidth)
	if selected {
		gutter = cursorStyle.Render(cursorGlyph) + strings.Repeat(" ", gutterWidth-1)
	}
	if m.mode == modeJump {
		// The labels take the gutter, and everything else steps back so the
		// eye goes letter, name, letter, name down the list.
		gutter = strings.Repeat(" ", gutterWidth)
		if i := idx - m.scrollOffset; i < len(jumpKeys) {
			gutter = jumpStyle.Render(jumpKeys[i:i+1]) + strings.Repeat(" ", gutterWidth-1)
		}
		p = rowPalette{name: textStyle, meta: dimStyle, head: dimStyle, dirty: dimStyle, clean: dimStyle}
		p.nameMatch = markMatch(p.name)
	}

	label := truncate(m.rowLabel(wt), c.branch)
	name := highlightQuery(label, m.query(), p.name, p.nameMatch)
	if m.sweepBranch != "" && wt.Branch == m.sweepBranch {
		name = renderSweep(label, m.sweepFrame, p.name)
	}
	row := gutter + name + strings.Repeat(" ", c.branch-lipgloss.Width(label))

	stateStyle := p.clean
	if wt.Dirty > 0 {
		stateStyle = p.dirty
	}
	row += cell(gitStateText(wt), c.state, 1+c.slack, true, stateStyle)
	row += styledCell(syncText(wt), syncStyled(wt, p.meta), c.sync, 1, true)
	row += cell(relativeTime(wt.Age()), c.age, 2, true, p.meta)
	row += cell(wt.Subject, c.subject, 2, false, p.head)

	if m.dissolving[wt.Path] {
		return padRight(dissolveRow(ansi.Strip(row), m.dissolveFrame), width)
	}
	return padRight(row, width)
}

// dissolveStages is what a cell of a removed row passes through on its way
// out: shade glyphs thinning to a dot, then nothing.
var dissolveStages = []string{"▓", "▒", "░", "·", " "}

// dissolveRow breaks a row up at the given frame. Each cell starts on a
// schedule that runs left to right with a little jitter, so the row goes as a
// ragged wave rather than a wipe — and, by the last frame, entirely. The
// gutter is kept: the caret should not dissolve with the row it points at.
func dissolveRow(row string, frame int) string {
	runes := []rune(row)
	n := max(1, len(runes))
	var b strings.Builder
	b.WriteString(string(runes[:min(gutterWidth, len(runes))]))
	for i := gutterWidth; i < len(runes); i++ {
		r := runes[i]
		stage := frame - (i*6/n + i*7%3)
		switch {
		case r == ' ':
			b.WriteRune(' ')
		case stage < 0:
			b.WriteString(dimStyle.Render(string(r)))
		case stage >= len(dissolveStages):
			b.WriteRune(' ')
		default:
			b.WriteString(mutedStyle.Render(dissolveStages[stage]))
		}
	}
	return b.String()
}

// renderSweep draws the one-pass highlight over a freshly created worktree's
// name: a window of sweepWindow columns, lit in the match style, travelling
// from just before the name to just past it over sweepFrames steps. The step
// is derived from the name's length rather than fixed, so a long branch and a
// short one take the same moment to settle.
func renderSweep(label string, frame int, base lipgloss.Style) string {
	runes := []rune(label)
	span := len(runes) + sweepWindow
	start := frame*span/sweepFrames - sweepWindow

	lo, hi := max(0, start), min(len(runes), start+sweepWindow)
	if lo >= hi {
		return base.Render(label)
	}
	return base.Render(string(runes[:lo])) +
		markMatch(base).Render(string(runes[lo:hi])) +
		base.Render(string(runes[hi:]))
}

// renderStatusLine is the single row between the list and the footer. It holds
// the search prompt while filtering, and transient status messages otherwise.
func (m model) renderStatusLine() string {
	if m.mode == modeSearch {
		return " " + titleStyle.Render("/") + " " + m.textInput.View()
	}
	if m.mode == modeJump {
		return " " + jumpStyle.Render("jump") + "  " + mutedStyle.Render("press a row's letter")
	}
	if m.statusMsg == nil || time.Now().After(m.statusMsg.expires) {
		return ""
	}
	switch {
	case m.statusMsg.isLoading:
		return " " + successStyle.Render(m.spinner()) + " " + mutedStyle.Render(m.statusMsg.text)
	case m.statusMsg.isError:
		return " " + errorStyle.Render("✗ "+m.statusMsg.text)
	default:
		return " " + successStyle.Render("✓ "+m.statusMsg.text)
	}
}

// footerHints is the footer's key row for the current state. It lists only
// what is actionable right now: no [enter] cd with nothing to cd into, and
// [esc] clear filter only while a filter is narrowing the list.
func (m model) footerHints() []keyHint {
	hints := []keyHint{}
	if len(m.filtered) > 0 {
		// The primary verb leads: enter is what the whole session is for.
		hints = append(hints, keyHint{key: "enter", label: "cd"})
		hints = append(hints, keyHint{key: "y", label: "copy path", prio: 1})
		hints = append(hints, keyHint{key: "space", label: "jump", prio: 2})
	}
	hints = append(hints, keyHint{key: "n", label: "new"})
	if len(m.filtered) > 0 {
		hints = append(hints, keyHint{key: "d", label: "delete", prio: 1})
		detail := keyHint{key: "i", label: "details", prio: 2}
		if m.width >= splitMinWidth {
			detail.label = "fold pane"
			if !m.paneOpen {
				detail.label = "show pane"
			}
		}
		hints = append(hints, detail)
		if wt := m.selectedWorktree(); wt != nil && m.archived[wt.Branch] {
			hints = append(hints, keyHint{key: "x", label: "unarchive", prio: 3})
		}
	}
	if len(m.undo) > 0 {
		hints = append(hints, keyHint{key: "u", label: "undo delete", prio: 1})
	} else if n := len(m.pruneCandidates()); n > 0 && !m.loading {
		// Offered only when there is something to offer, which is also what
		// makes the key worth learning.
		hints = append(hints, keyHint{key: "P", label: fmt.Sprintf("prune %d", n), prio: 2})
	}
	if m.query() != "" {
		hints = append(hints, keyHint{key: "esc", label: "clear filter"})
	} else if len(m.filtered) > 0 {
		hints = append(hints, keyHint{key: "/", label: "filter", prio: 2})
	}
	return append(hints, keyHint{key: "?", label: "help"}, keyHint{key: "q", label: "quit"})
}

func (m model) renderFooter(width int) string {
	if m.mode == modeJump {
		return " " + renderHints(fitHints(width-2, []keyHint{
			{key: "a–z", label: "cd"},
			{key: "A–Z", label: "select"},
			{key: "esc", label: "cancel"},
		}))
	}
	if m.mode == modeSearch {
		return " " + renderHints(fitHints(width-2, []keyHint{
			{key: "enter", label: "apply"},
			{key: "esc", label: "clear"},
			{key: "↑/↓", label: "navigate", prio: 1},
		}))
	}

	// padBetween keeps a one-column margin each side and a one-column gap
	// before whatever sits on the right, so the hint row gets width-3.
	left := renderHints(fitHints(width-3, m.footerHints()))

	var indicators []string
	if m.sortMode != internal.SortCreated {
		indicators = append(indicators, mutedStyle.Render("sort ")+textStyle.Render(m.sortMode.String()))
	}
	if m.showArchive {
		indicators = append(indicators, mutedStyle.Render("archived"))
	}
	return padBetween(left, strings.Join(indicators, mutedStyle.Render("  ·  ")), width)
}

// --- Floating cards ---

// createCardMaxWidth caps the "new worktree" card; the text input is sized
// against it in syncInputWidth.
const createCardMaxWidth = 64

// cardWidth clamps an overlay card to a comfortable reading width.
func cardWidth(width, maxW int) int {
	w := width - 8
	if w > maxW {
		w = maxW
	}
	if w < 32 {
		w = 32
	}
	return w
}

func (m model) renderCreateCard(width int) string {
	w := cardWidth(width, createCardMaxWidth)
	name := strings.TrimSpace(m.textInput.Value())
	src := m.createSourceFor(name)

	var c strings.Builder
	c.WriteString("\n")
	// bubbles pads the input to its width without counting the ghost of a
	// completion, so cut it back to the card's: the cut only ever takes
	// padding, since the input is sized to fit.
	c.WriteString(" " + titleStyle.Render("❯") + "  " + ansi.Truncate(m.textInput.View(), w-6, "") + "\n\n")
	base := m.createBase
	if base == "" {
		base = m.baseBranch
	}
	// What enter will do, in words, before it does it: the same name means
	// three different git commands depending on what already exists.
	switch {
	case src.remoteRef != "":
		c.WriteString(" " + dimStyle.Render("tracks ") + mutedStyle.Render(src.remoteRef) + "\n")
	case src.existing:
		c.WriteString(" " + dimStyle.Render("checks out the existing branch") + "\n")
	default:
		c.WriteString(" " + dimStyle.Render("branches off ") + mutedStyle.Render(base) + "\n")
	}
	// Wrapped, not truncated: on a narrow card this note grows a line rather
	// than trailing off mid-sentence.
	note, noteStyle := "leave it empty and mori will name it for you", dimStyle
	if n := len(m.createRefs); n > 0 && name == "" {
		note = fmt.Sprintf("leave it empty for a fresh name, or type to complete %d existing %s", n, plural(n, "branch", "branches"))
	}
	problem := m.branchProblem(name)
	if problem != "" {
		note, noteStyle = "⚠ "+problem, warnStyle
	}
	if !src.existing || problem != "" {
		for _, ln := range wrapText(note, w-3) {
			c.WriteString(" " + noteStyle.Render(ln) + "\n")
		}
	}
	c.WriteString(m.renderCreateSuggestions(w - 4))
	c.WriteString("\n")

	verb := "create"
	if src.existing {
		verb = "check out"
	}
	hints := []keyHint{{key: "enter", label: verb}}
	if problem != "" {
		// Nothing to press but escape until the name is a name.
		hints = nil
	}
	if m.completing() {
		hints = append(hints, keyHint{key: "→", label: "complete", prio: 1}, keyHint{key: "↑↓", label: "pick", prio: 3})
	}
	// The toggle is only worth naming when there is another base to toggle
	// to, and a base only matters to a new branch.
	if wt := m.selectedWorktree(); !src.existing && wt != nil && wt.Branch != "" && wt.Branch != m.baseBranch {
		other := wt.Branch
		if base == other {
			other = m.baseBranch
		}
		hints = append(hints, keyHint{key: "tab", label: "off " + truncate(other, 20), prio: 2})
	}
	hints = append(hints, keyHint{key: "esc", label: "cancel"})
	c.WriteString(" " + renderHints(fitHints(w-4, hints)) + "\n")

	return renderFrame(c.String(), w, "new worktree")
}

// createSuggestionRows is how many completions the card lists under the
// input. The ghost text shows the current one; the list shows what ↑↓ reach.
const createSuggestionRows = 4

// renderCreateSuggestions lists the completions for what has been typed,
// the current one marked, each tagged with where it would come from. A name
// typed out in full has nothing left to suggest and lists nothing.
func (m model) renderCreateSuggestions(innerW int) string {
	if !m.completing() {
		return ""
	}
	matched := m.textInput.MatchedSuggestions()
	cur := m.textInput.CurrentSuggestionIndex()
	start := min(max(0, cur-createSuggestionRows+1), max(0, len(matched)-createSuggestionRows))

	var b strings.Builder
	b.WriteString("\n")
	for i := start; i < min(len(matched), start+createSuggestionRows); i++ {
		tag := "local"
		if ref := m.createRefs[matched[i]]; ref != "" {
			tag, _, _ = strings.Cut(ref, "/")
		}
		caret, st := "  ", mutedStyle
		if i == cur {
			caret, st = cursorStyle.Render("›")+" ", textStyle
		}
		nameW := max(4, innerW-3-len(tag)-2)
		b.WriteString(" " + caret + st.Render(padRight(truncate(matched[i], nameW), nameW)) +
			"  " + dimStyle.Render(tag) + "\n")
	}
	if more := len(matched) - createSuggestionRows; more > 0 {
		b.WriteString("   " + dimStyle.Render(fmt.Sprintf("%d more", more)) + "\n")
	}
	return b.String()
}

// completing reports whether the create card has anything left to complete:
// a name typed out in full still matches itself, and that is not a
// suggestion.
func (m model) completing() bool {
	matched := m.textInput.MatchedSuggestions()
	return len(matched) > 1 || (len(matched) == 1 && matched[0] != m.textInput.Value())
}

// plural picks the noun for n.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// forestFrames grow the brand's asterism from a single dot and back while
// the first list is out: a clearing filling in, which is what the screen is
// about to do.
var forestFrames = []string{"·", "⁚", "⁖", "⁘", "⁙", "⁂", "⁂", "⁂", "⁙", "⁘", "⁖", "⁚"}

// spinnerFrames are braille dots used to animate anything in flight.
var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// spinner is the current frame. Everything that spins spins together.
func (m model) spinner() string {
	return spinnerFrames[m.animFrame%len(spinnerFrames)]
}

// failedStepOutputLines is how much of a failing step's output the card
// shows. The tail, not the head: a build log says what went wrong last.
const failedStepOutputLines = 8

func (m model) renderCreatingCard(width int) string {
	w := cardWidth(width, 88)
	cmdW := w - 6

	var c strings.Builder
	c.WriteString("\n")
	c.WriteString(" " + mutedStyle.Render("creating ") + textStyle.Render(m.creatingBranch) + "\n\n")

	spin := m.spinner()
	for _, step := range m.creatingSteps {
		var glyph string
		nameStyle := mutedStyle
		switch step.state {
		case stepRunning:
			glyph = successStyle.Render(spin)
			nameStyle = textStyle.Bold(true)
		case stepSucceeded:
			glyph = successStyle.Render("✓")
		case stepFailed:
			glyph = errorStyle.Render("✗")
			nameStyle = errorStyle
		default:
			glyph = dimStyle.Render("·")
		}
		c.WriteString(" " + glyph + " " + nameStyle.Render(step.name) + "\n")
		c.WriteString("   " + dimStyle.Render(truncate(step.cmd, cmdW)) + "\n")
		for _, ln := range tailLines(step.output, m.outputBudget()) {
			c.WriteString("   " + mutedStyle.Render(truncate(ln, cmdW)) + "\n")
		}
	}
	c.WriteString("\n")

	// While the steps run there is no way out but ctrl+c, so the card says
	// nothing. Once one has failed the card is a report, and it says how to
	// put it down.
	if m.creatingDone {
		c.WriteString(" " + renderHints([]keyHint{{key: "esc", label: "dismiss"}}) + "\n")
	}

	return renderFrame(c.String(), w, "new worktree")
}

// outputBudget is how many lines of a failed step the card can afford. The
// compositor clips whatever hangs past the bottom of the terminal, border and
// all, so the card sizes its one growable part rather than trusting the room
// is there.
func (m model) outputBudget() int {
	if m.height <= 0 {
		return failedStepOutputLines
	}
	// The card's fixed parts: two border rows, the heading and the blank
	// lines around it, the dismiss row, and two lines per step.
	spare := m.height - 8 - 2*len(m.creatingSteps)
	return min(failedStepOutputLines, max(2, spare))
}

// tailLines is the last n lines of s, or none when s is empty.
func tailLines(s string, n int) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

func (m model) renderDeleteCard(width int) string {
	w := cardWidth(width, createCardMaxWidth)
	if m.deleteTarget >= len(m.filtered) {
		return renderFrame("\n "+mutedStyle.Render("nothing to delete")+"\n", w, "delete worktree")
	}
	wt := m.worktrees[m.filtered[m.deleteTarget]]

	var c strings.Builder
	c.WriteString("\n")
	c.WriteString(" " + textStyle.Render("remove ") + selectedStyle.Render(wt.Label()) + textStyle.Render("?") + "\n")
	c.WriteString(" " + mutedStyle.Render(truncate(wt.DisplayPath, w-4)) + "\n\n")

	if wt.Dirty > 0 {
		noun := "files"
		if wt.Dirty == 1 {
			noun = "file"
		}
		for _, ln := range wrapText(fmt.Sprintf("⚠ %d uncommitted %s will be lost — u cannot bring those back", wt.Dirty, noun), w-4) {
			c.WriteString(" " + warnStyle.Render(ln) + "\n")
		}
		c.WriteString("\n")
	}
	if wt.Ahead > 0 {
		for _, ln := range wrapText(fmt.Sprintf("⚠ %d commit(s) not on %s", wt.Ahead, m.baseBranch), w-4) {
			c.WriteString(" " + warnStyle.Render(ln) + "\n")
		}
		c.WriteString("\n")
	}

	// A clean worktree is a checkout away from coming back, so enter is
	// enough. A dirty one asks for the name: the pause is the point.
	hints := []keyHint{{key: "enter", label: "delete"}, {key: "esc", label: "cancel"}}
	if m.deleteNeedsName {
		c.WriteString(" " + titleStyle.Render("❯") + "  " + m.textInput.View() + "\n\n")
		if strings.TrimSpace(m.textInput.Value()) != wt.Label() {
			hints = []keyHint{{key: "esc", label: "cancel"}}
		}
	}
	c.WriteString(" " + renderHints(hints) + "\n")

	return renderFrame(c.String(), w, "delete worktree")
}

// renderPruneCard lists the worktrees that can go, each with why: merged, or
// idle. The window scrolls with the cursor on a list longer than the card.
func (m model) renderPruneCard(width int) string {
	w := cardWidth(width, createCardMaxWidth)
	innerW := w - 4

	nameW, ageW := 0, 0
	checked := 0
	for _, it := range m.pruneItems {
		nameW = max(nameW, lipgloss.Width(it.wt.Label()))
		ageW = max(ageW, lipgloss.Width(relativeTime(it.wt.LastActive())))
		if it.checked {
			checked++
		}
	}
	// Caret and gap, box and gap, the reason, its gap and the age.
	const reasonW = len(mergedMark)
	nameW = max(6, min(nameW, innerW-4-reasonW-2-ageW-2))

	// The card's own lines around the list: blank, note, blank, …, blank,
	// hints, blank, and the two borders; and a line off the terminal edge.
	rows := len(m.pruneItems)
	if m.height > 0 {
		rows = max(1, min(rows, m.height-10))
	}
	start := min(max(0, m.pruneCursor-rows+1), max(0, len(m.pruneItems)-rows))

	var c strings.Builder
	c.WriteString("\n " + mutedStyle.Render("clean worktrees with nothing the base lacks, or long idle") + "\n\n")
	for i := start; i < min(len(m.pruneItems), start+rows); i++ {
		it := m.pruneItems[i]
		caret, name := "  ", textStyle
		if i == m.pruneCursor {
			caret, name = cursorStyle.Render(cursorGlyph)+" ", selectedStyle
		}
		box := dimStyle.Render("□")
		if it.checked {
			box = titleStyle.Render("■")
		}
		reason := mutedStyle.Render(padRight("idle", reasonW))
		if it.wt.Merged() {
			reason = successStyle.Render(mergedMark)
		}
		age := relativeTime(it.wt.LastActive())
		c.WriteString(" " + caret + box + " " + name.Render(padRight(truncate(it.wt.Label(), nameW), nameW)) +
			"  " + reason + "  " + mutedStyle.Render(padLeft(age, ageW, age)) + "\n")
	}
	c.WriteString("\n")

	hints := []keyHint{}
	if checked > 0 {
		hints = append(hints, keyHint{key: "enter", label: fmt.Sprintf("remove %d", checked)})
	}
	hints = append(hints, keyHint{key: "space", label: "tick"}, keyHint{key: "a", label: "all"},
		keyHint{key: "esc", label: "cancel"})
	c.WriteString(" " + renderHints(fitHints(innerW, hints)) + "\n")

	return renderFrame(c.String(), w, "prune")
}

// detailCardMaxWidth caps the detail pane. Wider than the other cards: it
// carries commit subjects, which are sentences rather than labels.
const detailCardMaxWidth = 76

// A detail pane holds more than a short terminal has rows for, and the
// compositor clips whatever hangs past the bottom — including the border. So
// every line carries a drop tier and the pane sheds lines until it fits:
// whitespace first, then the fields the row it floats over already showed,
// then history from the oldest commit up. The heading goes last of the
// history, so a pane never labels an empty section.
//
// The uncommitted files outlast the history: they are what you are about to
// lose or carry, where the log is only context.
const (
	dropNever = 0
	// dropFile is offset by the file's index, so the list shortens from the
	// bottom; its heading, one below, goes only once every file has.
	dropFilesHeading = 1
	dropFile         = 2
	dropHeading      = dropFile + detailFileLimit + 1
	// dropCommit is offset by the commit's index, so the oldest goes first.
	// detailCommitLimit keeps that ladder clear of dropField above it.
	dropCommit  = dropHeading + 1
	dropField   = dropCommit + detailCommitLimit + 1
	dropPadding = dropField + 1
)

// detailFileLimit is how many uncommitted files the pane lists before it
// sums up the rest in one line.
const detailFileLimit = 8

// detailLine is one rendered line of the pane plus its drop tier.
type detailLine struct {
	text string
	drop int
}

// detailBody describes a worktree in full: the path enter would hand back,
// the git state the row only had glyphs for, and the tail of its history —
// enough to tell two similar branches apart without leaving mori to run git
// log. Both the floating card and the side pane are this, framed differently.
func (m model) detailBody(wt internal.Worktree, innerW int) []detailLine {
	lines := []detailLine{
		{"", dropPadding},
		{" " + selectedStyle.Render(truncate(wt.Label(), innerW)), dropNever},
		{" " + highlightQuery(truncate(wt.DisplayPath, innerW), m.query(), pathStyle, markMatch(pathStyle)), dropNever},
		{"", dropPadding},
	}
	graph := divergenceLines(wt, m.baseBranch, innerW)
	for _, f := range m.detailFields(wt) {
		// The graph says it better, in the same two lines a sentence would take.
		if f.label == labelSync && graph != nil {
			continue
		}
		lines = append(lines, detailLine{
			" " + mutedStyle.Render(f.label) + strings.Repeat(" ", max(1, detailLabelWidth-len(f.label))) +
				textStyle.Render(truncate(f.value, innerW-detailLabelWidth)), f.drop,
		})
	}
	if graph != nil {
		lines = append(lines, detailLine{"", dropPadding})
		for _, g := range graph {
			lines = append(lines, detailLine{g, dropNever})
		}
	}
	if files := m.detailFileLines(innerW); files != nil {
		lines = append(lines, detailLine{"", dropPadding})
		lines = append(lines, files...)
	}
	lines = append(lines, detailLine{"", dropPadding})
	return append(lines, m.detailHistoryLines(innerW)...)
}

// divergenceLines draws where a branch stands against the base: the base
// running on with commits the branch has not seen, and the branch forking off
// beneath it with commits of its own.
//
//	main ─┬─○─○─○  3 behind
//	      └─●      1 ahead
//
// The counts are the row's ↑ and ↓, so it costs no git. A branch level with
// its base, and the base itself, have nothing to draw and get nil.
func divergenceLines(wt internal.Worktree, base string, width int) []string {
	if wt.IsMain || wt.Branch == base || (wt.Ahead == 0 && wt.Behind == 0) {
		return nil
	}
	label := truncate(base, 14)
	labelW := lipgloss.Width(label)
	behindText := fmt.Sprintf("%d behind", wt.Behind)
	aheadText := fmt.Sprintf("%d ahead", wt.Ahead)
	if wt.Behind == 0 {
		behindText = "up to date"
	}
	if wt.Ahead == 0 {
		aheadText = "nothing of its own"
	}

	// One leading column, the label, " ─┬─", then the dots, two gaps and the
	// longest caption — what is left over decides how many dots fit.
	fixed := 1 + labelW + 4 + 2 + max(len(behindText), len(aheadText))
	maxDots := min(8, max(1, (width-fixed+1)/2))
	behind := commitDots(wt.Behind, maxDots, "○", behindStyle)
	ahead := commitDots(wt.Ahead, maxDots, "●", titleStyle.UnsetBold())
	dotsW := max(lipgloss.Width(behind), lipgloss.Width(ahead))

	line := func(lead, dots, caption string) string {
		return lead + padRight(dots, dotsW) + "  " + mutedStyle.Render(caption)
	}
	return []string{
		line(" "+mutedStyle.Render(label)+" "+borderStyle.Render("─┬─"), behind, behindText),
		line(" "+strings.Repeat(" ", labelW+2)+borderStyle.Render("└─"), ahead, aheadText),
	}
}

// commitDots is n commits as a run of glyphs joined by rule, capped at max: a
// branch 300 behind draws the cap and an ellipsis, and the caption beside it
// carries the real number.
func commitDots(n, maxDots int, glyph string, st lipgloss.Style) string {
	if n <= 0 {
		return ""
	}
	shown := min(n, maxDots)
	parts := make([]string, shown)
	for i := range parts {
		parts[i] = st.Render(glyph)
	}
	if n > maxDots {
		parts[shown-1] = mutedStyle.Render("⋯")
	}
	return strings.Join(parts, borderStyle.Render("─"))
}

// diffBarWidth is the longest a file's change bar gets; the file with the
// most lines changed draws it at full length and the rest scale against it.
// A pane too narrow for that and the paths both shortens the bar first.
const diffBarWidth = 8

// detailFileLines lists the worktree's uncommitted files: the path, lines
// added and removed, and a bar of the two in proportion — the files are what
// a delete would lose, and what decides whether the worktree is finished.
// Untracked files have no lines to count and say "new". Nil when there is
// nothing uncommitted, or nothing loaded yet.
func (m model) detailFileLines(innerW int) []detailLine {
	changes := m.detailChanges
	if len(changes) == 0 {
		return nil
	}
	shown := changes[:min(len(changes), detailFileLimit)]

	countsW, pathNeed, most := 0, 0, 1
	for _, fc := range shown {
		countsW = max(countsW, lipgloss.Width(changeCounts(fc)))
		pathNeed = max(pathNeed, lipgloss.Width(fc.Path))
		most = max(most, fc.Added+fc.Deleted)
	}
	// Two columns of indent, the gap after the path, the counts, the gap
	// before the bar, the bar. The bar gives way before a path is cut: the
	// name says which file, the bar only how much.
	fixed := 2 + 2 + countsW + 2
	barW := max(3, min(diffBarWidth, innerW-fixed-pathNeed))
	pathW := max(8, innerW-fixed-barW)

	lines := []detailLine{{" " + columnStyle.Render("files"), dropFilesHeading}}
	for i, fc := range shown {
		lines = append(lines, detailLine{
			"  " + textStyle.Render(padRight(truncateLeft(fc.Path, pathW), pathW)) +
				"  " + padLeft(changeCountsStyled(fc), countsW, changeCounts(fc)) +
				"  " + changeBar(fc, most, barW),
			dropFile + i,
		})
	}
	if rest := len(changes) - len(shown); rest > 0 {
		lines = append(lines, detailLine{"  " + mutedStyle.Render(fmt.Sprintf("and %d more", rest)), dropFile})
	}
	return lines
}

// changeCounts is the plain "+24 −6" of a file, or what stands in for it.
func changeCounts(fc git.FileChange) string {
	switch {
	case fc.Untracked:
		return "new"
	case fc.Binary:
		return "binary"
	case fc.Deleted == 0:
		return fmt.Sprintf("+%d", fc.Added)
	case fc.Added == 0:
		return fmt.Sprintf("−%d", fc.Deleted)
	}
	return fmt.Sprintf("+%d −%d", fc.Added, fc.Deleted)
}

func changeCountsStyled(fc git.FileChange) string {
	if fc.Untracked || fc.Binary {
		return mutedStyle.Render(changeCounts(fc))
	}
	var parts []string
	if fc.Added > 0 || fc.Deleted == 0 {
		parts = append(parts, successStyle.Render(fmt.Sprintf("+%d", fc.Added)))
	}
	if fc.Deleted > 0 {
		parts = append(parts, errorStyle.Render(fmt.Sprintf("−%d", fc.Deleted)))
	}
	return strings.Join(parts, " ")
}

// changeBar draws a file's added and removed lines as one bar split in two
// colors, scaled to the most-changed file at width cells. Every changed file
// gets at least one cell, so a one-line fix is not invisible beside a rewrite.
func changeBar(fc git.FileChange, most, width int) string {
	total := fc.Added + fc.Deleted
	if total == 0 {
		return ""
	}
	cells := max(1, (total*width+most-1)/most)
	added := fc.Added * cells / total
	if fc.Added > 0 && added == 0 {
		added = 1
	}
	if fc.Deleted > 0 && added == cells {
		added = max(0, cells-1)
	}
	return successStyle.Render(strings.Repeat("━", added)) +
		errorStyle.Render(strings.Repeat("━", cells-added))
}

// renderDetailCard floats the detail over the list, for terminals too narrow
// to set it beside one.
func (m model) renderDetailCard(width int) string {
	w := cardWidth(width, detailCardMaxWidth)
	wt := m.selectedWorktree()
	if wt == nil {
		return renderFrame("\n "+mutedStyle.Render("nothing selected")+"\n", w, "worktree")
	}
	// The frame, plus the one-column margin every line keeps on each side, so
	// a truncated commit subject does not end against the border.
	innerW := w - 4

	lines := m.detailBody(*wt, innerW)
	lines = append(lines, detailLine{"", dropPadding})
	lines = append(lines, detailLine{" " + renderHints([]keyHint{
		{key: "enter", label: "cd"}, {key: "j/k", label: "next"},
		{key: "y", label: "copy path"}, {key: "esc", label: "close"},
	}), dropNever})
	lines = append(lines, detailLine{"", dropPadding})

	// Two of the budget go to the border rows, one more keeps the card off the
	// very edge of the terminal it floats over.
	budget := 21
	if m.height > 0 {
		budget = m.height - 3
	}
	return renderFrame(strings.Join(fitDetailLines(lines, budget), "\n"), w, "worktree")
}

// renderPane is the same detail set beside the list rather than over it, as
// tall as the list is and following the cursor. It needs no action row: every
// key it would name is already in the footer below it.
func (m model) renderPane(w, height int) []string {
	inner := height - 2 // the pane's own border rows
	wt := m.selectedWorktree()

	var body []string
	if wt == nil {
		body = []string{"", " " + mutedStyle.Render("nothing to describe")}
	} else {
		body = fitDetailLines(m.detailBody(*wt, w-4), inner)
	}

	// The frame is as tall as its content, and the content is padded to the
	// list beside it — a pane that stopped short would leave the layout with
	// two different bottom edges.
	for len(body) < inner {
		body = append(body, "")
	}
	return strings.Split(renderFrame(strings.Join(body[:max(0, inner)], "\n"), w, "worktree"), "\n")
}

// fitDetailLines drops whole tiers, highest first, until the pane fits the
// rows it has — the same shape as fitHints, one axis over.
func fitDetailLines(lines []detailLine, budget int) []string {
	maxDrop := 0
	for _, ln := range lines {
		maxDrop = max(maxDrop, ln.drop)
	}
	for cap := maxDrop; ; cap-- {
		kept := make([]string, 0, len(lines))
		for _, ln := range lines {
			if ln.drop <= cap {
				kept = append(kept, ln.text)
			}
		}
		if len(kept) <= budget || cap == 0 {
			return kept
		}
	}
}

// detailLabelWidth is the label column of the field block.
const detailLabelWidth = 9

// detailField is one label/value pair of the pane's field block.
type detailField struct {
	label, value string
	drop         int
}

// detailFields spells out the facts the row's columns carry as glyphs. head,
// changes and sync are why the pane was opened; the timestamps below them are
// context, and go first when the terminal is short.
func (m model) detailFields(wt internal.Worktree) []detailField {
	head := wt.Head
	if head == "" {
		head = "—"
	}
	if wt.Detached {
		head += "  (detached)"
	}

	changes := "clean"
	if wt.Dirty == internal.DirtyUnknown {
		changes = "counting changes…"
	} else if wt.Dirty > 0 {
		noun := "files"
		if wt.Dirty == 1 {
			noun = "file"
		}
		changes = fmt.Sprintf("%d uncommitted %s", wt.Dirty, noun)
	}

	sync := "in sync with " + m.baseBranch
	switch {
	case wt.Ahead > 0 && wt.Behind > 0:
		sync = fmt.Sprintf("%d ahead, %d behind %s", wt.Ahead, wt.Behind, m.baseBranch)
	case wt.Ahead > 0:
		sync = fmt.Sprintf("%d ahead of %s", wt.Ahead, m.baseBranch)
	case wt.Behind > 0:
		sync = fmt.Sprintf("%d behind %s", wt.Behind, m.baseBranch)
	}

	fields := []detailField{
		{"head", head, dropNever},
		{labelChanges, changes, dropNever},
		{labelSync, sync, dropNever},
		{"created", since(wt.Created), dropField},
		{"commit", since(wt.LastCommit), dropField},
	}
	switch {
	case m.isHere(wt):
		fields = append(fields, detailField{"state", "you are here", dropField})
	case wt.IsMain:
		fields = append(fields, detailField{"state", "the main worktree", dropField})
	case m.archived[wt.Branch]:
		fields = append(fields, detailField{"state", "archived", dropField})
	}
	return fields
}

// since spells a timestamp out for the detail pane, where there is room for
// the word the age column drops.
func since(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	return relativeTime(t) + " ago"
}

// detailHistoryLines is the tail of the branch's log, one commit per line:
// sha, age, subject. While the log is in flight — or when there is none — the
// section is a single line in place of the heading, so the pane never labels
// a section it has nothing to put in.
func (m model) detailHistoryLines(innerW int) []detailLine {
	switch {
	case m.detailLoading:
		return []detailLine{{" " + successStyle.Render(m.spinner()) + " " +
			mutedStyle.Render("reading history…"), dropHeading}}
	case m.detailErr != nil:
		return []detailLine{{" " + errorStyle.Render(truncate("✗ "+m.detailErr.Error(), innerW)), dropHeading}}
	case len(m.detailCommits) == 0:
		return []detailLine{{" " + mutedStyle.Render("no commits yet"), dropHeading}}
	}

	// Both prefix columns are measured, never assumed: git abbreviates %h to
	// whatever keeps a sha unambiguous in that repository, so a big one prints
	// ten columns where a fresh one prints seven. A guessed width here is a
	// subject three columns too wide, and the frame has no say in it.
	shaW, ageW := 0, 3
	for _, cm := range m.detailCommits {
		shaW = max(shaW, lipgloss.Width(cm.SHA))
		ageW = max(ageW, lipgloss.Width(relativeTime(cm.When)))
	}
	// The sha, the two gaps around the age column, and the age column itself.
	subjectW := max(4, innerW-shaW-4-ageW)

	lines := []detailLine{{" " + columnStyle.Render("history"), dropHeading}}
	for i, cm := range m.detailCommits {
		age := relativeTime(cm.When)
		lines = append(lines, detailLine{
			" " + dimStyle.Render(cm.SHA) + strings.Repeat(" ", shaW-lipgloss.Width(cm.SHA)) +
				"  " + mutedStyle.Render(age) + strings.Repeat(" ", ageW-lipgloss.Width(age)) +
				"  " + textStyle.Render(truncate(cm.Subject, subjectW)),
			dropCommit + i,
		})
	}
	return lines
}

// --- Help ---

var helpSections = []struct {
	title string
	keys  [][2]string
}{
	{"navigation", [][2]string{
		{"enter", "cd into the worktree and quit"},
		{"j/k, ↑/↓", "move between worktrees"},
		{"g / G", "jump to first / last"},
		{"space", "label rows; a letter cds there"},
		{"ctrl+d/u", "page down / up"},
		{"esc", "step back out one layer"},
		{"q, ctrl+c", "quit"},
	}},
	{"worktrees", [][2]string{
		{"y", "copy the path to the clipboard"},
		{"n", "new worktree off the default"},
		{"N", "new worktree off the selection"},
		{"→, ↑/↓", "in n: complete an existing branch"},
		{"d", "delete the selected worktree"},
		{"u", "restore the last delete or prune"},
		{"P", "prune merged and idle worktrees"},
		{"i, tab", "inspect, or fold the pane away"},
		{"r", "refresh git state now"},
	}},
	{"marks", [][2]string{
		{hereGlyph, "the worktree you are standing in"},
		{mainGlyph, "the main working tree"},
		{"◌", "archived"},
		{"● n", "n files with uncommitted changes"},
		{"↑/↓ n", "ahead of / behind the base"},
		{"✓ merged", "nothing on it the base lacks"},
		{"faded", "untouched for two weeks or more"},
	}},
	{"view", [][2]string{
		{"/", "fuzzy filter, best matches first"},
		{"s", "cycle sort: created/name"},
		{"x", "archive / unarchive"},
		{"X", "show or hide archived worktrees"},
		{"?", "toggle this help"},
	}},
}

// helpColumnWidth is one column of the keybinding list: the widest line it
// can hold, plus the gap to the next column. Descriptions are written to fit
// it, so two columns never truncate on a terminal wide enough for two.
const helpColumnWidth = 48

// helpLines renders every section as one flat run of lines.
// helpKeyWidth is the key column. The widest key is "q, ctrl+c".
const helpKeyWidth = 12

func helpLines() []string {
	var lines []string
	for i, section := range helpSections {
		if i > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, " "+headingStyle.Render(section.title))
		for _, kv := range section.keys {
			pad := max(1, helpKeyWidth-lipgloss.Width(kv[0]))
			lines = append(lines, "  "+keyStyle.Render(kv[0])+strings.Repeat(" ", pad)+
				mutedStyle.Render(kv[1]))
		}
	}
	return lines
}

// packColumns folds lines into as many columns of at most height rows as the
// width allows. The help outgrew a short terminal as soon as it listed every
// key, and unlike the detail pane it has nothing it can afford to drop — so it
// goes sideways instead of being clipped.
func packColumns(lines []string, height, width int) []string {
	cols := 1
	if height > 0 && len(lines) > height {
		cols = (len(lines) + height - 1) / height
	}
	cols = max(1, min(cols, max(1, width/helpColumnWidth)))
	if cols == 1 {
		return lines
	}

	per := (len(lines) + cols - 1) / cols
	colW := width / cols
	out := make([]string, per)
	for row := 0; row < per; row++ {
		var b strings.Builder
		for c := 0; c < cols; c++ {
			i := c*per + row
			cell := ""
			if i < len(lines) {
				cell = lines[i]
			}
			if c == cols-1 {
				b.WriteString(cell)
			} else {
				b.WriteString(padRight(truncate(cell, colW-1), colW))
			}
		}
		out[row] = strings.TrimRight(b.String(), " ")
	}
	return out
}

// helpChrome is what the help screen spends on everything but the keys: a
// blank line, the top bar, another blank, the frame's two border rows, a
// blank, and the hint row.
const helpChrome = 7

// helpWidth is what the help screen spans. It is not the list's width: the
// list stops growing at maxContentWidth because a row reads badly stretched,
// while two columns of keybindings read fine at a width where two columns of
// worktree would not.
func (m model) helpWidth() int {
	if m.width <= 0 {
		return 100
	}
	return min(m.width, maxSplitWidth)
}

// helpRows is how many rows of keybindings the terminal has room for.
func (m model) helpRows() int {
	height := 24
	if m.height > 0 {
		height = m.height
	}
	return max(1, height-helpChrome)
}

// helpBody is the keybinding list as it will be drawn: folded into columns if
// the width allows, then windowed to helpScroll if it still does not fit.
// Unlike the detail pane the help has nothing it can afford to drop, so it
// goes sideways first and scrolls only when it must.
func (m model) helpBody() (lines []string, more bool) {
	rows := m.helpRows()
	lines = packColumns(helpLines(), rows, m.helpWidth()-6)
	if len(lines) <= rows {
		return lines, false
	}
	start := min(m.helpScroll, len(lines)-rows)
	return lines[start : start+rows], true
}

func (m model) viewHelp() string {
	width := m.helpWidth()
	lines, scrollable := m.helpBody()

	w := min(64, width-4)
	for _, ln := range lines {
		w = max(w, lipgloss.Width(ln)+2)
	}
	w = min(w, width-4)

	hints := []keyHint{{key: "?", label: "close"}, {key: "q", label: "quit"}}
	if scrollable {
		hints = append([]keyHint{{key: "j/k", label: "scroll"}}, hints...)
	}

	return strings.Join([]string{
		"",
		m.renderTopBar(width),
		"",
		renderFrame(strings.Join(lines, "\n"), w, "keybindings"),
		"",
		" " + renderHints(hints),
	}, "\n")
}
