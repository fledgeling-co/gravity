package tui

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/theme"
)

// Inline multimodal image and PDF paste support (PRD MM-1).
//
// Supported formats are verified strictly by magic bytes and structural headers
// (never by file extension alone):
//   - image/png  (PNG signature + IHDR width×height)
//   - image/jpeg (SOI + SOF0..SOF15 width×height)
//   - image/webp (RIFF/WEBP + VP8 / VP8L / VP8X width×height)
//   - application/pdf (%PDF- header + bounded page-count estimator)
//
// Security invariants:
//   - Zero background clipboard polling: clipboard reads happen strictly on
//     explicit user action via ReadClipboardImage / PasteClipboard.
//   - SBX-3 credential read-denies (~/.ssh, ~/.aws, ~/.config/gcloud, OS
//     keychains, shell history, etc.) are enforced before and after symlink
//     resolution, including broken symlinks and symlinked $HOME paths.
//   - Attachment size is bounded by media.max_attachment_mb (default 20 MB)
//     before reading full files into memory, plus io.LimitReader against TOCTOU.
//   - All rendered chip labels are stripped of ANSI/OSC/CSI escapes and C0/C1
//     control characters (SEC-3), WCAG-AA verified in light and dark modes, and
//     plain-text safe under NO_COLOR.

const (
	// DefaultMaxAttachmentMB matches config key media.max_attachment_mb.
	DefaultMaxAttachmentMB = 20
	// DefaultMaxAttachmentBytes is the default 20 MiB attachment ceiling.
	DefaultMaxAttachmentBytes int64 = DefaultMaxAttachmentMB * 1024 * 1024
	// DefaultClipboardTimeout bounds on-demand OS clipboard image reads.
	DefaultClipboardTimeout = 5 * time.Second

	maxImageDimension = 1 << 20 // 1,048,576 px sanity bound on corrupt headers
	maxSymlinkHops    = 40
)

var (
	rePDFTypePage   = regexp.MustCompile(`/Type\s*/Page(?:[^A-Za-z0-9_-]|$)`)
	rePDFPagesCount = regexp.MustCompile(`/Count\s+([1-9][0-9]{0,5})\b`)
)

// MediaMeta holds validated format and dimension/page metadata parsed purely in
// Go from raw image or PDF bytes.
type MediaMeta struct {
	MIMEType string // image/png, image/jpeg, image/webp, application/pdf
	Kind     string // "image" or "pdf"
	Width    int    // pixels (> 0 for images)
	Height   int    // pixels (> 0 for images)
	Pages    int    // estimated page count (>= 1 for PDFs)
}

// MediaPasteConfig configures multimodal attachment validation and explicit
// on-demand clipboard capture.
type MediaPasteConfig struct {
	// MaxBytes is the hard per-attachment size ceiling (media.max_attachment_mb).
	// Values <= 0 default to DefaultMaxAttachmentBytes (20 MiB).
	MaxBytes int64
	// Home overrides os.UserHomeDir() for SBX-3 credential read-deny checks.
	Home string
	// WorkspaceRoot is used to resolve relative pasted paths and, when
	// RequireWorkspace is true, to confine file attachments inside the workspace.
	WorkspaceRoot string
	// RequireWorkspace, when true, rejects files outside WorkspaceRoot.
	RequireWorkspace bool
	// ClipboardReader optionally overrides the on-demand OS clipboard image
	// capture (used in offline tests). Never invoked in the background.
	ClipboardReader func(ctx context.Context) ([]byte, error)
	// ClipboardTimeout bounds on-demand OS clipboard commands (default 5s).
	ClipboardTimeout time.Duration
}

func (c MediaPasteConfig) maxBytes() int64 {
	if c.MaxBytes <= 0 {
		return DefaultMaxAttachmentBytes
	}
	return c.MaxBytes
}

func (c MediaPasteConfig) homeDir() string {
	if strings.TrimSpace(c.Home) != "" {
		return c.Home
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return h
}

func (c MediaPasteConfig) clipboardTimeout() time.Duration {
	if c.ClipboardTimeout <= 0 {
		return DefaultClipboardTimeout
	}
	return c.ClipboardTimeout
}

// InspectMediaBytes validates magic bytes and parses image dimensions or PDF
// page count in pure Go. If filename is non-empty, its extension must not
// contradict the detected format (preventing extension spoofing).
func InspectMediaBytes(data []byte, filename string) (MediaMeta, error) {
	if len(data) == 0 {
		return MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
			"attachment is empty; expected a PNG, JPEG, WebP, or PDF file", nil)
	}

	var (
		meta MediaMeta
		err  error
	)
	switch {
	case bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		meta, err = parsePNGMeta(data)
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		meta, err = parseJPEGMeta(data)
	case len(data) >= 12 && bytes.Equal(data[0:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		meta, err = parseWebPMeta(data)
	case len(data) >= 8 && bytes.HasPrefix(data, []byte("%PDF-")):
		meta, err = parsePDFMeta(data)
	default:
		return MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
			"unsupported media format; only PNG, JPEG, WebP, and PDF attachments are supported",
			map[string]string{"file": sanitizeMediaText(filepath.Base(filename))})
	}
	if err != nil {
		return MediaMeta{}, err
	}

	if err := validateMediaExtension(filename, meta.MIMEType); err != nil {
		return MediaMeta{}, err
	}
	return meta, nil
}

func validateMediaExtension(filename, detectedMIME string) error {
	if strings.TrimSpace(filename) == "" {
		return nil
	}
	ext := strings.ToLower(filepath.Ext(filename))
	if ext == "" {
		return nil
	}
	expected := mimeForMediaExt(ext)
	if expected == "" {
		return errs.New(errs.ReasonMediaUnsupported,
			fmt.Sprintf("unsupported file extension %q; expected .png, .jpg, .jpeg, .webp, or .pdf", sanitizeMediaText(ext)),
			map[string]string{"extension": sanitizeMediaText(ext), "detectedMime": detectedMIME})
	}
	if expected != detectedMIME {
		return errs.New(errs.ReasonMediaUnsupported,
			fmt.Sprintf("file extension %q does not match detected content type %s", sanitizeMediaText(ext), detectedMIME),
			map[string]string{"extension": sanitizeMediaText(ext), "detectedMime": detectedMIME})
	}
	return nil
}

func mimeForMediaExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".pdf":
		return "application/pdf"
	default:
		return ""
	}
}

