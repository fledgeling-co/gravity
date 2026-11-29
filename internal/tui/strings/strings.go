// Package strings is Gravity's single catalogue of user-visible strings (COPY-4)
// and the lint that holds them to the copy rules (COPY-1..3). Every string the
// TUI and CLI show the user lives here so one review, and one CI lint, covers the
// product's voice: sentence case with no trailing full stop on headings and
// labels (COPY-1), second person with no exclamation marks and no "please" in
// errors (COPY-2), and errors that lead with what happened (COPY-3).
package strings

import (
	"strings"
	"unicode"
)

// Kind is how a string is used, which decides which rules apply.
type Kind int

const (
	Heading Kind = iota // a heading, label, button or list item (COPY-1 applies)
	Label
	Button
	ListItem
	Body  // a sentence or paragraph; full stops allowed
	Error // an error message (COPY-2's no-please, COPY-3 ordering)
)

func (k Kind) titleLike() bool {
	return k == Heading || k == Label || k == Button || k == ListItem
}

// Entry is one catalogue string.
type Entry struct {
	ID   string
	Kind Kind
	Text string
}

// Live TUI copy constants (COPY-1..4). Both internal/tui renderers and
// Catalogue reference these constants so there is a single source of truth
// checked by Lint in CI.
const (
	InputPlaceholder     = "ask gravity to build, fix or explain something"
	ModeAsk              = "ask every edit"
	ModeAskShort         = "ask"
	ModeAcceptEdits      = "accept edits"
	ModeAcceptEditsShort = "accept"
	KeyEntryPrompt       = "Paste your Gemini API key and press enter — create one at https://aistudio.google.com/apikey"
	InterruptedNote      = "⏹ interrupted — the session is kept; type to continue"
	ClearDoneNote        = "cleared — conversation reset; scrollback above stays intact"
	CopyEmptyNote        = "nothing to copy — no assistant reply yet"
	NoModelConnectedNote = "no model is connected — run /login to add a Gemini API key"
)

// Catalogue is every user-visible string. New surfaces add their strings here so
// the CI lint (Lint) sees them.
var Catalogue = []Entry{
	{"welcome.title", Heading, "Welcome to Gravity"},
	{"welcome.body", Body, "Gravity works in your codebase and shows you every change before it lands."},
	{"auth.signin", Button, "Sign in with Google"},
	{"auth.import", Button, "Import your agy login"},
	{"auth.status.label", Label, "Signed in as"},
	{"session.resume", Button, "Resume the last session"},
	{"session.new", Button, "Start a new session"},
	{"input.placeholder", Label, InputPlaceholder},
	{"mode.plan", Label, "Plan mode"},
	{"mode.ask", Label, ModeAsk},
	{"mode.ask.short", Label, ModeAskShort},
	{"mode.accept_edits", Label, ModeAcceptEdits},
	{"mode.accept_edits.short", Label, ModeAcceptEditsShort},
	{"auth.key.prompt", Label, KeyEntryPrompt},
	{"turn.interrupted", Label, InterruptedNote},
	{"session.cleared", Label, ClearDoneNote},
	{"copy.empty", Label, CopyEmptyNote},
	{"model.disconnected", Label, NoModelConnectedNote},
	{"err.sandbox", Error, "No sandbox is available, so commands did not run. Install bubblewrap or pass --no-sandbox to accept no boundary."},
	{"err.auth.expired", Error, "Your sign-in expired. Run gty auth login to sign in again."},
	{"err.budget", Error, "The run reached its budget. Raise it with --max-dollars or start a new run."},
	{"empty.sessions", ListItem, "No sessions yet — start one to see it here"},
	{"doctor.ok", Label, "All checks passed"},
}

// Get returns the catalogue text for id, or "" if id is unknown.
func Get(id string) string {
	for _, e := range Catalogue {
		if e.ID == id {
			return e.Text
		}
	}
	return ""
}

// Finding is one lint violation.
type Finding struct {
	ID   string
	Rule string // COPY-1, COPY-2, COPY-3
	Why  string
}

// Lint checks every catalogue entry against the copy rules and returns the
// violations. It is deterministic and run in CI (COPY-4).
func Lint(entries []Entry) []Finding {
	var out []Finding
	for _, e := range entries {
		out = append(out, lintEntry(e)...)
	}
	return out
}

func lintEntry(e Entry) []Finding {
	var fs []Finding
	t := strings.TrimSpace(e.Text)

	// COPY-2: no exclamation marks anywhere.
	if strings.Contains(t, "!") {
		fs = append(fs, Finding{e.ID, "COPY-2", "exclamation mark"})
	}
	// COPY-2: no "please" in error messages.
	if e.Kind == Error && containsWord(strings.ToLower(t), "please") {
		fs = append(fs, Finding{e.ID, "COPY-2", `"please" in an error`})
	}

	if e.Kind.titleLike() {
		// COPY-1: no trailing full stop on a heading/label/button/list item.
		if strings.HasSuffix(t, ".") {
			fs = append(fs, Finding{e.ID, "COPY-1", "trailing full stop"})
		}
		// COPY-1: sentence case, not Title Case.
		if isTitleCase(t) {
			fs = append(fs, Finding{e.ID, "COPY-1", "Title Case; use sentence case"})
		}
	}

	if e.Kind == Error {
		// COPY-3: an error leads with what happened, not a bare code or "Error".
		low := strings.ToLower(t)
		if strings.HasPrefix(low, "error") || strings.HasPrefix(low, "failed") ||
			low == "something went wrong" || t == "" {
			fs = append(fs, Finding{e.ID, "COPY-3", "error does not lead with what happened"})
		}
	}
	return fs
}

func containsWord(s, w string) bool {
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) }) {
		if f == w {
			return true
		}
	}
	return false
}

// isTitleCase reports whether a string capitalises interior words that are not
// acronyms or known proper nouns — the Title Case COPY-1 forbids. A single
// capitalised first word is correct sentence case.
func isTitleCase(s string) bool {
	words := strings.Fields(s)
	if len(words) < 2 {
		return false
	}
	capitalisedInterior := 0
	for i, w := range words[1:] {
		_ = i
		r := []rune(w)
		if len(r) == 0 || !unicode.IsUpper(r[0]) {
			continue
		}
		if isAllCaps(w) || isAllCapsFilename(w) || proper[strings.Trim(w, ".,")] {
			continue // acronym, uppercase filename (e.g. AGENTS.md), or proper noun
		}
		capitalisedInterior++
	}
	// Two or more interior capitalised common words reads as Title Case.
	return capitalisedInterior >= 2
}

func isAllCaps(w string) bool {
	hasLetter := false
	for _, r := range w {
		if unicode.IsLetter(r) {
			hasLetter = true
			if !unicode.IsUpper(r) {
				return false
			}
		}
	}
	return hasLetter
}

func isAllCapsFilename(w string) bool {
	stem, ext, ok := strings.Cut(strings.Trim(w, ".,"), ".")
	return ok && ext != "" && isAllCaps(stem)
}

// proper is the small allowlist of proper nouns that stay capitalised mid-string.
var proper = map[string]bool{
	"Gravity": true, "Google": true, "Gemini": true, "Linux": true, "macOS": true,
	"MCP": true, "ACP": true, "Vertex": true, "AI": true, "Studio": true,
}
