package tui

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/theme"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 0x19, G: 0x67, B: 0xD2, A: 0xff})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func makeTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 0x81, G: 0xC9, B: 0x95, A: 0xff})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 75}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

func makeTestWebPVP8(w, h int) []byte {
	payload := make([]byte, 10)
	payload[0] = 0x10 // keyframe bit 0 == 0
	payload[3] = 0x9d
	payload[4] = 0x01
	payload[5] = 0x2a
	binary.LittleEndian.PutUint16(payload[6:8], uint16(w))
	binary.LittleEndian.PutUint16(payload[8:10], uint16(h))
	return wrapRIFFWebP("VP8 ", payload)
}

func makeTestWebPVP8L(w, h int) []byte {
	payload := make([]byte, 5)
	payload[0] = 0x2f
	bits := uint32((w-1)&0x3fff) | (uint32((h-1)&0x3fff) << 14)
	binary.LittleEndian.PutUint32(payload[1:5], bits)
	return wrapRIFFWebP("VP8L", payload)
}

func makeTestWebPVP8X(w, h int) []byte {
	payload := make([]byte, 10)
	wm := uint32(w - 1)
	hm := uint32(h - 1)
	payload[4] = byte(wm)
	payload[5] = byte(wm >> 8)
	payload[6] = byte(wm >> 16)
	payload[7] = byte(hm)
	payload[8] = byte(hm >> 8)
	payload[9] = byte(hm >> 16)
	return wrapRIFFWebP("VP8X", payload)
}

func wrapRIFFWebP(fourCC string, payload []byte) []byte {
	paddedLen := len(payload) + (len(payload) & 1)
	out := make([]byte, 12+8+paddedLen)
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(4+8+paddedLen))
	copy(out[8:12], "WEBP")
	copy(out[12:16], fourCC)
	binary.LittleEndian.PutUint32(out[16:20], uint32(len(payload)))
	copy(out[20:], payload)
	return out
}

func makeTestPDF(pages int) []byte {
	var b strings.Builder
	b.WriteString("%PDF-1.7\n")
	fmt.Fprintf(&b, "1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj\n")
	fmt.Fprintf(&b, "2 0 obj << /Type /Pages /Count %d >> endobj\n", pages)
	for i := 0; i < pages; i++ {
		fmt.Fprintf(&b, "%d 0 obj << /Type /Page /Parent 2 0 R >> endobj\n", i+3)
	}
	b.WriteString("%%EOF\n")
	return []byte(b.String())
}

func assertErrReason(t *testing.T, err error, want errs.Reason) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with reason %s, got nil", want)
	}
	var ge *errs.Error
	if !errors.As(err, &ge) {
		t.Fatalf("expected *errs.Error (%s), got %T: %v", want, err, err)
	}
	if ge.Reason != want {
		t.Fatalf("error reason = %q, want %q (msg: %s)", ge.Reason, want, ge.Message)
	}
}