func parsePNGMeta(data []byte) (MediaMeta, error) {
	if len(data) < 24 {
		return MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
			"PNG header is truncated", map[string]string{"mimeType": "image/png"})
	}
	ihdrLen := binary.BigEndian.Uint32(data[8:12])
	if ihdrLen != 13 || string(data[12:16]) != "IHDR" {
		return MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
			"PNG file has an invalid IHDR chunk", map[string]string{"mimeType": "image/png"})
	}
	w := binary.BigEndian.Uint32(data[16:20])
	h := binary.BigEndian.Uint32(data[20:24])
	if w == 0 || h == 0 || w > maxImageDimension || h > maxImageDimension {
		return MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
			"PNG dimensions are invalid", map[string]string{"mimeType": "image/png"})
	}
	return MediaMeta{
		MIMEType: "image/png",
		Kind:     "image",
		Width:    int(w),
		Height:   int(h),
	}, nil
}

func isJPEGSOF(marker byte) bool {
	switch marker {
	case 0xc0, 0xc1, 0xc2, 0xc3,
		0xc5, 0xc6, 0xc7,
		0xc9, 0xca, 0xcb,
		0xcd, 0xce, 0xcf:
		return true
	default:
		return false
	}
}

func parseJPEGMeta(data []byte) (MediaMeta, error) {
	pos := 2 // skip SOI (0xff 0xd8)
	for pos < len(data) {
		if data[pos] != 0xff {
			return MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
				"JPEG marker stream is malformed", map[string]string{"mimeType": "image/jpeg"})
		}
		for pos < len(data) && data[pos] == 0xff {
			pos++
		}
		if pos >= len(data) {
			break
		}
		marker := data[pos]
		pos++

		if marker == 0xd9 || marker == 0xda { // EOI or SOS before SOF
			break
		}
		if marker == 0x01 || (marker >= 0xd0 && marker <= 0xd8) {
			continue
		}
		if pos+2 > len(data) {
			break
		}
		segLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		if segLen < 2 || pos+segLen > len(data) {
			return MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
				"JPEG segment length is invalid", map[string]string{"mimeType": "image/jpeg"})
		}
		if isJPEGSOF(marker) {
			if segLen < 7 {
				return MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
					"JPEG start-of-frame header is truncated", map[string]string{"mimeType": "image/jpeg"})
			}
			h := int(binary.BigEndian.Uint16(data[pos+3 : pos+5]))
			w := int(binary.BigEndian.Uint16(data[pos+5 : pos+7]))
			if w <= 0 || h <= 0 || w > maxImageDimension || h > maxImageDimension {
				return MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
					"JPEG dimensions are invalid", map[string]string{"mimeType": "image/jpeg"})
			}
			return MediaMeta{
				MIMEType: "image/jpeg",
				Kind:     "image",
				Width:    w,
				Height:   h,
			}, nil
		}
		pos += segLen
	}
	return MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
		"JPEG file does not contain a valid start-of-frame header", map[string]string{"mimeType": "image/jpeg"})
}

func parseWebPMeta(data []byte) (MediaMeta, error) {
	pos := 12 // skip RIFF <size> WEBP
	for pos+8 <= len(data) {
		fourCC := string(data[pos : pos+4])
		chunkSize := uint64(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		payloadStart := pos + 8
		if payloadStart > len(data) {
			break
		}
		avail := data[payloadStart:]
		if chunkSize < uint64(len(avail)) {
			avail = avail[:chunkSize]
		}
		switch fourCC {
		case "VP8 ":
			if len(avail) >= 10 && (avail[0]&0x01) == 0 &&
				avail[3] == 0x9d && avail[4] == 0x01 && avail[5] == 0x2a {
				w := int(binary.LittleEndian.Uint16(avail[6:8]) & 0x3fff)
				h := int(binary.LittleEndian.Uint16(avail[8:10]) & 0x3fff)
				if w > 0 && h > 0 && w <= maxImageDimension && h <= maxImageDimension {
					return MediaMeta{MIMEType: "image/webp", Kind: "image", Width: w, Height: h}, nil
				}
			}
			return MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
				"WebP VP8 bitstream header is invalid", map[string]string{"mimeType": "image/webp"})
		case "VP8L":
			if len(avail) >= 5 && avail[0] == 0x2f {
				bits := binary.LittleEndian.Uint32(avail[1:5])
				w := int(bits&0x3fff) + 1
				h := int((bits>>14)&0x3fff) + 1
				if w > 0 && h > 0 && w <= maxImageDimension && h <= maxImageDimension {
					return MediaMeta{MIMEType: "image/webp", Kind: "image", Width: w, Height: h}, nil
				}
			}
			return MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
				"WebP VP8L header is invalid", map[string]string{"mimeType": "image/webp"})
		case "VP8X":
			if len(avail) >= 10 {
				w := (int(avail[4]) | int(avail[5])<<8 | int(avail[6])<<16) + 1
				h := (int(avail[7]) | int(avail[8])<<8 | int(avail[9])<<16) + 1
				if w > 0 && h > 0 && w <= maxImageDimension && h <= maxImageDimension {
					return MediaMeta{MIMEType: "image/webp", Kind: "image", Width: w, Height: h}, nil
				}
			}
			return MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
				"WebP VP8X header is invalid", map[string]string{"mimeType": "image/webp"})
		}
		padded := chunkSize + (chunkSize & 1)
		if padded > uint64(len(data)-payloadStart) {
			break
		}
		pos = payloadStart + int(padded)
	}
	return MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
		"WebP container does not contain a valid VP8/VP8L/VP8X header", map[string]string{"mimeType": "image/webp"})
}

