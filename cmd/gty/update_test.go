package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/outcome"
)

type tarTestEntry struct {
	name     string
	body     []byte
	typeflag byte
	linkname string
}

func buildTestTarGz(t *testing.T, entries []tarTestEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		tf := e.typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		hdr := &tar.Header{
			Name:     e.name,
			Mode:     0o755,
			Size:     int64(len(e.body)),
			Typeflag: tf,
			Linkname: e.linkname,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if tf == tar.TypeReg && len(e.body) > 0 {
			if _, err := tw.Write(e.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v0.2.0", "0.1.0-rc2", 1},
		{"0.2.0", "0.2.0-rc1", 1},
		{"v0.2.0-rc1", "0.2.0", -1},
		{"v1.2.3", "1.2.3", 0},
		{"v0.1.10", "v0.1.2", 1},
		{"v0.1.0", "v0.2.0", -1},
	}
	for _, tc := range cases {
		got := CompareVersions(tc.a, tc.b)
		if (got > 0) != (tc.want > 0) || (got < 0) != (tc.want < 0) || (got == 0) != (tc.want == 0) {
			t.Errorf("CompareVersions(%q, %q) = %d, want sign %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestIsHomebrewManaged(t *testing.T) {
	if !IsHomebrewManaged("/opt/homebrew/Cellar/gravity/0.1.0/bin/gty") {
		t.Error("expected /opt/homebrew/Cellar path to be detected")
	}
	if !IsHomebrewManaged("/home/linuxbrew/.linuxbrew/bin/gty") {
		t.Error("expected linuxbrew path to be detected")
	}
	if IsHomebrewManaged("/usr/local/bin/gty") {
		t.Error("/usr/local/bin/gty without symlink should not be flagged as Homebrew")
	}

	// Symlink into a Cellar directory should also be detected.
	dir := t.TempDir()
	cellarBin := filepath.Join(dir, "Cellar", "gravity", "0.1.0", "bin", "gty")
	if err := os.MkdirAll(filepath.Dir(cellarBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cellarBin, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(dir, "gty")
	if err := os.Symlink(cellarBin, linkPath); err != nil {
		t.Fatal(err)
	}
	if !IsHomebrewManaged(linkPath) {
		t.Errorf("symlink %q -> %q should be detected as Homebrew-managed", linkPath, cellarBin)
	}
}

func TestRunUpdateVerifiedAtomicInstallAndCheckOnly(t *testing.T) {
	newBin := []byte("#!/bin/sh\necho gty-0.2.0\n")
	archive := buildTestTarGz(t, []tarTestEntry{
		{name: "gty_0.2.0_darwin_arm64/README.md", body: []byte("readme")},
		{name: "gty_0.2.0_darwin_arm64/gty", body: newBin},
	})
	assetName := "gty_0.2.0_darwin_arm64.tar.gz"
	archiveHash := sha256Hex(archive)
	checksumsTxt := fmt.Sprintf("%s  %s\n", archiveHash, assetName)

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/fledgeling-co/gravity/releases/latest",
			"/repos/fledgeling-co/gravity/releases/tags/v0.2.0":
			rel := githubRelease{
				TagName: "v0.2.0",
				HTMLURL: "https://github.com/fledgeling-co/gravity/releases/tag/v0.2.0",
				Assets: []githubAsset{
					{Name: assetName, BrowserDownloadURL: srvURL + "/dl/" + assetName},
					{Name: "checksums.txt", BrowserDownloadURL: srvURL + "/dl/checksums.txt"},
				},
			}
			_ = json.NewEncoder(w).Encode(rel)
		case "/dl/checksums.txt":
			_, _ = w.Write([]byte(checksumsTxt))
		case "/dl/" + assetName:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	// Set up an installed binary behind a symlink so we verify symlink-resolved atomic replacement.
	dir := t.TempDir()
	realBin := filepath.Join(dir, "gty-real")
	if err := os.WriteFile(realBin, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	symBin := filepath.Join(dir, "gty")
	if err := os.Symlink(realBin, symBin); err != nil {
		t.Fatal(err)
	}

	// 1. --check mode reports update without modifying binary.
	checkRes, err := RunUpdate(context.Background(), UpdateConfig{
		CurrentVersion:    "0.1.0-rc2",
		APIBaseURL:        srv.URL,
		AllowInsecureHTTP: true,
		GOOS:              "darwin",
		GOARCH:            "arm64",
		ExecutablePath:    symBin,
		CheckOnly:         true,
	})
	if err != nil {
		t.Fatalf("CheckOnly: %v", err)
	}
	if !checkRes.UpdateAvailable || checkRes.Updated || checkRes.LatestVersion != "v0.2.0" {
		t.Fatalf("unexpected checkRes: %+v", checkRes)
	}
	if b, _ := os.ReadFile(realBin); string(b) != "old-binary" {
		t.Fatalf("CheckOnly modified binary: %q", string(b))
	}

	// 2. Full update verifies SHA-256 and atomically replaces realBin with 0755 permissions.
	updRes, err := RunUpdate(context.Background(), UpdateConfig{
		CurrentVersion:    "0.1.0-rc2",
		APIBaseURL:        srv.URL,
		AllowInsecureHTTP: true,
		GOOS:              "darwin",
		GOARCH:            "arm64",
		ExecutablePath:    symBin,
	})
	if err != nil {
		t.Fatalf("RunUpdate: %v", err)
	}
	if !updRes.Updated || updRes.SHA256 != archiveHash {
		t.Fatalf("unexpected updRes: %+v", updRes)
	}
	gotBin, err := os.ReadFile(symBin)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotBin, newBin) {
		t.Errorf("installed binary = %q, want %q", gotBin, newBin)
	}
	fi, err := os.Stat(realBin)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o111 == 0 {
		t.Errorf("installed binary not executable: mode=%v", fi.Mode())
	}
	// Ensure symlink itself was preserved (target replaced, not link clobbered).
	if lfi, err := os.Lstat(symBin); err != nil || lfi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("expected symlink %q to remain a symlink", symBin)
	}
	// Ensure no leftover staging temp files remain in dir.
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".gty-update-") {
			t.Errorf("leftover temp file in dir: %s", e.Name())
		}
	}

	// 3. Targeted --version=0.2.0 fetches /releases/tags/v0.2.0 and cmdUpdate formats cleanly.
	origCfg := defaultUpdateConfig
	t.Cleanup(func() { defaultUpdateConfig = origCfg })
	defaultUpdateConfig = func() UpdateConfig {
		return UpdateConfig{
			CurrentVersion:    "0.2.0",
			APIBaseURL:        srv.URL,
			AllowInsecureHTTP: true,
			GOOS:              "darwin",
			GOARCH:            "arm64",
			ExecutablePath:    symBin,
		}
	}
	var outBuf, errBuf bytes.Buffer
	code := cmdUpdateWithErr(cli.Invocation{Group: "update", Bools: map[string]bool{"check": true}}, &outBuf, &errBuf)
	if code != outcome.ExitDone || !strings.Contains(outBuf.String(), "up to date") {
		t.Errorf("cmdUpdate --check up-to-date: code=%d out=%q err=%q", code, outBuf.String(), errBuf.String())
	}
	outBuf.Reset()
	code = cmdUpdate(cli.Invocation{Group: "update", Flags: map[string]string{"version": "0.2.0"}}, &outBuf)
	if code != outcome.ExitDone || !strings.Contains(outBuf.String(), "updated gty") {
		t.Errorf("cmdUpdate --version: code=%d out=%q", code, outBuf.String())
	}
}

func TestRunUpdateSecurityFailsClosed(t *testing.T) {
	t.Run("checksum mismatch leaves existing binary untouched and returns UPDATE_CHECKSUM_MISMATCH", func(t *testing.T) {
		assetName := "gty_0.2.0_linux_amd64.tar.gz"
		archive := buildTestTarGz(t, []tarTestEntry{{name: "gty", body: []byte("tampered")}})
		wrongHash := strings.Repeat("a", 64)

		var srvURL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/repos/fledgeling-co/gravity/releases/latest":
				_ = json.NewEncoder(w).Encode(githubRelease{
					TagName: "v0.2.0",
					Assets: []githubAsset{
						{Name: assetName, BrowserDownloadURL: srvURL + "/asset"},
						{Name: "checksums.txt", BrowserDownloadURL: srvURL + "/checksums.txt"},
					},
				})
			case "/checksums.txt":
				_, _ = fmt.Fprintf(w, "%s  %s\n", wrongHash, assetName)
			case "/asset":
				_, _ = w.Write(archive)
			}
		}))
		defer srv.Close()
		srvURL = srv.URL

		bin := filepath.Join(t.TempDir(), "gty")
		if err := os.WriteFile(bin, []byte("original-safe-binary"), 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := RunUpdate(context.Background(), UpdateConfig{
			CurrentVersion:    "0.1.0",
			APIBaseURL:        srv.URL,
			AllowInsecureHTTP: true,
			GOOS:              "linux",
			GOARCH:            "amd64",
			ExecutablePath:    bin,
		})
		if err == nil {
			t.Fatal("expected checksum mismatch error")
		}
		var ae *errs.Error
		if !errors.As(err, &ae) || ae.Reason != errs.ReasonUpdateChecksumMismatch {
			t.Fatalf("expected UPDATE_CHECKSUM_MISMATCH, got %T: %v", err, err)
		}
		if b, _ := os.ReadFile(bin); string(b) != "original-safe-binary" {
			t.Fatalf("binary was modified despite checksum failure: %q", string(b))
		}
	})

	t.Run("missing checksums.txt fails closed with UPDATE_CHECKSUM_MISMATCH", func(t *testing.T) {
		var srvURL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.2.0",
				Assets: []githubAsset{
					{Name: "gty_0.2.0_linux_amd64.tar.gz", BrowserDownloadURL: srvURL + "/asset"},
				},
			})
		}))
		defer srv.Close()
		srvURL = srv.URL

		_, err := RunUpdate(context.Background(), UpdateConfig{
			CurrentVersion:    "0.1.0",
			APIBaseURL:        srv.URL,
			AllowInsecureHTTP: true,
			GOOS:              "linux",
			GOARCH:            "amd64",
			ExecutablePath:    filepath.Join(t.TempDir(), "gty"),
		})
		var ae *errs.Error
		if !errors.As(err, &ae) || ae.Reason != errs.ReasonUpdateChecksumMismatch {
			t.Fatalf("expected UPDATE_CHECKSUM_MISMATCH when checksums.txt absent, got %v", err)
		}
	})

	t.Run("plain HTTP refused when AllowInsecureHTTP is false", func(t *testing.T) {
		_, err := RunUpdate(context.Background(), UpdateConfig{
			CurrentVersion:    "0.1.0",
			APIBaseURL:        "http://api.github.com",
			AllowInsecureHTTP: false,
			ExecutablePath:    filepath.Join(t.TempDir(), "gty"),
		})
		if err == nil || !strings.Contains(err.Error(), "non-HTTPS") {
			t.Fatalf("expected non-HTTPS rejection, got %v", err)
		}
	})

	t.Run("HTTPS to HTTP redirect downgrade refused", func(t *testing.T) {
		client := buildUpdateHTTPClient(nil, false)
		req, _ := http.NewRequest(http.MethodGet, "http://evil.example.com/gty.tar.gz", nil)
		if err := client.CheckRedirect(req, []*http.Request{req}); err == nil || !strings.Contains(err.Error(), "non-HTTPS") {
			t.Fatalf("expected redirect downgrade rejection, got %v", err)
		}
	})

	t.Run("zip-slip, escaping symlink, and duplicate gty inside tar.gz refused regardless of entry order", func(t *testing.T) {
		badArchives := []struct {
			name    string
			entries []tarTestEntry
			wantSub string
		}{
			{
				name: "evil before gty",
				entries: []tarTestEntry{
					{name: "../../evil", body: []byte("pwn")},
					{name: "gty", body: []byte("bin")},
				},
				wantSub: "unsafe archive entry",
			},
			{
				name: "gty before evil",
				entries: []tarTestEntry{
					{name: "gty", body: []byte("bin")},
					{name: "../../evil", body: []byte("pwn")},
				},
				wantSub: "unsafe archive entry",
			},
			{
				name: "escaping symlink after gty",
				entries: []tarTestEntry{
					{name: "gty", body: []byte("bin")},
					{name: "link", typeflag: tar.TypeSymlink, linkname: "../../etc/passwd"},
				},
				wantSub: "unsafe archive link",
			},
			{
				name: "duplicate gty binary",
				entries: []tarTestEntry{
					{name: "a/gty", body: []byte("bin1")},
					{name: "b/gty", body: []byte("bin2")},
				},
				wantSub: "duplicate gty binary",
			},
		}

		for _, tc := range badArchives {
			t.Run(tc.name, func(t *testing.T) {
				assetName := "gty_0.2.0_linux_amd64.tar.gz"
				badArchive := buildTestTarGz(t, tc.entries)
				badHash := sha256Hex(badArchive)

				var srvURL string
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/repos/fledgeling-co/gravity/releases/latest":
						_ = json.NewEncoder(w).Encode(githubRelease{
							TagName: "v0.2.0",
							Assets: []githubAsset{
								{Name: assetName, BrowserDownloadURL: srvURL + "/asset"},
								{Name: "checksums.txt", BrowserDownloadURL: srvURL + "/checksums.txt"},
							},
						})
					case "/checksums.txt":
						_, _ = fmt.Fprintf(w, "%s  %s\n", badHash, assetName)
					case "/asset":
						_, _ = w.Write(badArchive)
					}
				}))
				defer srv.Close()
				srvURL = srv.URL

				bin := filepath.Join(t.TempDir(), "gty")
				if err := os.WriteFile(bin, []byte("original-safe-binary"), 0o755); err != nil {
					t.Fatal(err)
				}
				_, err := RunUpdate(context.Background(), UpdateConfig{
					CurrentVersion:    "0.1.0",
					APIBaseURL:        srv.URL,
					AllowInsecureHTTP: true,
					GOOS:              "linux",
					GOARCH:            "amd64",
					ExecutablePath:    bin,
				})
				if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
					t.Fatalf("expected error containing %q, got %v", tc.wantSub, err)
				}
				if b, _ := os.ReadFile(bin); string(b) != "original-safe-binary" {
					t.Fatalf("binary modified despite archive validation failure: %q", string(b))
				}
			})
		}
	})

	t.Run("selectReleaseAsset refuses installers and signatures (.dmg/.pkg/.deb/.zip/.asc/.sbom)", func(t *testing.T) {
		nonBinaries := []githubAsset{
			{Name: "gravity-0.2.0-darwin-arm64.dmg"},
			{Name: "gravity-0.2.0-darwin-arm64.pkg"},
			{Name: "gravity-0.2.0-darwin-arm64.zip"},
			{Name: "gravity-0.2.0-darwin-arm64.tar.xz"},
			{Name: "gravity-0.2.0-darwin-arm64.tar.gz.asc"},
			{Name: "gravity-0.2.0-darwin-arm64.tar.gz.sbom.json"},
			{Name: "gravity-0.2.0-darwin-arm64.minisig"},
		}
		if a, ok := selectReleaseAsset(nonBinaries, "v0.2.0", "darwin", "arm64"); ok {
			t.Fatalf("selectReleaseAsset matched non-binary installer/metadata asset %q", a.Name)
		}

		// When a .dmg appears before a valid .tar.gz, .tar.gz must be chosen.
		mixed := append(append([]githubAsset(nil), nonBinaries...), githubAsset{Name: "gravity-0.2.0-darwin-arm64.tar.gz"})
		a, ok := selectReleaseAsset(mixed, "v0.2.0", "darwin", "arm64")
		if !ok || a.Name != "gravity-0.2.0-darwin-arm64.tar.gz" {
			t.Fatalf("selectReleaseAsset(mixed) = (%q, %v), want gravity-0.2.0-darwin-arm64.tar.gz", a.Name, ok)
		}

		// Bare semver-tagged executable without file extension is still accepted when no tarball exists.
		bareOnly := []githubAsset{{Name: "gravity_0.2.0_darwin_arm64"}}
		if a, ok := selectReleaseAsset(bareOnly, "v0.2.0", "darwin", "arm64"); !ok || a.Name != "gravity_0.2.0_darwin_arm64" {
			t.Fatalf("selectReleaseAsset(bareOnly) = (%q, %v), want bare binary", a.Name, ok)
		}
	})

	t.Run("isLoopbackHost handles uppercase LOCALHOST", func(t *testing.T) {
		if !isLoopbackHost("LOCALHOST") || !isLoopbackHost("LocalHost") || !isLoopbackHost("127.0.0.1") || !isLoopbackHost("::1") {
			t.Error("expected loopback hosts to be accepted")
		}
		if isLoopbackHost("example.com") {
			t.Error("example.com must not be treated as loopback")
		}
	})

	t.Run("invalid target version tag rejected", func(t *testing.T) {
		_, err := RunUpdate(context.Background(), UpdateConfig{
			CurrentVersion: "0.1.0",
			APIBaseURL:     "https://api.github.com",
			TargetVersion:  "../evil",
			ExecutablePath: filepath.Join(t.TempDir(), "gty"),
		})
		if err == nil || !strings.Contains(err.Error(), "invalid release version tag") {
			t.Fatalf("expected invalid tag rejection, got %v", err)
		}
	})

	t.Run("Homebrew-managed install delegates to brew upgrade without network", func(t *testing.T) {
		origCfg := defaultUpdateConfig
		t.Cleanup(func() { defaultUpdateConfig = origCfg })
		defaultUpdateConfig = func() UpdateConfig {
			return UpdateConfig{
				CurrentVersion: "0.1.0",
				APIBaseURL:     "http://127.0.0.1:1", // unreachable — proves zero network call
				ExecutablePath: "/opt/homebrew/Cellar/gravity/0.1.0/bin/gty",
			}
		}
		var outBuf, errBuf bytes.Buffer
		code := cmdUpdateWithErr(cli.Invocation{Group: "update"}, &outBuf, &errBuf)
		if code != outcome.ExitDone {
			t.Fatalf("code=%d err=%q", code, errBuf.String())
		}
		if !strings.Contains(outBuf.String(), "brew upgrade gravity") {
			t.Errorf("expected brew upgrade notice, got %q", outBuf.String())
		}
	})
}

