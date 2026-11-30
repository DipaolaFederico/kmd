package view

import (
	"os"
	"strings"
	"unicode"
)

// binding names k as the viewer's key bindings do: a printable key by its
// character, any other by its name ("ctrl-c", "pgdn").
func (k key) binding() string {
	if k.name == "char" {
		return string(k.r)
	}
	return k.name
}

// isQuit reports whether the key binding name ends the viewer, also while
// a document is loading (session.await).
func isQuit(name string) bool {
	return name == "q" || name == "Q" || name == "ctrl-c"
}

// handle applies one input event to the model.
func (m *model) handle(k key) {
	if m.prompt != "" {
		m.handlePrompt(k)
		return
	}
	if m.picking {
		m.msg = ""
		m.handlePicker(k)
		return
	}
	if m.outline {
		m.msg = ""
		m.handleOutline(k)
		return
	}
	if m.help {
		m.help = false
		if k.name != "char" || k.r != 'q' {
			return
		}
	}
	m.msg = ""
	half := max(m.viewH()/2, 1)
	name := k.binding()
	if m.slides != nil && m.handleSlide(name) {
		return
	}
	if isQuit(name) {
		m.quit = true
		return
	}
	switch name {
	case "j", "down", "ctrl-n", "ctrl-e":
		m.scroll(1)
	case "k", "up", "ctrl-p", "ctrl-y", "y":
		m.scroll(-1)
	case " ", "f", "pgdn", "ctrl-f", "ctrl-v":
		m.scroll(m.viewH() - 1)
	case "b", "pgup", "ctrl-b":
		m.scroll(-(m.viewH() - 1))
	case "d", "ctrl-d":
		m.scroll(half)
	case "u", "ctrl-u":
		m.scroll(-half)
	case "g", "<", "home":
		m.top = 0
	case "G", ">", "end":
		m.top = m.maxTop()
	case "tab":
		m.nextLink(1)
	case "btab":
		m.nextLink(-1)
	case "enter", "l", "right":
		if m.visible(m.sel) {
			m.follow(m.page.Links[m.sel].Href)
		} else if name == "enter" {
			m.scroll(1)
		} else {
			m.msg = "select a link with Tab first"
		}
	case "backspace", "h", "left":
		m.back()
	case "H":
		m.home()
	case "esc":
		if m.panel != nil {
			m.closePanel()
			return
		}
		m.sel, m.query, m.matches = -1, "", nil
	case "/":
		m.prompt, m.input = searchPrompt, nil
	case "n":
		m.gotoMatch(m.cur + 1)
	case "N":
		m.gotoMatch(m.cur - 1)
	case "r", "ctrl-r":
		m.reload()
	case "ctrl-l":
		// redraw: every event redraws
	case "e":
		m.edit()
	case "?":
		m.help = true
	case "t":
		m.openOutline()
	case "o":
		m.openPicker(false)
	case "S":
		m.openPicker(true)
	case "c":
		m.copyCode()
	case "]":
		m.nextHeading(1)
	case "[":
		m.nextHeading(-1)
	case "s":
		if m.opt.Assistant != nil {
			m.toggleSummary()
		}
	case "a":
		if m.opt.Assistant != nil {
			m.openAsk(false)
		}
	case "i":
		if m.opt.Assistant != nil {
			m.describeImage()
		}
	case "J":
		m.scrollPanel(1)
	case "K":
		m.scrollPanel(-1)
	case "mouse":
		m.mouse(k)
	}
}

func (m *model) handlePrompt(k key) {
	switch k.name {
	case "enter":
		text, prompt := string(m.input), m.prompt
		m.prompt = ""
		switch {
		case prompt == searchPrompt:
			m.sel = -1
			m.search(text)
		case strings.TrimSpace(text) == "":
		case m.askOutline:
			m.askAbout(text, m.ocur, true) // the outline left its cursor there
		default:
			m.ask(text)
		}
	case "esc", "ctrl-c", "ctrl-g":
		m.prompt = ""
	case "backspace":
		if len(m.input) == 0 {
			m.prompt = ""
		} else {
			m.input = m.input[:len(m.input)-1]
		}
	case "ctrl-u":
		m.input = nil
	case "char":
		limit := maxSearch
		if m.prompt == askPrompt {
			limit = maxQuestion
		}
		if unicode.IsPrint(k.r) && len(m.input) < limit {
			m.input = append(m.input, k.r)
		}
	}
}

func (m *model) mouse(k key) {
	switch {
	case k.btn == 64 && m.overPanel(k.y): // the wheel over the panel scrolls it
		m.scrollPanel(-3)
	case k.btn == 65 && m.overPanel(k.y):
		m.scrollPanel(3)
	case k.btn == 64: // wheel up
		m.scroll(-3)
	case k.btn == 65:
		m.scroll(3)
	case k.btn == 0 && k.press:
		if k.y >= m.viewH() {
			return
		}
		if i := m.linkAt(k.x, k.y); i >= 0 {
			// Markdown and in-page links open at once; anything leaving kmd
			// (browser, mail, desktop apps) is selected first so its target
			// is shown, and opens on a second click or Enter
			if m.sel == i || m.internal(m.page.Links[i].Href) {
				m.sel = i
				m.follow(m.page.Links[i].Href)
				return
			}
			m.sel = i
		} else {
			m.sel = -1
		}
	}
}

func (m *model) edit() {
	switch {
	case m.path == "":
		m.msg = "only files can be edited (not stdin or several documents)"
	case isDir(m.path):
		m.msg = "a folder listing cannot be edited"
	case m.opt.Edit == nil:
		m.msg = "no editor available"
	default:
		if err := m.opt.Edit(m.path); err != nil {
			m.msg = errText(err)
		}
		m.drawn = drawnImages{} // the editor had the screen: draw the images again
		m.reload()
	}
}

func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}