func parsePDFMeta(data []byte) (MediaMeta, error) {
	if len(data) < 8 || data[5] < '1' || data[5] > '9' || data[6] != '.' {
		return MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
			"PDF version header is invalid", map[string]string{"mimeType": "application/pdf"})
	}
	pages := estimatePDFPages(data)
	return MediaMeta{
		MIMEType: "application/pdf",
		Kind:     "pdf",
		Pages:    pages,
	}, nil
}

// estimatePDFPages counts `/Type /Page` leaf objects (excluding `/Type /Pages`)
// in raw PDF bytes, falling back to the largest `/Count N` pages-tree count for
// PDFs using compressed object streams, and clamping to at least 1 page.
func estimatePDFPages(data []byte) int {
	leafMatches := rePDFTypePage.FindAllIndex(data, -1)
	if len(leafMatches) > 0 {
		return len(leafMatches)
	}
	best := 0
	for _, m := range rePDFPagesCount.FindAllSubmatch(data, -1) {
		if len(m) < 2 {
			continue
		}
		n, err := strconv.Atoi(string(m[1]))
		if err == nil && n > best && n <= 100000 {
			best = n
		}
	}
	if best > 0 {
		return best
	}
	return 1
}

// ValidateMediaPath enforces SBX-3 credential read-denies (both before and
// after resolving symlinks, including broken symlinks and symlinked $HOME
// prefixes), optional workspace confinement, and regular-file verification.
// It returns the canonical symlink-resolved absolute path.
func ValidateMediaPath(rawPath string, cfg MediaPasteConfig) (string, error) {
	if strings.TrimSpace(rawPath) == "" || strings.ContainsRune(rawPath, 0) {
		return "", errs.New(errs.ReasonMediaUnsupported,
			"attachment path is empty or contains invalid characters", nil)
	}
	home := cfg.homeDir()
	expanded := expandLeadingTilde(strings.TrimSpace(rawPath), home)

	var absPath string
	if filepath.IsAbs(expanded) {
		absPath = filepath.Clean(expanded)
	} else if strings.TrimSpace(cfg.WorkspaceRoot) != "" {
		absPath = filepath.Clean(filepath.Join(cfg.WorkspaceRoot, expanded))
	} else {
		var err error
		absPath, err = filepath.Abs(expanded)
		if err != nil {
			return "", errs.New(errs.ReasonMediaUnsupported,
				fmt.Sprintf("cannot resolve attachment path: %v", err), nil)
		}
	}

	homeCandidates := mediaHomeVariants(home)
	checkDenied := func(candidate string) error {
		if candidate == "" {
			return nil
		}
		if isMediaReadDenied(candidate, homeCandidates) {
			return errs.New(errs.ReasonPathOutsideWorkspace,
				"attachment path is blocked by credential read-deny policy",
				map[string]string{"file": sanitizeMediaText(filepath.Base(absPath))})
		}
		return nil
	}

	resolved, exists, err := resolveMediaPathFollowingBrokenSymlinks(absPath, checkDenied)
	if err != nil {
		return "", err
	}
	if !exists {
		return "", errs.New(errs.ReasonMediaUnsupported,
			fmt.Sprintf("attachment file does not exist: %s", sanitizeMediaText(filepath.Base(absPath))),
			map[string]string{"file": sanitizeMediaText(filepath.Base(absPath))})
	}

	if cfg.RequireWorkspace && strings.TrimSpace(cfg.WorkspaceRoot) != "" {
		rootAbs, rerr := filepath.Abs(cfg.WorkspaceRoot)
		if rerr != nil {
			return "", errs.New(errs.ReasonPathOutsideWorkspace,
				"cannot resolve workspace root", nil)
		}
		if evalRoot, eerr := filepath.EvalSymlinks(rootAbs); eerr == nil {
			rootAbs = evalRoot
		}
		rel, rerr := filepath.Rel(rootAbs, resolved)
		if rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", errs.New(errs.ReasonPathOutsideWorkspace,
				"attachment path escapes workspace root",
				map[string]string{"file": sanitizeMediaText(filepath.Base(absPath))})
		}
	}

	info, serr := os.Stat(resolved)
	if serr != nil {
		return "", errs.New(errs.ReasonMediaUnsupported,
			fmt.Sprintf("cannot inspect attachment file: %s", sanitizeMediaText(serr.Error())), nil)
	}
	if !info.Mode().IsRegular() {
		return "", errs.New(errs.ReasonMediaUnsupported,
			"attachment path must be a regular file",
			map[string]string{"file": sanitizeMediaText(filepath.Base(absPath))})
	}
	return resolved, nil
}

func expandLeadingTilde(p, home string) string {
	if home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(home, p[2:])
	}
	return p
}

func mediaHomeVariants(home string) []string {
	if strings.TrimSpace(home) == "" {
		return nil
	}
	out := make([]string, 0, 2)
	add := func(h string) {
		h = filepath.Clean(h)
		if h == "" || h == "." {
			return
		}
		for _, existing := range out {
			if existing == h {
				return
			}
		}
		out = append(out, h)
	}
	add(home)
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		add(resolved)
	} else if canon := resolveDeepestAncestor(home); canon != "" {
		add(canon)
	}
	return out
}

