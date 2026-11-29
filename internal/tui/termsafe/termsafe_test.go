package termsafe

import (
	"strings"
	"testing"
)

func TestSanitizeStripsAllEscapeFamiliesAndBidi(t *testing.T) {
	cases := []struct {
		name string
		in   string
		opts Opts
		want string
	}{
		{"plain_fastpath", "hello world\nline 2", MultiLine, "hello world\nline 2"},
		{"csi_7bit", "a\x1b[31;1mred\x1b[0mb", Collapsed, "aredb"},
		{"osc_bel", "a\x1b]52;c;ZXY=\x07b", Collapsed, "ab"},
		{"osc_st_7bit", "a\x1b]0;title\x1b\\b", Collapsed, "ab"},
		{"osc_st_8bit_utf8", "a\u009d52;c;ZXY=\u009cb", Collapsed, "ab"},
		{"osc_st_8bit_raw", "a\x9d0;pwn\x9cb", Collapsed, "ab"},
		{"csi_8bit_utf8", "a\u009b2J\u009b31mb", Collapsed, "ab"},
		{"csi_8bit_raw", "a\x9b31mb", Collapsed, "ab"},
		{"dcs_apc_pm_sos_7bit", "a\x1bPdcs\x1b\\b\x1b_apc\x1b\\c\x1b^pm\x1b\\d\x1bXsos\x1b\\e", Collapsed, "abcde"},
		{"dcs_apc_pm_sos_8bit", "a\u0090dcs\u009cb\u009fapc\u009cc\u009epm\u009cd\u0098sos\u009ce", Collapsed, "abcde"},
		{"unclosed_osc_ends_at_newline", "a\x1b]52;c;unclosed\nb", MultiLine, "a\nb"},
		{"unclosed_osc_aborted_by_esc", "a\x1b]0;half\x1b[31mred", Collapsed, "ared"},
		{"bidi_and_bom", "a\u202eb\u2066c\u200ed\u200fe\u061cf\ufeffg", Collapsed, "abcdefg"},
		{"multiline_keeps_lf_expands_tab", "a\tb\nc", MultiLine, "a    b\nc"},
		{"singleline_flattens_lf_cr", "a\r\nb", SingleLine, "a  b"},
		{"max_runes_multibyte_utf8", "日本語テスト", Opts{Collapse: true, MaxRunes: 3, Ellipsis: "…"}, "日本語…"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Sanitize(tc.in, tc.opts)
			if got != tc.want {
				t.Errorf("Sanitize(%q) = %q, want %q", tc.in, got, tc.want)
			}
			for _, r := range got {
				if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
					t.Errorf("control rune U+%04X leaked into %q", r, got)
				}
			}
		})
	}
	if got := Inline("  hello\t\x1b[31mworld\n\x1b]0;x\x07  "); got != "hello world" {
		t.Fatalf("Inline = %q, want %q", got, "hello world")
	}
	if strings.ContainsRune(Inline("raw\x85nel"), 0x85) {
		t.Fatal("raw C1 NEL leaked")
	}
}
