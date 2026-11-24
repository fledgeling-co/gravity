package edit

import (
	"bytes"
	"encoding/json"
	"go/parser"
	"go/scanner"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
)

// SyntaxChecker parses one language's source and returns the location of the
// first parse error, or ok=true when the source parses. A checker never reports
// a position for source it considers valid.
type SyntaxChecker interface {
	// Langs are the file extensions (with dot) this checker handles.
	Langs() []string
	// Check parses src; ok is false with a 1-based line, column and message when
	// it does not parse.
	Check(src []byte) (ok bool, line, col int, msg string)
}

// syntaxRegistry maps an extension to its checker. Tree-sitter grammar packs
// register here under a build tag; the always-present checkers below need no
// external dependency, and Go — the language Gravity most edits — is among them.
var syntaxRegistry = map[string]SyntaxChecker{}

// RegisterSyntaxChecker adds a checker for its declared extensions. A later
// registration for the same extension wins, so a Tree-sitter pack can supersede
// a built-in.
func RegisterSyntaxChecker(c SyntaxChecker) {
	for _, ext := range c.Langs() {
		syntaxRegistry[ext] = c
	}
}

func init() {
	RegisterSyntaxChecker(goChecker{})
	RegisterSyntaxChecker(jsonChecker{})
	RegisterSyntaxChecker(shellChecker{})
}

// SyntaxResult is EDIT-7's finding for one edited file.
type SyntaxResult struct {
	Checked     bool   // a checker existed for this file's language
	NewlyBroken bool   // the file parsed before the edit and does not now
	Line, Col   int    // 1-based location of the first error (when NewlyBroken)
	Message     string // the parser's message
}

// Line returns the human line for a tool result, empty when nothing to report.
func (r SyntaxResult) Report(path string) string {
	if !r.NewlyBroken {
		return ""
	}
	return "syntax error introduced in " + path + " at " +
		strconv.Itoa(r.Line) + ":" + strconv.Itoa(r.Col) + " — " + r.Message
}

// CheckSyntax runs EDIT-7's gate: it reports a break only when the file parsed
// before the edit and fails after, so a file that was already broken is not
// blamed on this edit and an unknown language is a no-op.
func CheckSyntax(path string, before, after []byte) SyntaxResult {
	ext := strings.ToLower(filepath.Ext(path))
	c, ok := syntaxRegistry[ext]
	if !ok {
		return SyntaxResult{Checked: false}
	}
	wasOK, _, _, _ := c.Check(before)
	nowOK, line, col, msg := c.Check(after)
	if wasOK && !nowOK {
		return SyntaxResult{Checked: true, NewlyBroken: true, Line: line, Col: col, Message: msg}
	}
	return SyntaxResult{Checked: true}
}

// goChecker parses Go with the standard library's own parser.
type goChecker struct{}

func (goChecker) Langs() []string { return []string{".go"} }

func (goChecker) Check(src []byte) (bool, int, int, string) {
	fset := token.NewFileSet()
	_, err := parser.ParseFile(fset, "src.go", src, parser.SkipObjectResolution)
	if err == nil {
		return true, 0, 0, ""
	}
	if el, isList := err.(scanner.ErrorList); isList && len(el) > 0 {
		e := el[0]
		return false, e.Pos.Line, e.Pos.Column, e.Msg
	}
	return false, 1, 1, err.Error()
}

// jsonChecker validates JSON and maps the byte offset of a syntax error to a
// line and column.
type jsonChecker struct{}

func (jsonChecker) Langs() []string { return []string{".json"} }

func (jsonChecker) Check(src []byte) (bool, int, int, string) {
	if json.Valid(src) {
		return true, 0, 0, ""
	}
	var v any
	err := json.Unmarshal(src, &v)
	if err == nil {
		return true, 0, 0, ""
	}
	if se, ok := err.(*json.SyntaxError); ok {
		line, col := offsetToLineCol(src, int(se.Offset))
		return false, line, col, se.Error()
	}
	return false, 1, 1, err.Error()
}

// offsetToLineCol converts a 0-based byte offset to a 1-based line and column.
func offsetToLineCol(src []byte, off int) (int, int) {
	if off < 0 {
		off = 0
	}
	if off > len(src) {
		off = len(src)
	}
	line := 1 + bytes.Count(src[:off], []byte{'\n'})
	lastNL := bytes.LastIndexByte(src[:off], '\n')
	col := off - lastNL // works when lastNL is -1 (col = off+1 from start)
	return line, col
}