func isMediaReadDenied(absPath string, homes []string) bool {
	cleaned := filepath.Clean(absPath)
	if len(homes) == 0 {
		return sandbox.ReadDenied(cleaned, "")
	}
	for _, h := range homes {
		if sandbox.ReadDenied(cleaned, h) {
			return true
		}
	}
	return false
}

// resolveMediaPathFollowingBrokenSymlinks checks every intermediate and final
// symlink target through checkDenied, including broken symlinks whose final
// destination does not exist on disk.
func resolveMediaPathFollowingBrokenSymlinks(absPath string, checkDenied func(string) error) (string, bool, error) {
	if err := checkDenied(absPath); err != nil {
		return "", false, err
	}
	if canon := resolveDeepestAncestor(absPath); canon != "" {
		if err := checkDenied(canon); err != nil {
			return "", false, err
		}
	}

	if evaled, err := filepath.EvalSymlinks(absPath); err == nil {
		if derr := checkDenied(evaled); derr != nil {
			return "", false, derr
		}
		return evaled, true, nil
	}

	// Follow symlinks manually (even broken ones) up to maxSymlinkHops.
	curr := absPath
	for hop := 0; hop < maxSymlinkHops; hop++ {
		if err := checkDenied(curr); err != nil {
			return "", false, err
		}
		if canon := resolveDeepestAncestor(curr); canon != "" {
			if err := checkDenied(canon); err != nil {
				return "", false, err
			}
		}

		next, followed, exists, err := stepFirstSymlink(curr)
		if err != nil {
			return "", false, err
		}
		if followed {
			curr = next
			continue
		}
		if !exists {
			return curr, false, nil
		}
		if evaled, eerr := filepath.EvalSymlinks(curr); eerr == nil {
			if derr := checkDenied(evaled); derr != nil {
				return "", false, derr
			}
			return evaled, true, nil
		}
		return curr, false, nil
	}
	return "", false, errs.New(errs.ReasonPathOutsideWorkspace,
		"attachment path contains too many symlink redirects", nil)
}

func stepFirstSymlink(absPath string) (next string, followed bool, exists bool, err error) {
	cleaned := filepath.Clean(absPath)
	vol := filepath.VolumeName(cleaned)
	rest := strings.TrimPrefix(cleaned, vol)
	rest = strings.TrimPrefix(rest, string(filepath.Separator))
	parts := strings.Split(rest, string(filepath.Separator))

	prefix := vol + string(filepath.Separator)
	for i, part := range parts {
		if part == "" {
			continue
		}
		prefix = filepath.Join(prefix, part)
		fi, lerr := os.Lstat(prefix)
		if lerr != nil {
			if errors.Is(lerr, os.ErrNotExist) {
				return cleaned, false, false, nil
			}
			return "", false, false, errs.New(errs.ReasonMediaUnsupported,
				fmt.Sprintf("cannot inspect attachment path: %s", sanitizeMediaText(lerr.Error())), nil)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			target, rerr := os.Readlink(prefix)
			if rerr != nil {
				return "", false, false, errs.New(errs.ReasonPathOutsideWorkspace,
					"cannot read symlink target on attachment path", nil)
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(prefix), target)
			}
			tail := parts[i+1:]
			joined := filepath.Clean(filepath.Join(append([]string{target}, tail...)...))
			return joined, true, false, nil
		}
	}
	return cleaned, false, true, nil
}

func resolveDeepestAncestor(absPath string) string {
	cur := filepath.Clean(absPath)
	var suffix []string
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return resolved
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
}

// ReadValidatedMediaFile validates path security (SBX-3 + symlinks), enforces
// cfg.MaxBytes BEFORE reading full bytes (plus io.LimitReader against TOCTOU),
// and validates magic bytes + dimensions/page count.
func ReadValidatedMediaFile(rawPath string, cfg MediaPasteConfig) (canonicalPath string, data []byte, meta MediaMeta, err error) {
	resolved, err := ValidateMediaPath(rawPath, cfg)
	if err != nil {
		return "", nil, MediaMeta{}, err
	}
	maxBytes := cfg.maxBytes()

	f, ferr := os.Open(resolved)
	if ferr != nil {
		return "", nil, MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
			fmt.Sprintf("cannot open attachment file: %s", sanitizeMediaText(ferr.Error())), nil)
	}
	defer func() { _ = f.Close() }()

	info, serr := f.Stat()
	if serr != nil {
		return "", nil, MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
			fmt.Sprintf("cannot stat attachment file: %s", sanitizeMediaText(serr.Error())), nil)
	}
	if !info.Mode().IsRegular() {
		return "", nil, MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
			"attachment path must be a regular file", nil)
	}
	if info.Size() > maxBytes {
		return "", nil, MediaMeta{}, mediaTooLargeErr(info.Size(), maxBytes)
	}

	raw, rerr := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if rerr != nil {
		return "", nil, MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
			fmt.Sprintf("cannot read attachment file: %s", sanitizeMediaText(rerr.Error())), nil)
	}
	if int64(len(raw)) > maxBytes {
		return "", nil, MediaMeta{}, mediaTooLargeErr(int64(len(raw)), maxBytes)
	}

	meta, merr := InspectMediaBytes(raw, resolved)
	if merr != nil {
		return "", nil, MediaMeta{}, merr
	}
	return resolved, raw, meta, nil
}