func TestInspectMediaBytesSupportedFormats(t *testing.T) {
	t.Parallel()

	t.Run("PNG dimensions", func(t *testing.T) {
		meta, err := InspectMediaBytes(makeTestPNG(t, 1280, 720), "shot.png")
		if err != nil {
			t.Fatalf("InspectMediaBytes(PNG): %v", err)
		}
		if meta.MIMEType != "image/png" || meta.Kind != "image" || meta.Width != 1280 || meta.Height != 720 {
			t.Fatalf("unexpected PNG meta: %+v", meta)
		}
		if got := FormatMediaChipLabel(1, meta); got != "[image #1 1280×720]" {
			t.Fatalf("chip label = %q, want [image #1 1280×720]", got)
		}
	})

	t.Run("JPEG dimensions", func(t *testing.T) {
		meta, err := InspectMediaBytes(makeTestJPEG(t, 640, 480), "photo.jpeg")
		if err != nil {
			t.Fatalf("InspectMediaBytes(JPEG): %v", err)
		}
		if meta.MIMEType != "image/jpeg" || meta.Width != 640 || meta.Height != 480 {
			t.Fatalf("unexpected JPEG meta: %+v", meta)
		}
	})

	t.Run("WebP VP8/VP8L/VP8X", func(t *testing.T) {
		cases := []struct {
			name string
			data []byte
			w, h int
		}{
			{"VP8", makeTestWebPVP8(320, 240), 320, 240},
			{"VP8L", makeTestWebPVP8L(800, 600), 800, 600},
			{"VP8X", makeTestWebPVP8X(1920, 1080), 1920, 1080},
		}
		for _, tc := range cases {
			meta, err := InspectMediaBytes(tc.data, "img.webp")
			if err != nil {
				t.Fatalf("%s: InspectMediaBytes failed: %v", tc.name, err)
			}
			if meta.MIMEType != "image/webp" || meta.Width != tc.w || meta.Height != tc.h {
				t.Fatalf("%s: got %+v, want %dx%d", tc.name, meta, tc.w, tc.h)
			}
		}
	})

	t.Run("PDF leaf page count", func(t *testing.T) {
		meta, err := InspectMediaBytes(makeTestPDF(14), "spec.pdf")
		if err != nil {
			t.Fatalf("InspectMediaBytes(PDF): %v", err)
		}
		if meta.MIMEType != "application/pdf" || meta.Kind != "pdf" || meta.Pages != 14 {
			t.Fatalf("unexpected PDF meta: %+v", meta)
		}
		if got := FormatMediaChipLabel(1, meta); got != "[pdf #1 14p]" {
			t.Fatalf("chip label = %q, want [pdf #1 14p]", got)
		}
	})

	t.Run("PDF Count fallback when compressed object streams hide leaf pages", func(t *testing.T) {
		raw := []byte("%PDF-1.7\n1 0 obj << /Type /Pages /Count 7 >> endobj\n%%EOF\n")
		meta, err := InspectMediaBytes(raw, "compressed.pdf")
		if err != nil {
			t.Fatalf("InspectMediaBytes: %v", err)
		}
		if meta.Pages != 7 {
			t.Fatalf("pages = %d, want 7", meta.Pages)
		}
	})
}

func TestInspectMediaBytesRejectsSpoofedAndCorruptInputs(t *testing.T) {
	t.Parallel()

	pngBytes := makeTestPNG(t, 16, 16)
	pdfBytes := makeTestPDF(2)

	cases := []struct {
		name string
		data []byte
		file string
	}{
		{"empty", nil, "empty.png"},
		{"shell script disguised as png", []byte("#!/bin/sh\nrm -rf /\n"), "evil.png"},
		{"html disguised as pdf", []byte("<html><body>hello</body></html>"), "evil.pdf"},
		{"pdf disguised with png extension", pdfBytes, "fake.png"},
		{"png disguised with pdf extension", pngBytes, "fake.pdf"},
		{"png disguised with sh extension", pngBytes, "payload.sh"},
		{"truncated png", pngBytes[:16], "short.png"},
		{"malformed jpeg without SOF", []byte{0xff, 0xd8, 0xff, 0xd9}, "bad.jpg"},
		{"corrupt webp header", []byte("RIFF\x10\x00\x00\x00WEBPNOPE\x00\x00\x00\x00"), "bad.webp"},
		{"invalid pdf version", []byte("%PDF-x.y\n"), "bad.pdf"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := InspectMediaBytes(tc.data, tc.file)
			assertErrReason(t, err, errs.ReasonMediaUnsupported)
		})
	}
}