func TestSelectReleaseAssetDarwinUniversalAll_B8_001(t *testing.T) {
	// Real GoReleaser universal_binaries output produces darwin_all instead of
	// darwin_arm64 / darwin_amd64.
	assets := []githubAsset{
		{Name: "checksums.txt", BrowserDownloadURL: "https://example.invalid/checksums.txt"},
		{Name: "gty_0.2.0_linux_amd64.tar.gz", BrowserDownloadURL: "https://example.invalid/linux_amd64.tar.gz"},
		{Name: "gty_0.2.0_linux_arm64.tar.gz", BrowserDownloadURL: "https://example.invalid/linux_arm64.tar.gz"},
		{Name: "gty_0.2.0_darwin_all.tar.gz", BrowserDownloadURL: "https://example.invalid/darwin_all.tar.gz"},
		{Name: "gty_0.2.0_darwin_all.dmg", BrowserDownloadURL: "https://example.invalid/darwin_all.dmg"},
	}
	for _, arch := range []string{"arm64", "amd64"} {
		got, ok := selectReleaseAsset(assets, "v0.2.0", "darwin", arch)
		if !ok {
			t.Fatalf("selectReleaseAsset(darwin/%s) returned ok=false, want darwin_all tarball", arch)
		}
		if got.Name != "gty_0.2.0_darwin_all.tar.gz" {
			t.Fatalf("selectReleaseAsset(darwin/%s) = %q, want gty_0.2.0_darwin_all.tar.gz", arch, got.Name)
		}
	}
	// Exact-arch still wins when both exist.
	withExact := append([]githubAsset{{Name: "gty_0.2.0_darwin_arm64.tar.gz"}}, assets...)
	got, ok := selectReleaseAsset(withExact, "v0.2.0", "darwin", "arm64")
	if !ok || got.Name != "gty_0.2.0_darwin_arm64.tar.gz" {
		t.Fatalf("exact arch should take precedence, got %+v ok=%v", got, ok)
	}
	// Linux must never select darwin_all.
	if got, ok := selectReleaseAsset([]githubAsset{{Name: "gty_0.2.0_darwin_all.tar.gz"}}, "v0.2.0", "linux", "amd64"); ok {
		t.Fatalf("linux unexpectedly matched darwin_all: %+v", got)
	}
}
