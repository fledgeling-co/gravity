package workspace

import "strings"

// A dotenv parser shared by the two redaction paths (WS-6): view_file's
// structure-keeping redaction and the literal scan that scrubs every other tool
// output. Both used to split each line at its first '=', which disagrees with
// how dotenv loaders read a file: `export KEY=v`, an inline comment after an
// unquoted value or a closing quote, escapes inside double quotes, and quoted
// values that span lines. A value read one way and redacted another leaks, so
// both paths parse the file the way a loader does.

// envEntry is one assignment in a dotenv file, or one line that is not one.
type envEntry struct {
	// Prefix is the text before '=' as written ("export KEY"), so a redacted line
	// keeps its shape; Key is the bare name.
	Prefix, Key string
	// Raw is everything after '=' through the end of the value as written, with
	// its lines joined by "\n"; Value is what a loader would read (quotes removed,
	// escapes expanded, an inline comment dropped).
	Raw, Value string
	// Start and End are the first and last line indexes the entry covers.
	Start, End int
	// Parsed is false for a non-comment line that is not KEY=VALUE; such a line is
	// redacted whole (fail closed).
	Parsed bool
}

// parseDotenv reads content as a dotenv file. Blank lines and comments produce
// no entry. A quoted value with no closing quote runs to the end of the file, so
// an unterminated value is never read as shorter than it is.
func parseDotenv(content string) []envEntry {
	lines := strings.Split(content, "\n")
	var out []envEntry
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			out = append(out, envEntry{Raw: t, Value: t, Start: i, End: i})
			continue
		}
		prefix := line[:eq]
		key := strings.TrimSpace(prefix)
		key = strings.TrimSpace(strings.TrimPrefix(key, "export "))
		rest := strings.TrimLeft(line[eq+1:], " \t")
		e := envEntry{Prefix: prefix, Key: key, Start: i, End: i, Parsed: true}
		if rest != "" && (rest[0] == '"' || rest[0] == '\'' || rest[0] == '`') {
			q := rest[0]
			raw := []string{rest}
			body, closed := scanQuoted(rest[1:], q)
			for !closed && e.End+1 < len(lines) {
				e.End++
				raw = append(raw, lines[e.End])
				var more string
				more, closed = scanQuoted(lines[e.End], q)
				body += "\n" + more
			}
			e.Raw = strings.TrimSpace(strings.Join(raw, "\n"))
			e.Value = body
			i = e.End
		} else {
			e.Raw = strings.TrimSpace(rest)
			e.Value = stripInlineComment(rest)
		}
		out = append(out, e)
	}
	return out
}

// scanQuoted reads s up to the closing quote q and returns the text inside it
// (escapes expanded in double quotes) and whether the quote closed on this line.
// What follows the closing quote is not part of the value; benign() refuses to
// keep a line whose tail is anything but a comment.
func scanQuoted(s string, q byte) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if q == '"' && c == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			default:
				b.WriteByte(s[i])
			}
			continue
		}
		if c == q {
			return b.String(), true
		}
		b.WriteByte(c)
	}
	return b.String(), false
}

// stripInlineComment drops a " #comment" tail from an unquoted value, as dotenv
// loaders do; a '#' with no space before it is part of the value.
func stripInlineComment(v string) string {
	for i := 1; i < len(v); i++ {
		if v[i] == '#' && (v[i-1] == ' ' || v[i-1] == '\t') {
			return strings.TrimSpace(v[:i])
		}
	}
	return strings.TrimSpace(v)
}

// benign reports whether an entry may stay visible: it parsed, and both the
// loader's value and the raw text are benign. Requiring the raw text too means
// an inline comment or anything after a closing quote keeps the line redacted,
// so a loader that reads the tail differently cannot expose it (fail closed).
func (e envEntry) benign() bool {
	return e.Parsed && isBenignValue(e.Key, e.Value) && isBenignValue(e.Key, e.Raw)
}

// secretForms is every form of an entry's value that may appear in a tool's
// output: the loader's value, the raw text as written, and each line of either
// when the value spans lines.
func (e envEntry) secretForms() []string {
	forms := []string{e.Value, e.Raw}
	for _, v := range []string{e.Value, e.Raw} {
		if strings.Contains(v, "\n") {
			forms = append(forms, strings.Split(v, "\n")...)
		}
	}
	return forms
}