func TestMediaTraySizeEnforcement(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	pngBytes := makeTestPNG(t, 100, 100)
	filePath := filepath.Join(dir, "big.png")
	if err := os.WriteFile(filePath, pngBytes, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	tray := NewMediaTray(MediaPasteConfig{
		MaxBytes: int64(len(pngBytes) - 1),
		Home:     filepath.Join(dir, "home"),
	})

	if _, err := tray.AddFile(filePath); err == nil {
		t.Fatal("expected oversize file error")
	} else {
		assertErrReason(t, err, errs.ReasonMediaTooLarge)
	}

	if _, err := tray.AddBytes(pngBytes, ""); err == nil {
		t.Fatal("expected oversize inline bytes error")
	} else {
		assertErrReason(t, err, errs.ReasonMediaTooLarge)
	}

	if tray.Count() != 0 {
		t.Fatalf("oversize attachments must not mutate tray; count = %d", tray.Count())
	}
}

func TestMediaPathSBX3CredentialDenyAndSymlinks(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	realHome := filepath.Join(root, "real-home")
	sshDir := filepath.Join(realHome, ".ssh")
	awsDir := filepath.Join(realHome, ".aws")
	keychainDir := filepath.Join(realHome, "Library", "Keychains")
	workDir := filepath.Join(root, "workspace")
	for _, d := range []string{sshDir, awsDir, keychainDir, workDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("MkdirAll(%s): %v", d, err)
		}
	}

	// Put valid PNG bytes inside denied credential locations to prove denial
	// happens on path policy even when file contents are a valid image.
	validPNG := makeTestPNG(t, 32, 32)
	sshSecret := filepath.Join(sshDir, "id_ed25519.png")
	awsSecret := filepath.Join(awsDir, "creds.png")
	keychainSecret := filepath.Join(keychainDir, "login.png")
	for _, p := range []string{sshSecret, awsSecret, keychainSecret} {
		if err := os.WriteFile(p, validPNG, 0o600); err != nil {
			t.Fatalf("WriteFile(%s): %v", p, err)
		}
	}

	// Symlinked $HOME (mirrors macOS /var -> /private/var or symlinked user home).
	linkHome := filepath.Join(root, "link-home")
	if err := os.Symlink(realHome, linkHome); err != nil {
		t.Fatalf("Symlink(linkHome): %v", err)
	}

	// Symlink inside workspace pointing to ~/.ssh/id_ed25519.png.
	symlinkToSSH := filepath.Join(workDir, "innocent.png")
	if err := os.Symlink(sshSecret, symlinkToSSH); err != nil {
		t.Fatalf("Symlink(symlinkToSSH): %v", err)
	}

	// Broken symlink inside workspace pointing to nonexistent file under ~/.ssh.
	brokenSymlinkToSSH := filepath.Join(workDir, "broken.png")
	if err := os.Symlink(filepath.Join(sshDir, "missing.png"), brokenSymlinkToSSH); err != nil {
		t.Fatalf("Symlink(brokenSymlinkToSSH): %v", err)
	}

	// Symlinked directory pointing to ~/.aws.
	symlinkDirToAWS := filepath.Join(workDir, "aws-link")
	if err := os.Symlink(awsDir, symlinkDirToAWS); err != nil {
		t.Fatalf("Symlink(symlinkDirToAWS): %v", err)
	}

	cfg := MediaPasteConfig{
		Home:          linkHome,
		WorkspaceRoot: workDir,
	}

	deniedCases := []struct {
		name string
		path string
	}{
		{"direct ~/.ssh via real home", sshSecret},
		{"direct ~/.ssh via tilde", "~/.ssh/id_ed25519.png"},
		{"direct ~/.aws", awsSecret},
		{"direct Keychains", keychainSecret},
		{"symlink to ~/.ssh", symlinkToSSH},
		{"broken symlink to ~/.ssh", brokenSymlinkToSSH},
		{"symlinked parent dir to ~/.aws", filepath.Join(symlinkDirToAWS, "creds.png")},
	}

	for _, tc := range deniedCases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, err := ReadValidatedMediaFile(tc.path, cfg)
			assertErrReason(t, err, errs.ReasonPathOutsideWorkspace)
		})
	}

	t.Run("RequireWorkspace blocks outside file", func(t *testing.T) {
		outside := filepath.Join(root, "outside.png")
		if err := os.WriteFile(outside, validPNG, 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		strictCfg := cfg
		strictCfg.RequireWorkspace = true
		_, _, _, err := ReadValidatedMediaFile(outside, strictCfg)
		assertErrReason(t, err, errs.ReasonPathOutsideWorkspace)
	})

	t.Run("directory rejected as unsupported", func(t *testing.T) {
		_, _, _, err := ReadValidatedMediaFile(workDir, cfg)
		assertErrReason(t, err, errs.ReasonMediaUnsupported)
	})
}

