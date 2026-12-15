package main

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// ---- palette ------------------------------------------------------------------
//
// Only the 16 ANSI colors, so the picker wears the user's terminal (and Herdr)
// theme rather than one of its own.

var (
	cAccent = lipgloss.Color("4")
	cMuted  = lipgloss.Color("8")
	cLive   = lipgloss.Color("2")
	cWarn   = lipgloss.Color("1")

	sBold   = lipgloss.NewStyle().Bold(true)
	sMuted  = lipgloss.NewStyle().Foreground(cMuted)
	sAccent = lipgloss.NewStyle().Foreground(cAccent)
	sLive   = lipgloss.NewStyle().Foreground(cLive)
	sWarn   = lipgloss.NewStyle().Foreground(cWarn)
	sGroup  = lipgloss.NewStyle().Foreground(cMuted).Bold(true)
	sKey    = lipgloss.NewStyle().Bold(true)
	sTabOn  = lipgloss.NewStyle().Foreground(cAccent).Bold(true).Underline(true)
	sTabOff = lipgloss.NewStyle().Foreground(cMuted)
)

var agentStyle = map[string]lipgloss.Style{
	"claude": lipgloss.NewStyle().Foreground(lipgloss.Color("3")),
	"codex":  lipgloss.NewStyle().Foreground(lipgloss.Color("6")),
	"pi":     lipgloss.NewStyle().Foreground(lipgloss.Color("5")),
}

// ---- model --------------------------------------------------------------------

type loadedMsg struct {
	all      bool
	sessions []Session
	live     map[string]pane
}

type doneMsg struct{ err error }

type model struct {
	ctx    Context
	ix     *Index
	filter textinput.Model
	spin   spinner.Model

	all      bool // false: this space; true: every space
	loading  bool
	sessions [2][]Session // [space, all]; nil until loaded
	live     map[string]pane
	shown    []Session // after filtering
	sel, top int       // selected item; first visible list line

	retention int
	status    string
	w, h      int
}

func newModel(ctx Context, ix *Index) model {
	ti := textinput.New()
	ti.Prompt = "  "
	ti.Placeholder = "Filter by title, prompt, branch or folder"
	st := ti.Styles()
	st.Focused.Prompt = sAccent
	st.Focused.Placeholder = sMuted
	st.Cursor.Color = cAccent
	ti.SetStyles(st)
	ti.Focus()

	sp := spinner.New(spinner.WithSpinner(spinner.MiniDot), spinner.WithStyle(sMuted))
	return model{ctx: ctx, ix: ix, filter: ti, spin: sp, loading: true, retention: RetentionDays(), w: 100, h: 30}
}

func (m model) load(all bool) tea.Cmd {
	return func() tea.Msg {
		var scope *Scope
		if !all {
			scope = SpaceScope(m.ctx)
		}
		ss := m.ix.Load(scope)
		m.ix.Save()
		return loadedMsg{all: all, sessions: ss, live: LivePanes()}
	}
}

func (m model) Init() tea.Cmd { return tea.Batch(m.load(false), m.spin.Tick) }

func scopeIdx(all bool) int {
	if all {
		return 1
	}
	return 0
}

func (m *model) refilter() {
	terms := strings.Fields(strings.ToLower(m.filter.Value()))
	m.shown = m.shown[:0]
	for _, s := range m.sessions[scopeIdx(m.all)] {
		hay := strings.ToLower(strings.Join([]string{s.Name(), s.First, s.Last, s.Branch, s.Cwd, s.Agent}, "\x00"))
		ok := true
		for _, t := range terms {
			if !strings.Contains(hay, t) {
				ok = false
				break
			}
		}
		if ok {
			m.shown = append(m.shown, s)
		}
	}
	m.sel, m.top = 0, 0
}

func (m model) current() (Session, bool) {
	if m.sel < len(m.shown) {
		return m.shown[m.sel], true
	}
	return Session{}, false
}

func (m model) open(split bool) (tea.Model, tea.Cmd) {
	s, ok := m.current()
	if !ok {
		return m, nil
	}
	p, live := s.LiveIn(m.live)
	m.status = ""
	return m, func() tea.Msg {
		if live {
			return doneMsg{Focus(p)}
		}
		return doneMsg{Resume(m.ctx, s, split)}
	}
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	if nm, ok := next.(model); ok {
		nm.scroll()
		next = nm
	}
	return next, cmd
}

