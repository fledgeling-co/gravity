package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/tui"
)

func makeAttachTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 0x8A, G: 0xB4, B: 0xF8, A: 0xff})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func assertAttachErrReason(t *testing.T, err error, want errs.Reason) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %s, got nil", want)
	}
	var ge *errs.Error
	if !errors.As(err, &ge) {
		t.Fatalf("expected *errs.Error(%s), got %T: %v", want, err, err)
	}
	if ge.Reason != want {
		t.Fatalf("reason = %q, want %q (msg: %s)", ge.Reason, want, ge.Message)
	}
}

func TestBuildMultimodalPartsInlineAndPathBacked(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}

	pngBytes := makeAttachTestPNG(t, 40, 20)
	pdfBytes := []byte("%PDF-1.7\n1 0 obj << /Type /Page >> endobj\n2 0 obj << /Type /Page >> endobj\n%%EOF\n")
	pdfPath := filepath.Join(dir, "architecture.pdf")
	if err := os.WriteFile(pdfPath, pdfBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	tray := tui.NewMediaTray(tui.MediaPasteConfig{Home: home})
	if _, err := tray.AddBytes(pngBytes, ""); err != nil {
		t.Fatalf("AddBytes: %v", err)
	}
	if _, err := tray.AddFile(pdfPath); err != nil {
		t.Fatalf("AddFile: %v", err)
	}

	parts, err := BuildMultimodalParts("review these", tray.Attachments(), MediaAttachOptions{
		MaxBytes: tui.DefaultMaxAttachmentBytes,
		Home:     home,
	})
	if err != nil {
		t.Fatalf("BuildMultimodalParts: %v", err)
	}
	if len(parts) != 3 {
		t.Fatalf("len(parts) = %d, want 3", len(parts))
	}
	if parts[0].Text != "review these" || parts[0].InlineData != nil {
		t.Fatalf("unexpected text part: %+v", parts[0])
	}

	// Verify exact Gemini generateContent inlineData JSON wire schema.
	wire, err := json.Marshal(parts)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(wire, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	imgWire := decoded[1]["inlineData"].(map[string]any)
	if imgWire["mimeType"] != "image/png" {
		t.Fatalf("img mimeType = %v, want image/png", imgWire["mimeType"])
	}
	rawPNG, err := base64.StdEncoding.DecodeString(imgWire["data"].(string))
	if err != nil || !bytes.Equal(rawPNG, pngBytes) {
		t.Fatalf("decoded PNG bytes mismatch (err=%v)", err)
	}

	pdfWire := decoded[2]["inlineData"].(map[string]any)
	if pdfWire["mimeType"] != "application/pdf" {
		t.Fatalf("pdf mimeType = %v, want application/pdf", pdfWire["mimeType"])
	}
	rawPDF, err := base64.StdEncoding.DecodeString(pdfWire["data"].(string))
	if err != nil || !bytes.Equal(rawPDF, pdfBytes) {
		t.Fatalf("decoded PDF bytes mismatch (err=%v)", err)
	}

	// Summary fallback model.Parts must never leak raw filesystem paths.
	modelParts := BuildModelPartsWithAttachmentSummary("review these", parts)
	if len(modelParts) != 3 {
		t.Fatalf("len(modelParts) = %d, want 3", len(modelParts))
	}
	for _, p := range modelParts {
		if strings.Contains(p.Text, dir) {
			t.Fatalf("model.Part leaked raw path: %q", p.Text)
		}
	}
}

func TestBuildMultimodalPartsSecurityAndErrors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	pngBytes := makeAttachTestPNG(t, 16, 16)
	sshSecret := filepath.Join(sshDir, "key.png")
	if err := os.WriteFile(sshSecret, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	symToSSH := filepath.Join(dir, "sym.png")
	if err := os.Symlink(sshSecret, symToSSH); err != nil {
		t.Fatal(err)
	}

	opts := MediaAttachOptions{MaxBytes: 1024 * 1024, Home: home}

	t.Run("SBX-3 symlink denied at send time", func(t *testing.T) {
		_, err := BuildMultimodalParts("hi", []tui.MediaAttachment{
			{ID: "#1", Path: symToSSH, MIMEType: "image/png"},
		}, opts)
		assertAttachErrReason(t, err, errs.ReasonPathOutsideWorkspace)
	})

	t.Run("oversize inline attachment rejected", func(t *testing.T) {
		_, err := BuildMultimodalParts("hi", []tui.MediaAttachment{
			{ID: "#1", MIMEType: "image/png", Data: pngBytes},
		}, MediaAttachOptions{MaxBytes: int64(len(pngBytes) - 1), Home: home})
		assertAttachErrReason(t, err, errs.ReasonMediaTooLarge)
	})

	t.Run("MIME spoof mismatch rejected", func(t *testing.T) {
		_, err := BuildMultimodalParts("hi", []tui.MediaAttachment{
			{ID: "#1", MIMEType: "application/pdf", Data: pngBytes},
		}, opts)
		assertAttachErrReason(t, err, errs.ReasonMediaUnsupported)
	})
}

func TestMediaAndVoiceConfigWiring(t *testing.T) {
	t.Parallel()

	r := config.New().WithEnv(func(string) string { return "" })
	if got := MaxAttachmentBytesFromResolver(r); got != 20*1024*1024 {
		t.Fatalf("default max bytes = %d, want 20 MiB", got)
	}
	if VoiceEnabledFromResolver(r) {
		t.Fatal("voice.enabled should default to false")
	}

	// Hostile repo cannot enable voice or raise media.max_attachment_mb (CFG-3).
	r.SetRepo("voice.enabled", "true")
	r.SetRepo("media.max_attachment_mb", "500")
	if VoiceEnabledFromResolver(r) {
		t.Fatal("hostile repo enabled voice.enabled")
	}
	if got := MaxAttachmentBytesFromResolver(r); got != 20*1024*1024 {
		t.Fatalf("hostile repo raised max bytes to %d", got)
	}

	// Repo MAY lower media.max_attachment_mb.
	r.SetRepo("media.max_attachment_mb", "5")
	if got := MaxAttachmentBytesFromResolver(r); got != 5*1024*1024 {
		t.Fatalf("repo narrowed max bytes = %d, want 5 MiB", got)
	}

	// Disabled voice service fails closed with VOICE_UNAVAILABLE.
	disabledSvc := NewVoiceServiceFromConfig(r, "AIzaSyFakeKey1234567890123456789012345", "", nil, nil)
	assertAttachErrReason(t, disabledSvc.Available(), errs.ReasonVoiceUnavailable)
	_, err := disabledSvc.Transcribe(context.Background(), "/tmp/nonexistent.wav")
	assertAttachErrReason(t, err, errs.ReasonVoiceUnavailable)

	// Explicit user opt-in enables the voice service.
	r.SetUser("voice.enabled", "true")
	if !VoiceEnabledFromResolver(r) {
		t.Fatal("user opt-in voice.enabled=true did not take effect")
	}
	enabledSvc := NewVoiceServiceFromConfig(r, "AIzaSyFakeKey1234567890123456789012345", "gemini-2.5-flash", nil, nil)
	if !enabledSvc.Enabled() {
		t.Fatal("expected enabled voice service after user opt-in")
	}
}

func TestVoiceServiceHonoursGravityAPIHost(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"routed via custom host"}]}}]}`))
	}))
	defer srv.Close()

	// Origin-only GRAVITY_API_HOST appends /v1beta.
	t.Setenv("GRAVITY_API_HOST", srv.URL)
	if got := voiceBaseURL(); got != srv.URL+"/v1beta" {
		t.Fatalf("voiceBaseURL() = %q, want %q", got, srv.URL+"/v1beta")
	}

	r := config.New().WithEnv(func(string) string { return "" })
	r.SetUser("voice.enabled", "true")
	svc := NewVoiceServiceFromConfig(r, "AIzaSyFakeKey1234567890123456789012345", "gemini-2.5-flash", nil, nil)

	wav := make([]byte, 48)
	copy(wav[0:4], "RIFF")
	binary.LittleEndian.PutUint32(wav[4:8], 40)
	copy(wav[8:12], "WAVE")
	wavPath := filepath.Join(t.TempDir(), "sample.wav")
	if err := os.WriteFile(wavPath, wav, 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := svc.Transcribe(context.Background(), wavPath)
	if err != nil {
		t.Fatalf("Transcribe via GRAVITY_API_HOST: %v", err)
	}
	if got != "routed via custom host" {
		t.Fatalf("transcript = %q, want %q", got, "routed via custom host")
	}
	if gotPath != "/v1beta/models/gemini-2.5-flash:generateContent" {
		t.Fatalf("request path = %q, want /v1beta/models/gemini-2.5-flash:generateContent", gotPath)
	}

	// Host already carrying /v1beta must not double-append.
	t.Setenv("GRAVITY_API_HOST", srv.URL+"/v1beta")
	if got := voiceBaseURL(); got != srv.URL+"/v1beta" {
		t.Fatalf("voiceBaseURL() with /v1beta = %q, want %q", got, srv.URL+"/v1beta")
	}
}