func TestDetectPastedMediaPathsAndAddFromPaste(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{"single path", "/tmp/shot.png", []string{"/tmp/shot.png"}},
		{"shell escaped spaces", `/tmp/Screen\ Shot\ 1.png`, []string{"/tmp/Screen Shot 1.png"}},
		{"single quoted path", `'/tmp/my diagram.webp'`, []string{"/tmp/my diagram.webp"}},
		{"double quoted multiple", `"/tmp/a 1.png" "/tmp/b 2.pdf"`, []string{"/tmp/a 1.png", "/tmp/b 2.pdf"}},
		{"file URI with percent encoding", "file:///tmp/my%20spec.pdf", []string{"/tmp/my spec.pdf"}},
		{"file URI with literal percent", "file:///tmp/100%25.png", []string{"/tmp/100%.png"}},
		{"tilde path", "~/Desktop/capture.jpg", []string{"~/Desktop/capture.jpg"}},
		{"prose with path ignored", "please inspect /tmp/shot.png for layout bugs", nil},
		{"bare filename ignored", "screenshot.png", nil},
		{"unsupported extension ignored", "/tmp/notes.txt", nil},
		{"empty", "   ", nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DetectPastedMediaPaths(tc.raw)
			if len(got) != len(tc.want) {
				t.Fatalf("DetectPastedMediaPaths(%q) = %v, want %v", tc.raw, got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("index %d: got %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}

	// End-to-end AddFromPaste with real files & atomic failure on bad second file.
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "screen shot.png")
	pdfPath := filepath.Join(dir, "design.pdf")
	badPath := filepath.Join(dir, "spoof.png")
	if err := os.WriteFile(imgPath, makeTestPNG(t, 640, 360), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pdfPath, makeTestPDF(3), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badPath, []byte("not a png"), 0o600); err != nil {
		t.Fatal(err)
	}

	tray := NewMediaTray(MediaPasteConfig{Home: filepath.Join(dir, "home")})

	// Plain prose returns matched=false.
	added, matched, err := tray.AddFromPaste("hello world")
	if matched || err != nil || len(added) != 0 {
		t.Fatalf("plain prose: got (%v, %v, %v), want (nil, false, nil)", added, matched, err)
	}

	// Atomic failure when one dropped path is spoofed: tray stays empty.
	_, matched, err = tray.AddFromPaste(fmt.Sprintf("%q %q", imgPath, badPath))
	if !matched {
		t.Fatal("expected matched=true for dropped paths")
	}
	assertErrReason(t, err, errs.ReasonMediaUnsupported)
	if tray.Count() != 0 {
		t.Fatalf("atomic failure should leave tray empty, got %d", tray.Count())
	}

	// Valid multi-file drop attaches both.
	added, matched, err = tray.AddFromPaste(fmt.Sprintf("%q %q", imgPath, pdfPath))
	if !matched || err != nil {
		t.Fatalf("valid drop failed: matched=%v err=%v", matched, err)
	}
	if len(added) != 2 {
		t.Fatalf("added len = %d, want 2", len(added))
	}
	if added[0].Label != "[image #1 640×360]" || added[1].Label != "[pdf #2 3p]" {
		t.Fatalf("unexpected labels: %q, %q", added[0].Label, added[1].Label)
	}
	if added[0].Data != nil {
		t.Fatal("path-backed attachment should keep Data nil until transmit")
	}
}

func TestClipboardPasteIsStrictlyOnDemand(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	clipBytes := makeTestPNG(t, 64, 32)
	tray := NewMediaTray(MediaPasteConfig{
		ClipboardReader: func(_ context.Context) ([]byte, error) {
			calls.Add(1)
			return clipBytes, nil
		},
	})

	// Creating the tray and inspecting/rendering it must NEVER poll the clipboard.
	_ = tray.Count()
	_ = tray.Attachments()
	_ = tray.Render(80, theme.Caps{NoColor: true}, theme.ModeDark)
	if calls.Load() != 0 {
		t.Fatalf("clipboard reader invoked %d times without explicit paste", calls.Load())
	}

	// Explicit PasteClipboard invokes ClipboardReader exactly once.
	att, err := tray.PasteClipboard(context.Background())
	if err != nil {
		t.Fatalf("PasteClipboard: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("clipboard reader calls = %d, want 1", calls.Load())
	}
	if att.Path != "" || att.MIMEType != "image/png" || len(att.Data) != len(clipBytes) {
		t.Fatalf("unexpected clipboard attachment: %+v", att)
	}
	if att.Label != "[image #1 64×32]" {
		t.Fatalf("label = %q, want [image #1 64×32]", att.Label)
	}

	// Removal operations work cleanly.
	if !tray.Remove("#1") || tray.Count() != 0 {
		t.Fatalf("Remove(#1) failed; count=%d", tray.Count())
	}
	if tray.Remove("#1") {
		t.Fatal("second Remove(#1) should return false")
	}
}

func TestMediaChipsWCAGSanitizationNoColorAnd80x24(t *testing.T) {
	t.Parallel()

	// 1. WCAG-AA >= 4.5:1 contrast check for BOTH dark and light themes.
	for _, tc := range []struct {
		name string
		mode theme.Mode
	}{
		{"dark", theme.ModeDark},
		{"light", theme.ModeLight},
	} {
		pal := ResolveMediaChipPalette(theme.Caps{TrueColor: true}, tc.mode)
		checks := map[string]theme.Color{
			"ImageChip": pal.ImageChip,
			"PDFChip":   pal.PDFChip,
			"Hint":      pal.Hint,
			"Error":     pal.Error,
		}
		for role, fg := range checks {
			ratio := theme.ContrastRatio(fg, pal.Surface)
			if ratio < 4.5 {
				t.Errorf("%s theme %s contrast %.2f < 4.5 (fg=%s surface=%s)",
					tc.name, role, ratio, fg.Hex(), pal.Surface.Hex())
			}
		}
	}

	// 2. Untrusted ANSI/OSC/C1 escapes in chip labels are stripped (SEC-3).
	items := []MediaAttachment{
		{
			ID:       "#1",
			MIMEType: "image/png",
			Label:    "\x1b]0;pwned-title\x07\x1b]52;c;ZGF0YQ==\x1b\\\x1b[31m[image #1 1280×720]\x1b[0m",
		},
		{
			ID:       "#2",
			MIMEType: "application/pdf",
			Label:    "\u009b31m[pdf #2 14p]\x1b]0;unclosed-osc",
		},
	}

	plain := RenderMediaChips(items, 80, theme.Caps{NoColor: true}, theme.ModeDark)
	if strings.ContainsRune(plain, '\x1b') {
		t.Fatalf("NO_COLOR output contains ESC byte: %q", plain)
	}
	if strings.Contains(plain, "pwned-title") || strings.Contains(plain, "unclosed-osc") {
		t.Fatalf("OSC payload leaked into chip output: %q", plain)
	}
	if !strings.Contains(plain, "[image #1 1280×720]") || !strings.Contains(plain, "[pdf #2 14p]") {
		t.Fatalf("expected sanitized chip labels in output: %q", plain)
	}

	// 3. Width-bounded wrapping at 80 and narrow 24 columns (80x24 + narrow).
	for _, w := range []int{80, 24} {
		for _, mode := range []theme.Mode{theme.ModeDark, theme.ModeLight} {
			out := RenderMediaChips(items, w, theme.Caps{TrueColor: true}, mode)
			for _, line := range strings.Split(out, "\n") {
				if lw := lipgloss.Width(line); lw > w {
					t.Errorf("width=%d mode=%v line width %d > %d: %q", w, mode, lw, w, line)
				}
			}
		}
	}
}

// TestClipboardOversizeHelperProcess writes more than maxBytes + OS pipe buffer
// to stdout so TestRunBoundedClipboardCmdOversizeNoDeadlock verifies fast
// ReasonMediaTooLarge without blocking on pipe backpressure until timeout.
func TestClipboardOversizeHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_CLIP_OVERSIZE_HELPER") != "1" {
		return
	}
	chunk := bytes.Repeat([]byte("A"), 64*1024)
	for i := 0; i < 8; i++ { // 512 KiB > macOS/Linux pipe buffer + 1 KiB limit
		if _, err := os.Stdout.Write(chunk); err != nil {
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func TestRunBoundedClipboardCmdOversizeNoDeadlock(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("GO_WANT_CLIP_OVERSIZE_HELPER", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	start := time.Now()
	_, err = runBoundedClipboardCmd(ctx, 1024, exe, "-test.run=^TestClipboardOversizeHelperProcess$")
	elapsed := time.Since(start)
	assertErrReason(t, err, errs.ReasonMediaTooLarge)
	if elapsed > 2*time.Second {
		t.Fatalf("oversize clipboard read took %v (possible pipe deadlock)", elapsed)
	}
}

func TestWave3Fix2_ClipboardRaceQueuedMediaLeakAndAtomicTrayClear(t *testing.T) {
	pngBytes := makeTestPNG(t, 24, 16)
	wsDir := t.TempDir()
	ws, err := workspace.New(wsDir)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}

	// 1. Concurrent Ctrl+V clipboard read + View()/Render() must be race-free
	// and only mutate m.mediaTray on the Bubble Tea Update loop.
	m := New(
		true,
		WithContext("gemini-4-hydrogen", "ask", wsDir),
		WithMediaPasteConfig(MediaPasteConfig{
			WorkspaceRoot: wsDir,
			ClipboardReader: func(ctx context.Context) ([]byte, error) {
				time.Sleep(5 * time.Millisecond)
				return pngBytes, nil
			},
		}),
		WithMediaRunner(func(ctx context.Context, prompt string, attachments []MediaAttachment) <-chan SessionEvent {
			ch := make(chan SessionEvent, 1)
			ch <- EvDone{Text: "ok"}
			close(ch)
			return ch
		}),
	)
	m.ws = ws
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlV})
	m = next.(Model)
	if cmd == nil {
		t.Fatalf("expected non-nil tea.Cmd from Ctrl+V")
	}

	var wg sync.WaitGroup
	var clipMsg tea.Msg
	wg.Add(1)
	go func() {
		defer wg.Done()
		clipMsg = cmd()
	}()
	for i := 0; i < 20; i++ {
		_ = m.View()
		_ = m.mediaTray.Count()
		_ = m.mediaTray.Attachments()
		_ = m.mediaTray.Render(80, m.caps, m.themeMode)
	}
	wg.Wait()
	if m.mediaTray.Count() != 0 {
		t.Fatalf("mediaTray must not be mutated before Update receives mediaClipboardMsg, got count=%d", m.mediaTray.Count())
	}
	next, _ = m.Update(clipMsg)
	m = next.(Model)
	if m.mediaTray.Count() != 1 {
		t.Fatalf("expected 1 attachment after mediaClipboardMsg Update, got %d", m.mediaTray.Count())
	}

	// 2. Esc cancelling a queued prompt must delete its m.queuedMedia entry.
	m.running = true
	m, _ = m.submitOrQueuePrompt("queued media prompt")
	if m.promptQueue == nil || m.promptQueue.Len() != 1 {
		t.Fatalf("expected 1 queued prompt, got %v", m.promptQueue)
	}
	if len(m.queuedMedia) != 1 {
		t.Fatalf("expected 1 queuedMedia entry, got %d", len(m.queuedMedia))
	}
	if m.mediaTray.Count() != 0 {
		t.Fatalf("expected mediaTray cleared after successful queue enqueue, got %d", m.mediaTray.Count())
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(Model)
	if m.promptQueue.Len() != 0 {
		t.Fatalf("expected prompt queue empty after Esc cancel, got %d", m.promptQueue.Len())
	}
	if len(m.queuedMedia) != 0 {
		t.Fatalf("queuedMedia leaked entry after Esc cancel: %+v", m.queuedMedia)
	}

	// 3a. Refused submit when active runner has no media support must preserve mediaTray chips.
	mNoMedia := New(
		true,
		WithRunner(func(ctx context.Context, prompt string) <-chan SessionEvent {
			ch := make(chan SessionEvent, 1)
			ch <- EvDone{Text: "ok"}
			close(ch)
			return ch
		}),
		WithMediaPasteConfig(MediaPasteConfig{WorkspaceRoot: wsDir}),
	)
	if _, err := mNoMedia.mediaTray.AddBytes(pngBytes, "clipboard"); err != nil {
		t.Fatalf("AddBytes: %v", err)
	}
	mNoMedia, _ = mNoMedia.submitOrQueuePrompt("describe attached image")
	if mNoMedia.running {
		t.Fatalf("expected non-media runner submit with attachment to be refused")
	}
	if mNoMedia.mediaTray.Count() != 1 {
		t.Fatalf("mediaTray cleared despite unsupported-runner refusal; count=%d, want 1", mNoMedia.mediaTray.Count())
	}

	// 3b. Refused @file submit must preserve mediaTray chips.
	m.running = false
	if _, err := m.mediaTray.AddBytes(pngBytes, "clipboard"); err != nil {
		t.Fatalf("AddBytes: %v", err)
	}
	m, _ = m.submitOrQueuePrompt("inspect @does_not_exist_12345.go")
	if m.running {
		t.Fatalf("expected refused @file submit not to start turn")
	}
	if m.mediaTray.Count() != 1 {
		t.Fatalf("mediaTray cleared despite @file refusal; count=%d, want 1", m.mediaTray.Count())
	}
}
