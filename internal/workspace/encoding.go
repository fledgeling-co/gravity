package workspace

import (
	"strings"
	"unicode/utf8"
)

// Encoding and line-ending detection (WS-4): Gravity reads UTF-8, UTF-16 and
// Latin-1, writes back in the file's original encoding, and keeps its
// line-ending style and trailing-newline state, so an edit never rewrites a
// whole file's line endings.

// Encoding is a detected text encoding.
type Encoding string

const (
	EncUTF8    Encoding = "utf-8"
	EncUTF16LE Encoding = "utf-16le"
	EncUTF16BE Encoding = "utf-16be"
	EncLatin1  Encoding = "latin-1"
	EncUnknown Encoding = "unknown"
)

// DetectEncoding detects a text file's encoding from its BOM or byte content
// (WS-4). A file that is neither valid UTF-8 nor BOM-marked is read as Latin-1,
// which accepts every byte.
func DetectEncoding(data []byte) Encoding {
	switch {
	case len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF:
		return EncUTF8
	case len(data) >= 2 && data[0] == 0xFF && data[1] == 0xFE:
		return EncUTF16LE
	case len(data) >= 2 && data[0] == 0xFE && data[1] == 0xFF:
		return EncUTF16BE
	case utf8.Valid(data):
		return EncUTF8
	default:
		return EncLatin1
	}
}

// LineEnding is a file's newline style.
type LineEnding string

const (
	LF   LineEnding = "lf"
	CRLF LineEnding = "crlf"
)

// DetectLineEnding reports a file's dominant line ending (WS-4): CRLF when any
// \r\n is present, else LF.
func DetectLineEnding(data []byte) LineEnding {
	if strings.Contains(string(data), "\r\n") {
		return CRLF
	}
	return LF
}

// HasTrailingNewline reports whether the content ends with a newline (WS-4).
func HasTrailingNewline(data []byte) bool {
	return len(data) > 0 && data[len(data)-1] == '\n'
}

// ApplyLineEnding rewrites content to the given line ending, preserving the
// trailing-newline state of the original (WS-4). The caller normalises to LF
// internally and uses this on write.
func ApplyLineEnding(content string, ending LineEnding) string {
	// normalise to LF first
	content = strings.ReplaceAll(content, "\r\n", "\n")
	if ending == CRLF {
		content = strings.ReplaceAll(content, "\n", "\r\n")
	}
	return content
}