func mediaTooLargeErr(sizeBytes, maxBytes int64) *errs.Error {
	maxMB := maxBytes / (1024 * 1024)
	if maxMB < 1 {
		maxMB = 1
	}
	return errs.New(errs.ReasonMediaTooLarge,
		fmt.Sprintf("attachment size (%d bytes) exceeds maximum limit of %d MB", sizeBytes, maxMB),
		map[string]string{
			"sizeBytes": strconv.FormatInt(sizeBytes, 10),
			"maxBytes":  strconv.FormatInt(maxBytes, 10),
		})
}

// DetectPastedMediaPaths parses pasted or drag-and-dropped terminal text into
// one or more candidate media file paths (PNG, JPEG, WebP, or PDF).
//
// It supports bare paths, single/double-quoted paths, shell-escaped spaces
// (`\ `), and `file://` URIs. To avoid hijacking normal prose pasted into the
// composer, it returns nil if any non-empty token is not a supported media path.
func DetectPastedMediaPaths(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	tokens, ok := splitPasteTokens(trimmed)
	if !ok || len(tokens) == 0 {
		return nil
	}
	paths := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		p, ok := normalizeMediaPasteToken(tok)
		if !ok {
			return nil
		}
		paths = append(paths, p)
	}
	return paths
}

func splitPasteTokens(s string) ([]string, bool) {
	var (
		tokens []string
		cur    strings.Builder
		inTok  bool
		quote  rune
		escape bool
	)
	flush := func() {
		if inTok {
			tokens = append(tokens, cur.String())
			cur.Reset()
			inTok = false
		}
	}
	for _, r := range s {
		if escape {
			cur.WriteRune(r)
			inTok = true
			escape = false
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
				continue
			}
			if quote == '"' && r == '\\' {
				escape = true
				continue
			}
			cur.WriteRune(r)
			inTok = true
			continue
		}
		switch {
		case r == '\\':
			escape = true
			inTok = true
		case r == '\'' || r == '"':
			quote = r
			inTok = true
		case unicode.IsSpace(r):
			flush()
		default:
			cur.WriteRune(r)
			inTok = true
		}
	}
	if quote != 0 || escape {
		return nil, false
	}
	flush()
	return tokens, true
}