func (m model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.filter.SetWidth(m.w - 8)
		return m, nil

	case loadedMsg:
		m.sessions[scopeIdx(msg.all)] = msg.sessions
		m.live = msg.live
		if msg.all == m.all {
			m.loading = false
			m.refilter()
		}
		return m, nil

	case doneMsg:
		if msg.err != nil {
			m.status = "Couldn't open that session: " + msg.err.Error()
			return m, nil
		}
		return m, tea.Quit

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd

	case tea.MouseWheelMsg:
		if msg.Button == tea.MouseWheelUp {
			m.move(-1)
		} else if msg.Button == tea.MouseWheelDown {
			m.move(1)
		}
		return m, nil

	case tea.MouseClickMsg:
		lines, _ := m.layout()
		y := m.top + msg.Mouse().Y - headerRows
		if msg.Button == tea.MouseLeft && y >= m.top && y < len(lines) && lines[y].item >= 0 {
			if lines[y].item == m.sel {
				return m.open(false) // click the selected row again to open it
			}
			m.sel = lines[y].item
		}
		return m, nil

	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "esc":
			if m.filter.Value() != "" {
				m.filter.SetValue("")
				m.refilter()
				return m, nil
			}
			return m, tea.Quit
		case "enter":
			return m.open(false)
		case "ctrl+s":
			return m.open(true)
		case "tab", "shift+tab":
			m.all = !m.all
			m.status = ""
			if m.sessions[scopeIdx(m.all)] == nil {
				m.loading = true
				m.shown = nil
				return m, tea.Batch(m.load(m.all), m.spin.Tick)
			}
			m.refilter()
			return m, nil
		case "up", "ctrl+p", "ctrl+k":
			m.move(-1)
			return m, nil
		case "down", "ctrl+n", "ctrl+j":
			m.move(1)
			return m, nil
		case "pgup":
			m.move(-m.listHeight() / 2)
			return m, nil
		case "pgdown":
			m.move(m.listHeight() / 2)
			return m, nil
		case "home":
			m.sel = 0
			return m, nil
		case "end":
			m.sel = max(0, len(m.shown)-1)
			return m, nil
		}
		prev := m.filter.Value()
		var cmd tea.Cmd
		m.filter, cmd = m.filter.Update(msg)
		if m.filter.Value() != prev {
			m.refilter()
		}
		return m, cmd
	}
	return m, nil
}

func (m *model) move(d int) {
	m.sel = max(0, min(len(m.shown)-1, m.sel+d))
}

// ---- view ---------------------------------------------------------------------

const (
	padX       = 2
	headerRows = 5 // gap, title, gap, filter, gap
	footerRows = 2 // gap, keys
)

func (m model) listHeight() int { return max(3, m.h-headerRows-footerRows) }

// Wide popups get a detail pane beside the list; narrow ones stay a list.
func (m model) split() (listW, detailW int) {
	inner := m.w - 2*padX
	if inner >= 104 {
		detailW = inner * 2 / 5
		return inner - detailW - 3, detailW
	}
	return inner, 0
}

func (m model) View() tea.View {
	var b strings.Builder
	pad := strings.Repeat(" ", padX)
	inner := m.w - 2*padX

	// Title row: where we are, and the scope switch.
	name := m.ctx.WorkspaceLabel
	if name == "" {
		name = "this space"
	}
	left := sBold.Render("Sessions") + sMuted.Render("  ·  ") + name
	space, all := sTabOff.Render("This space"), sTabOff.Render("All spaces")
	if m.all {
		all = sTabOn.Render("All spaces")
	} else {
		space = sTabOn.Render("This space")
	}
	right := space + sMuted.Render("   ") + all
	b.WriteString("\n" + pad + spread(left, right, inner) + "\n\n")
	b.WriteString(pad + m.filter.View() + "\n\n")

	listW, detailW := m.split()
	body := strings.Join(m.renderList(), "\n")
	if detailW > 0 {
		rule := strings.TrimSuffix(strings.Repeat(" "+sMuted.Render("│")+"  \n", m.listHeight()), "\n")
		body = lipgloss.JoinHorizontal(lipgloss.Top,
			lipgloss.NewStyle().Width(listW).Height(m.listHeight()).Render(body),
			rule,
			m.renderDetail(detailW))
	}
	for _, l := range strings.Split(body, "\n") {
		b.WriteString(pad + l + "\n")
	}
	for i := lipgloss.Height(body); i < m.listHeight(); i++ {
		b.WriteString("\n")
	}

	b.WriteString("\n" + pad + m.renderFooter(inner))

	v := tea.NewView(b.String())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = "Sessions · " + name
	if c := m.filter.Cursor(); c != nil {
		c.Y += headerRows - 2
		c.X += padX
		v.Cursor = c
	}
	return v
}

