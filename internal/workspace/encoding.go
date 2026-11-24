package workspace

import (
	"strings"
	"unicode/utf16"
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

// Decode turns a file's bytes into text by its detected encoding (WS-4): UTF-8
// as is, UTF-16 by its BOM, anything else as Latin-1. It returns the encoding so
// a write can restore it.
func Decode(data []byte) (string, Encoding) {
	enc := DetectEncoding(data)
	switch enc {
	case EncUTF16LE, EncUTF16BE:
		b := data
		if len(b) >= 2 && ((b[0] == 0xFF && b[1] == 0xFE) || (b[0] == 0xFE && b[1] == 0xFF)) {
			b = b[2:]
		}
		u := make([]uint16, len(b)/2)
		for i := range u {
			if enc == EncUTF16LE {
				u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
			} else {
				u[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
			}
		}
		return string(utf16.Decode(u)), enc
	case EncLatin1:
		r := make([]rune, len(data))
		for i, c := range data {
			r[i] = rune(c)
		}
		return string(r), enc
	}
	return string(data), EncUTF8
}

// Encode turns text back into bytes in enc (WS-4). UTF-16 is written with a BOM;
// a character Latin-1 cannot hold is written as '?', which is the honest loss
// for a file that was Latin-1 to begin with.
func Encode(s string, enc Encoding) []byte {
	switch enc {
	case EncUTF16LE, EncUTF16BE:
		u := utf16.Encode([]rune(s))
		out := make([]byte, 0, 2+2*len(u))
		if enc == EncUTF16LE {
			out = append(out, 0xFF, 0xFE)
			for _, c := range u {
				out = append(out, byte(c), byte(c>>8))
			}
		} else {
			out = append(out, 0xFE, 0xFF)
			for _, c := range u {
				out = append(out, byte(c>>8), byte(c))
			}
		}
		return out
	case EncLatin1:
		out := make([]byte, 0, len(s))
		for _, r := range s {
			if r > 0xFF {
				r = '?'
			}
			out = append(out, byte(r))
		}
		return out
	}
	return []byte(s)
}

// Normalize decodes a file and turns CRLF into LF, returning what is needed to
// restore it on write (WS-4): the encoding and the line ending.
func Normalize(data []byte) (text string, enc Encoding, ending LineEnding) {
	text, enc = Decode(data)
	ending = DetectLineEnding([]byte(text))
	return strings.ReplaceAll(text, "\r\n", "\n"), enc, ending
}

// Restore re-applies a file's line ending and encoding to LF text (WS-4).
func Restore(text string, enc Encoding, ending LineEnding) []byte {
	if ending == CRLF {
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	return Encode(text, enc)
}