func normalizeMediaPasteToken(tok string) (string, bool) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return "", false
	}
	if strings.HasPrefix(strings.ToLower(tok), "file://") {
		u, err := url.Parse(tok)
		if err != nil || u.Path == "" {
			return "", false
		}
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			return "", false
		}
		tok = u.Path
	}
	ext := strings.ToLower(filepath.Ext(tok))
	if mimeForMediaExt(ext) == "" {
		return "", false
	}
	// Require a path separator so bare filenames pasted inside prose (e.g.
	// "logo.png") are not hijacked as dropped files.
	if !strings.ContainsAny(tok, `/\`) {
		return "", false
	}
	if strings.ContainsRune(tok, 0) {
		return "", false
	}
	return tok, true
}

// ReadClipboardImage reads image data from the OS clipboard strictly on demand
// (ZERO background polling). The returned bytes are bounded by cfg.MaxBytes and
// validated by magic bytes via InspectMediaBytes.
func ReadClipboardImage(ctx context.Context, cfg MediaPasteConfig) ([]byte, MediaMeta, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tctx, cancel := context.WithTimeout(ctx, cfg.clipboardTimeout())
	defer cancel()

	maxBytes := cfg.maxBytes()

	var (
		raw []byte
		err error
	)
	if cfg.ClipboardReader != nil {
		raw, err = cfg.ClipboardReader(tctx)
		if err != nil {
			return nil, MediaMeta{}, wrapClipboardError(err)
		}
	} else {
		raw, err = readOSClipboardImage(tctx, maxBytes)
		if err != nil {
			return nil, MediaMeta{}, err
		}
	}
	if int64(len(raw)) > maxBytes {
		return nil, MediaMeta{}, mediaTooLargeErr(int64(len(raw)), maxBytes)
	}
	meta, merr := InspectMediaBytes(raw, "")
	if merr != nil {
		return nil, MediaMeta{}, merr
	}
	if meta.Kind != "image" {
		return nil, MediaMeta{}, errs.New(errs.ReasonMediaUnsupported,
			"clipboard did not contain supported image data",
			map[string]string{"detectedMime": meta.MIMEType})
	}
	return raw, meta, nil
}

func wrapClipboardError(err error) error {
	var ge *errs.Error
	if errors.As(err, &ge) {
		return ge
	}
	return errs.New(errs.ReasonMediaUnsupported,
		fmt.Sprintf("clipboard does not contain an image: %s", sanitizeMediaText(err.Error())), nil)
}

func readOSClipboardImage(ctx context.Context, maxBytes int64) ([]byte, error) {
	switch goruntime.GOOS {
	case "darwin":
		if bin, err := exec.LookPath("pngpaste"); err == nil {
			return runBoundedClipboardCmd(ctx, maxBytes, bin, "-")
		}
		if bin, err := exec.LookPath("osascript"); err == nil {
			return readDarwinClipboardViaOsascript(ctx, bin, maxBytes)
		}
		return nil, errs.New(errs.ReasonMediaUnsupported,
			"no clipboard image tool available on macOS (expected pngpaste or osascript)", nil)
	case "linux":
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			if bin, err := exec.LookPath("wl-paste"); err == nil {
				return runBoundedClipboardCmd(ctx, maxBytes, bin, "--no-newline", "--type", "image/png")
			}
		}
		if bin, err := exec.LookPath("xclip"); err == nil {
			return runBoundedClipboardCmd(ctx, maxBytes, bin, "-selection", "clipboard", "-t", "image/png", "-o")
		}
		return nil, errs.New(errs.ReasonMediaUnsupported,
			"no clipboard image tool available on Linux (install wl-paste or xclip)", nil)
	default:
		return nil, errs.New(errs.ReasonMediaUnsupported,
			fmt.Sprintf("clipboard image paste is not supported on %s", goruntime.GOOS), nil)
	}
}

func readDarwinClipboardViaOsascript(ctx context.Context, osascriptBin string, maxBytes int64) ([]byte, error) {
	tmpDir, err := os.MkdirTemp("", "gravity-clip-*")
	if err != nil {
		return nil, errs.New(errs.ReasonMediaUnsupported,
			fmt.Sprintf("cannot create temporary clipboard directory: %s", sanitizeMediaText(err.Error())), nil)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	_ = os.Chmod(tmpDir, 0o700)

	outPath := filepath.Join(tmpDir, "clip.png")
	f, err := os.OpenFile(outPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, errs.New(errs.ReasonMediaUnsupported,
			fmt.Sprintf("cannot create temporary clipboard file: %s", sanitizeMediaText(err.Error())), nil)
	}
	_ = f.Close()

	// Path is passed strictly via argv (never interpolated into AppleScript).
	const script = `on run argv
set outPath to POSIX file (item 1 of argv)
set imgData to the clipboard as «class PNGf»
set f to open for access outPath with write permission
try
set eof f to 0
write imgData to f
close access f
on error errMsg
try
close access f
end try
error errMsg
end try
end run`
	if _, err := runBoundedClipboardCmd(ctx, 64*1024, osascriptBin, "-e", script, outPath); err != nil {
		return nil, err
	}
	rf, err := os.Open(outPath)
	if err != nil {
		return nil, errs.New(errs.ReasonMediaUnsupported,
			"clipboard did not yield image data", nil)
	}
	defer func() { _ = rf.Close() }()
	data, err := io.ReadAll(io.LimitReader(rf, maxBytes+1))
	if err != nil {
		return nil, errs.New(errs.ReasonMediaUnsupported,
			fmt.Sprintf("cannot read clipboard image: %s", sanitizeMediaText(err.Error())), nil)
	}
	if int64(len(data)) > maxBytes {
		return nil, mediaTooLargeErr(int64(len(data)), maxBytes)
	}
	return data, nil
}

func runBoundedClipboardCmd(ctx context.Context, maxBytes int64, bin string, args ...string) ([]byte, error) {
	cmd := exec.Command(bin, args...)
	cmd.Env = filteredMediaSubprocessEnv(os.Environ())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, errs.New(errs.ReasonMediaUnsupported,
			fmt.Sprintf("cannot pipe clipboard output: %s", sanitizeMediaText(err.Error())), nil)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &limitedMediaBuffer{buf: &stderr, max: 4096}

	if err := cmd.Start(); err != nil {
		return nil, errs.New(errs.ReasonMediaUnsupported,
			fmt.Sprintf("clipboard command failed to start: %s", sanitizeMediaText(err.Error())), nil)
	}

	var (
		reapMu sync.Mutex
		reaped bool
	)
	killGroup := func() {
		reapMu.Lock()
		alreadyReaped := reaped
		reapMu.Unlock()
		if !alreadyReaped && cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	}

	done := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			killGroup()
		case <-done:
		}
	}()

	data, readErr := io.ReadAll(io.LimitReader(stdout, maxBytes+1))
	if int64(len(data)) > maxBytes {
		_ = stdout.Close()
		killGroup()
		close(done)
		<-watchDone
		_ = cmd.Wait()
		reapMu.Lock()
		reaped = true
		reapMu.Unlock()
		return nil, mediaTooLargeErr(int64(len(data)), maxBytes)
	}

	waitErr := cmd.Wait()
	reapMu.Lock()
	reaped = true
	reapMu.Unlock()
	close(done)
	<-watchDone

	if ctx.Err() != nil {
		return nil, errs.New(errs.ReasonMediaUnsupported,
			"clipboard image read timed out", nil)
	}
	if readErr != nil {
		return nil, errs.New(errs.ReasonMediaUnsupported,
			fmt.Sprintf("clipboard image read failed: %s", sanitizeMediaText(readErr.Error())), nil)
	}
	if waitErr != nil {
		msg := strings.TrimSpace(sanitizeMediaText(stderr.String()))
		if msg == "" {
			msg = sanitizeMediaText(waitErr.Error())
		}
		return nil, errs.New(errs.ReasonMediaUnsupported,
			fmt.Sprintf("no image in clipboard (%s)", msg), nil)
	}
	return data, nil
}

type limitedMediaBuffer struct {
	buf *bytes.Buffer
	max int
}

func (l *limitedMediaBuffer) Write(p []byte) (int, error) {
	rem := l.max - l.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			_, _ = l.buf.Write(p[:rem])
		} else {
			_, _ = l.buf.Write(p)
		}
	}
	return len(p), nil
}

func filteredMediaSubprocessEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(k)
		if strings.Contains(upper, "API_KEY") ||
			strings.Contains(upper, "SECRET") ||
			strings.Contains(upper, "TOKEN") ||
			strings.Contains(upper, "PASSWORD") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// FormatMediaChipLabel returns the compact sanitized display chip label
// required by PRD MM-1: `[image #1 1280×720]` or `[pdf #1 14p]`.
func FormatMediaChipLabel(index int, meta MediaMeta) string {
	if index < 1 {
		index = 1
	}
	if meta.Kind == "pdf" || meta.MIMEType == "application/pdf" {
		pages := meta.Pages
		if pages < 1 {
			pages = 1
		}
		return fmt.Sprintf("[pdf #%d %dp]", index, pages)
	}
	if meta.Width > 0 && meta.Height > 0 {
		return fmt.Sprintf("[image #%d %d×%d]", index, meta.Width, meta.Height)
	}
	return fmt.Sprintf("[image #%d]", index)
}

// MediaChipPalette holds the resolved WCAG-AA theme colors for rendering
// multimodal attachment chips in dark, light, or NO_COLOR mode.
type MediaChipPalette struct {
	Surface   theme.Color
	ImageChip theme.Color
	PDFChip   theme.Color
	Hint      theme.Color
	Error     theme.Color
	NoColor   bool
}

// ResolveMediaChipPalette returns the WCAG-AA verified chip palette for
// (caps, mode). Every foreground color achieves >= 4.5:1 contrast on Surface
// in both dark and light modes, and renders plain text under NO_COLOR.
func ResolveMediaChipPalette(caps theme.Caps, mode theme.Mode) MediaChipPalette {
	if caps.NoColor {
		return MediaChipPalette{NoColor: true}
	}
	if theme.ResolveMode(mode) == theme.ModeLight {
		return MediaChipPalette{
			Surface:   theme.LightSurface,
			ImageChip: theme.LightAccent,
			PDFChip:   theme.LightOK,
			Hint:      theme.LightTextDim,
			Error:     theme.LightDanger,
		}
	}
	return MediaChipPalette{
		Surface:   theme.Surface,
		ImageChip: theme.Accent,
		PDFChip:   theme.OK,
		Hint:      theme.Text, // WCAG AA >= 4.5:1 on dark Surface
		Error:     theme.Danger,
	}
}

// MediaTray manages pending multimodal image/PDF attachments on a composer
// draft, preserving sequential chip numbering, removal, sanitization, and
// responsive WCAG-AA rendering. All methods are concurrency-safe under -race.
type MediaTray struct {
	mu      sync.Mutex
	cfg     MediaPasteConfig
	nextSeq int
	items   []MediaAttachment
}

// NewMediaTray returns an empty MediaTray using cfg.
func NewMediaTray(cfg MediaPasteConfig) *MediaTray {
	return &MediaTray{cfg: cfg}
}

// Config returns a copy of the tray's MediaPasteConfig for safe off-thread reads
// (such as on-demand Ctrl+V clipboard capture).
func (t *MediaTray) Config() MediaPasteConfig {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cfg
}

// AddFile validates a local image or PDF path (SBX-3 credential deny + symlink
// checks + size ceiling + magic bytes) and appends a path-backed MediaAttachment
// (Data is kept nil so idle/draft RSS remains low per PERF-4).
func (t *MediaTray) AddFile(path string) (MediaAttachment, error) {
	cfg := t.Config()
	canonical, raw, meta, err := ReadValidatedMediaFile(path, cfg)
	if err != nil {
		return MediaAttachment{}, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.nextSeq++
	att := MediaAttachment{
		ID:        fmt.Sprintf("#%d", t.nextSeq),
		Path:      canonical,
		MIMEType:  meta.MIMEType,
		Label:     FormatMediaChipLabel(t.nextSeq, meta),
		SizeBytes: int64(len(raw)),
		Data:      nil,
	}
	t.items = append(t.items, att)
	return att, nil
}

// AddBytes validates raw inline image or PDF bytes (size ceiling + magic bytes
// + optional filename extension check) and appends an inline MediaAttachment.
func (t *MediaTray) AddBytes(data []byte, filename string) (MediaAttachment, error) {
	cfg := t.Config()
	maxBytes := cfg.maxBytes()
	if int64(len(data)) > maxBytes {
		return MediaAttachment{}, mediaTooLargeErr(int64(len(data)), maxBytes)
	}
	meta, err := InspectMediaBytes(data, filename)
	if err != nil {
		return MediaAttachment{}, err
	}
	buf := make([]byte, len(data))
	copy(buf, data)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.nextSeq++
	att := MediaAttachment{
		ID:        fmt.Sprintf("#%d", t.nextSeq),
		Path:      "",
		MIMEType:  meta.MIMEType,
		Label:     FormatMediaChipLabel(t.nextSeq, meta),
		SizeBytes: int64(len(buf)),
		Data:      buf,
	}
	t.items = append(t.items, att)
	return att, nil
}

// AddFromPaste inspects pasted text for dropped image/PDF file paths. When raw
// is ordinary text (not media paths), it returns (nil, false, nil). When media
// paths are detected, every path is validated atomically before mutating the
// tray so a single bad path never leaves partial state behind.
func (t *MediaTray) AddFromPaste(raw string) ([]MediaAttachment, bool, error) {
	paths := DetectPastedMediaPaths(raw)
	if len(paths) == 0 {
		return nil, false, nil
	}
	cfg := t.Config()
	type staged struct {
		canonical string
		size      int64
		meta      MediaMeta
	}
	pending := make([]staged, 0, len(paths))
	for _, p := range paths {
		canonical, data, meta, err := ReadValidatedMediaFile(p, cfg)
		if err != nil {
			return nil, true, err
		}
		pending = append(pending, staged{
			canonical: canonical,
			size:      int64(len(data)),
			meta:      meta,
		})
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	added := make([]MediaAttachment, 0, len(pending))
	for _, s := range pending {
		t.nextSeq++
		att := MediaAttachment{
			ID:        fmt.Sprintf("#%d", t.nextSeq),
			Path:      s.canonical,
			MIMEType:  s.meta.MIMEType,
			Label:     FormatMediaChipLabel(t.nextSeq, s.meta),
			SizeBytes: s.size,
		}
		t.items = append(t.items, att)
		added = append(added, att)
	}
	return added, true, nil
}

// PasteClipboard performs an explicit on-demand clipboard image read and adds
// the verified image as an inline MediaAttachment.
func (t *MediaTray) PasteClipboard(ctx context.Context) (MediaAttachment, error) {
	cfg := t.Config()
	data, meta, err := ReadClipboardImage(ctx, cfg)
	if err != nil {
		return MediaAttachment{}, err
	}
	buf := make([]byte, len(data))
	copy(buf, data)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.nextSeq++
	att := MediaAttachment{
		ID:        fmt.Sprintf("#%d", t.nextSeq),
		Path:      "",
		MIMEType:  meta.MIMEType,
		Label:     FormatMediaChipLabel(t.nextSeq, meta),
		SizeBytes: int64(len(buf)),
		Data:      buf,
	}
	t.items = append(t.items, att)
	return att, nil
}

// Remove deletes the attachment with matching ID (e.g. "#1"). Returns true if
// an attachment was removed.
func (t *MediaTray) Remove(id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i, att := range t.items {
		if att.ID == id {
			t.items = append(t.items[:i], t.items[i+1:]...)
			return true
		}
	}
	return false
}

// RemoveAt deletes the attachment at 0-based index idx.
func (t *MediaTray) RemoveAt(idx int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if idx < 0 || idx >= len(t.items) {
		return false
	}
	t.items = append(t.items[:idx], t.items[idx+1:]...)
	return true
}

// RemoveLast deletes the most recently added attachment.
func (t *MediaTray) RemoveLast() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.items) == 0 {
		return false
	}
	t.items = t.items[:len(t.items)-1]
	return true
}

// Clear removes all pending attachments and resets chip numbering for the next
// draft.
func (t *MediaTray) Clear() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.items = nil
	t.nextSeq = 0
}

// Count returns the number of pending attachments.
func (t *MediaTray) Count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.items)
}