type line struct {
	text string
	item int // index into shown, or -1 for headers and gaps
}

// layout draws every list line: date groups of two-line rows. It also reports
// which line the selection starts on, for scrolling.
func (m model) layout() (lines []line, selLine int) {
	w, _ := m.split()
	group, now := "", time.Now()
	for i, s := range m.shown {
		if g := dayGroup(s.Updated, now); g != group {
			if group != "" {
				lines = append(lines, line{"", -1})
			}
			lines = append(lines, line{sGroup.Render(strings.ToUpper(g)), -1})
			group = g
		}
		if i == m.sel {
			selLine = len(lines)
		}
		for _, t := range m.renderRow(s, i == m.sel, w) {
			lines = append(lines, line{t, i})
		}
	}
	return lines, selLine
}

// scroll keeps the selected row, and the group header just above it, in view.
func (m *model) scroll() {
	_, sel := m.layout()
	h := m.listHeight()
	if sel-1 < m.top {
		m.top = max(0, sel-1)
	}
	if sel+2 > m.top+h {
		m.top = sel + 2 - h
	}
}

func (m model) renderList() []string {
	if m.loading {
		return []string{"", m.spin.View() + sMuted.Render(" Reading sessions…")}
	}
	if len(m.shown) == 0 {
		msg := "No sessions here yet."
		hint := "Press " + sKey.Render("tab") + sMuted.Render(" to browse every space.")
		switch {
		case m.filter.Value() != "":
			msg, hint = "Nothing matches “"+m.filter.Value()+"”.", "Press "+sKey.Render("esc")+sMuted.Render(" to clear the filter.")
		case m.all:
			msg, hint = "No agent sessions found.", "Claude Code, Codex and Pi sessions show up here."
		}
		return []string{"", sMuted.Render(msg), sMuted.Render(hint)}
	}

	lines, _ := m.layout()
	end := min(len(lines), m.top+m.listHeight())
	out := make([]string, 0, end-m.top)
	for _, l := range lines[min(m.top, end):end] {
		out = append(out, l.text)
	}
	return out
}

func (m model) renderRow(s Session, selected bool, w int) []string {
	bar, title := "  ", lipgloss.NewStyle()
	if selected {
		bar, title = sAccent.Render("▌ "), sBold.Foreground(cAccent)
	}

	// Line 1: title …… agent · when
	when := stamp(s.Updated)
	tag := agentStyle[s.Agent].Render(s.Agent)
	if _, live := s.LiveIn(m.live); live {
		tag = sLive.Render("● live") + sMuted.Render(" · ") + tag
	}
	meta := tag + sMuted.Render(" · "+when)
	titleW := w - 2 - lipgloss.Width(meta) - 2
	l1 := bar + spread(title.Render(ansi.Truncate(s.Name(), titleW, "…")), meta, w-2)

	// Line 2: branch · folder · prompts (or, if titled, the latest prompt).
	var bits []string
	if s.Branch != "" {
		bits = append(bits, " "+s.Branch)
	}
	if m.all || !strings.EqualFold(s.Cwd, m.ctx.WorkspaceCwd) {
		bits = append(bits, tilde(s.Cwd))
	}
	bits = append(bits, plural(s.Turns, "prompt"))
	l2 := "  " + "  " + sMuted.Render(ansi.Truncate(strings.Join(bits, "  ·  "), w-4, "…"))
	return []string{l1, l2}
}