// Attachments returns a defensive copy of pending attachments.
func (t *MediaTray) Attachments() []MediaAttachment {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.items) == 0 {
		return nil
	}
	out := make([]MediaAttachment, len(t.items))
	for i, att := range t.items {
		if len(att.Data) > 0 {
			cp := make([]byte, len(att.Data))
			copy(cp, att.Data)
			att.Data = cp
		}
		out[i] = att
	}
	return out
}

// Render renders the attachment chip bar constrained to width columns,
// sanitizing every chip against ANSI/OSC/C0/C1 control sequences (SEC-3) and
// honoring WCAG-AA light/dark themes and NO_COLOR.
func (t *MediaTray) Render(width int, caps theme.Caps, mode theme.Mode) string {
	return RenderMediaChips(t.Attachments(), width, caps, mode)
}

// RenderMediaChips formats a slice of MediaAttachment values as compact wrapped
// chips (e.g. `[image #1 1280×720] [pdf #2 14p]`), guaranteed to emit zero
// escape bytes under NO_COLOR and never exceed width columns.
func RenderMediaChips(items []MediaAttachment, width int, caps theme.Caps, mode theme.Mode) string {
	if len(items) == 0 {
		return ""
	}
	if width <= 0 {
		width = 80
	}
	pal := ResolveMediaChipPalette(caps, mode)

	var (
		imgStyle = lipgloss.NewStyle()
		pdfStyle = lipgloss.NewStyle()
	)
	if !pal.NoColor {
		imgStyle = lipgloss.NewStyle().Foreground(pal.ImageChip.Lip())
		pdfStyle = lipgloss.NewStyle().Foreground(pal.PDFChip.Lip())
	}

	var lines []string
	var curLine strings.Builder
	curWidth := 0

	for i, att := range items {
		label := sanitizeMediaText(att.Label)
		if label == "" {
			if att.MIMEType == "application/pdf" {
				label = fmt.Sprintf("[pdf #%d]", i+1)
			} else {
				label = fmt.Sprintf("[image #%d]", i+1)
			}
		}
		if lipgloss.Width(label) > width {
			label = ansi.Truncate(label, width, "…")
		}
		chipW := lipgloss.Width(label)

		styled := label
		if !pal.NoColor {
			if att.MIMEType == "application/pdf" {
				styled = pdfStyle.Render(label)
			} else {
				styled = imgStyle.Render(label)
			}
		}

		if curWidth == 0 {
			curLine.WriteString(styled)
			curWidth = chipW
		} else if curWidth+1+chipW <= width {
			curLine.WriteByte(' ')
			curLine.WriteString(styled)
			curWidth += 1 + chipW
		} else {
			lines = append(lines, curLine.String())
			curLine.Reset()
			curLine.WriteString(styled)
			curWidth = chipW
		}
	}
	if curWidth > 0 {
		lines = append(lines, curLine.String())
	}
	return strings.Join(lines, "\n")
}

// sanitizeMediaText neutralizes ANSI CSI/OSC/DCS escape sequences (including
// unclosed sequences) and all C0/DEL/C1 control characters (SEC-3).
func sanitizeMediaText(s string) string {
	stripped := ansi.Strip(s)
	// Also strip any unclosed ESC sequences that ansi.Strip leaves behind.
	if idx := strings.IndexByte(stripped, '\x1b'); idx >= 0 {
		stripped = stripResidualEscapes(stripped)
	}
	return strings.TrimSpace(cleanLine(stripped))
}

func stripResidualEscapes(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\x1b' {
			b.WriteByte(s[i])
			continue
		}
		// Unclosed OSC / DCS / APC / PM / SOS: drop until BEL, ST, newline, or end.
		if i+1 < len(s) {
			next := s[i+1]
			if next == ']' || next == 'P' || next == '_' || next == '^' || next == 'X' {
				i += 2
				for i < len(s) && s[i] != '\x07' && s[i] != '\n' {
					if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '\\' {
						i++
						break
					}
					i++
				}
				continue
			}
			if next == '[' {
				i += 2
				for i < len(s) && (s[i] < 0x40 || s[i] > 0x7e) {
					i++
				}
				continue
			}
			// 2-byte ESC sequence.
			i++
		}
	}
	return b.String()
}