func (m model) renderDetail(w int) string {
	s, ok := m.current()
	if !ok || m.loading {
		return ""
	}
	var b []string
	add := func(lines ...string) { b = append(b, lines...) }

	add(sBold.Render(ansi.Wordwrap(s.Name(), w, " -")), "")
	if p, live := s.LiveIn(m.live); live {
		where := "another tab"
		if p.TabLabel != "" {
			where = "“" + p.TabLabel + "”"
		}
		if p.WorkspaceID != m.ctx.WorkspaceID {
			where += " in another space"
		}
		add(sLive.Render(ansi.Wordwrap("● Open in "+where+". Enter jumps there.", w, " ")), "")
	}

	field := func(k, v string) {
		if v != "" {
			add(sMuted.Render(fmt.Sprintf("%-8s", k)) + ansi.Truncate(v, w-8, "…"))
		}
	}
	field("Agent", agentStyle[s.Agent].Render(s.Agent))
	field("Folder", tilde(s.Cwd))
	field("Branch", s.Branch)
	field("Started", s.Started.Local().Format("Mon Jan 2, 15:04"))
	field("Active", ago(s.Updated)+" ago")
	field("Prompts", fmt.Sprint(s.Turns))
	field("Resume", sMuted.Render(strings.Join(shellQuote(s.ResumeArgv()), " ")))
	add("")

	room := m.listHeight() - len(b) - 2
	quote := func(head, text string, maxLines int) {
		if text == "" || maxLines < 2 {
			return
		}
		wrapped := strings.Split(ansi.Wordwrap(text, w-2, " -/"), "\n")
		if len(wrapped) > maxLines {
			wrapped = wrapped[:maxLines]
			wrapped[maxLines-1] = ansi.Truncate(wrapped[maxLines-1], w-3, "") + "…"
		}
		add(sGroup.Render(head))
		for _, l := range wrapped {
			add(sMuted.Render("│ ") + l)
		}
		add("")
		room -= len(wrapped) + 2
	}
	if s.First != "" && s.First != s.Name() {
		quote("FIRST PROMPT", s.First, min(6, room/2))
	}
	if s.Last != "" && s.Last != s.First {
		quote("LATEST PROMPT", s.Last, min(6, room))
	}
	return lipgloss.NewStyle().Width(w).MaxHeight(m.listHeight()).Render(strings.Join(b, "\n"))
}

func (m model) renderFooter(w int) string {
	if m.status != "" {
		return sWarn.Render(ansi.Truncate(m.status, w, "…"))
	}
	k := func(key, what string) string { return sKey.Render(key) + " " + sMuted.Render(what) }
	open := "resume"
	if s, ok := m.current(); ok {
		if _, live := s.LiveIn(m.live); live {
			open = "jump to it"
		}
	}
	scope := "all spaces"
	if m.all {
		scope = "this space"
	}
	keys := strings.Join([]string{k("↵", open), k("ctrl+s", "split"), k("tab", scope), k("esc", "close")}, sMuted.Render("   "))
	right := sMuted.Render(fmt.Sprintf("%s · Claude keeps %dd", plural(len(m.shown), "session"), m.retention))
	if lipgloss.Width(keys)+lipgloss.Width(right)+2 > w {
		right = ""
	}
	return spread(keys, right, w)
}

// ---- helpers ------------------------------------------------------------------

func spread(left, right string, w int) string {
	gap := w - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		return ansi.Truncate(left, w-lipgloss.Width(right)-1, "…") + " " + right
	}
	return left + strings.Repeat(" ", gap) + right
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func dayGroup(t, now time.Time) string {
	y1, m1, d1 := t.Local().Date()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	day := time.Date(y1, m1, d1, 0, 0, 0, 0, time.Local)
	switch days := int(today.Sub(day).Hours() / 24); {
	case days <= 0:
		return "Today"
	case days == 1:
		return "Yesterday"
	case days < 7:
		return "This week"
	case days < 14:
		return "Last week"
	default:
		return "Earlier"
	}
}

// stamp is the list's time column: relative today, a clock time after that.
func stamp(t time.Time) string {
	switch dayGroup(t, time.Now()) {
	case "Today":
		return ago(t)
	case "Yesterday":
		return t.Local().Format("15:04")
	case "This week":
		return t.Local().Format("Mon 15:04")
	}
	return t.Local().Format("Jan 2")
}

func ago(t time.Time) string {
	switch d := time.Since(t); {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	default:
		return t.Local().Format("Jan 2")
	}
}
