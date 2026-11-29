package main

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/outcome"
)

// Verified self-updater (CLI-10): `gty update [--check] [--version=<tag>]`.
//
// Security invariants:
//   - Fetches GitHub Releases over HTTPS only (rejecting plain HTTP URLs and
//     HTTPS→HTTP downgrades on redirects).
//   - Detects Homebrew-managed installations and directs users to `brew upgrade`
//     rather than overwriting Homebrew Cellar files.
//   - Fails closed with AIP-193 `UPDATE_CHECKSUM_MISMATCH` if `checksums.txt`
//     is missing, does not list the asset, or the downloaded SHA-256 differs.
//   - Replaces the symlink-resolved executable atomically via same-directory
//     temp file → chmod 0755 → fsync → rename.

const (
	defaultUpdateAPIBase  = "https://api.github.com"
	defaultUpdateRepo     = "fledgeling-co/gravity"
	maxReleaseJSONBytes   = 2 << 20   // 2 MiB
	maxChecksumsFileBytes = 512 << 10 // 512 KiB
	maxReleaseAssetBytes  = 128 << 20 // 128 MiB
	maxExtractedBinBytes  = 128 << 20 // 128 MiB
)

// UpdateConfig configures RunUpdate; zero fields take production defaults.
type UpdateConfig struct {
	CurrentVersion    string
	APIBaseURL        string
	Repo              string
	HTTPClient        *http.Client
	AllowInsecureHTTP bool // strictly false in production; loopback-only in tests
	GOOS              string
	GOARCH            string
	ExecutablePath    string
	CheckOnly         bool
	TargetVersion     string
}

// UpdateResult summarizes the outcome of a RunUpdate invocation.
type UpdateResult struct {
	CurrentVersion  string
	LatestVersion   string
	UpdateAvailable bool
	Updated         bool
	HomebrewManaged bool
	AssetName       string
	SHA256          string
	InstalledPath   string
	ReleaseURL      string
}

type githubRelease struct {
	TagName string        `json:"tag_name"`
	HTMLURL string        `json:"html_url"`
	Assets  []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

var defaultUpdateConfig = func() UpdateConfig {
	return UpdateConfig{CurrentVersion: version}
}

// cmdUpdate handles `gty update [--check] [--version=<tag>]` (CLI-10).
func cmdUpdate(inv cli.Invocation, w io.Writer) int {
	return cmdUpdateWithErr(inv, w, os.Stderr)
}

func cmdUpdateWithErr(inv cli.Invocation, w, errW io.Writer) int {
	targetVer := strings.TrimSpace(inv.Flags["version"])
	if targetVer == "" && inv.Command != "" && !strings.HasPrefix(inv.Command, "-") {
		targetVer = inv.Command
	}
	checkOnly := inv.Bools["check"]
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	cfg := defaultUpdateConfig()
	if cfg.CurrentVersion == "" {
		cfg.CurrentVersion = version
	}
	cfg.CheckOnly = checkOnly
	cfg.TargetVersion = targetVer

	res, err := RunUpdate(ctx, cfg)
	if err != nil {
		fmt.Fprintln(errW, "gty update:", err)
		return outcome.ExitError
	}
	switch {
	case res.HomebrewManaged:
		if res.LatestVersion != "" {
			fmt.Fprintf(w, "gty %s is managed by Homebrew (latest: %s)\n", res.CurrentVersion, res.LatestVersion)
		} else {
			fmt.Fprintf(w, "gty %s is managed by Homebrew\n", res.CurrentVersion)
		}
		fmt.Fprintln(w, "run: brew upgrade gravity")
	case checkOnly:
		if res.UpdateAvailable {
			fmt.Fprintf(w, "update available: %s → %s\n", res.CurrentVersion, res.LatestVersion)
			if res.ReleaseURL != "" {
				fmt.Fprintf(w, "release: %s\n", res.ReleaseURL)
			}
			fmt.Fprintln(w, "run `gty update` to install")
		} else {
			fmt.Fprintf(w, "gty %s is up to date (latest: %s)\n", res.CurrentVersion, res.LatestVersion)
		}
	case !res.Updated:
		fmt.Fprintf(w, "gty %s is already up to date\n", res.CurrentVersion)
	default:
		fmt.Fprintf(w, "updated gty %s → %s (%s)\n", res.CurrentVersion, res.LatestVersion, res.InstalledPath)
		fmt.Fprintf(w, "verified sha256: %s\n", res.SHA256)
	}
	return outcome.ExitDone
}

// RunUpdate checks GitHub Releases for a newer (or targeted) Gravity release,
// verifies its SHA-256 checksum against the release checksums.txt, and
// atomically replaces the running executable.
func RunUpdate(ctx context.Context, cfg UpdateConfig) (UpdateResult, error) {
	if strings.TrimSpace(cfg.CurrentVersion) == "" {
		cfg.CurrentVersion = version
	}
	if strings.TrimSpace(cfg.APIBaseURL) == "" {
		cfg.APIBaseURL = defaultUpdateAPIBase
	}
	if strings.TrimSpace(cfg.Repo) == "" {
		cfg.Repo = defaultUpdateRepo
	}
	if strings.TrimSpace(cfg.GOOS) == "" {
		cfg.GOOS = goruntime.GOOS
	}
	if strings.TrimSpace(cfg.GOARCH) == "" {
		cfg.GOARCH = goruntime.GOARCH
	}
	if strings.TrimSpace(cfg.ExecutablePath) == "" {
		exe, err := os.Executable()
		if err != nil {
			return UpdateResult{}, fmt.Errorf("locate current executable: %w", err)
		}
		cfg.ExecutablePath = exe
	}

	if IsHomebrewManaged(cfg.ExecutablePath) && !cfg.CheckOnly {
		return UpdateResult{
			CurrentVersion:  cfg.CurrentVersion,
			HomebrewManaged: true,
		}, nil
	}

	if err := validateUpdateURL(cfg.APIBaseURL, cfg.AllowInsecureHTTP); err != nil {
		return UpdateResult{}, err
	}

	client := buildUpdateHTTPClient(cfg.HTTPClient, cfg.AllowInsecureHTTP)
	rel, err := fetchRelease(ctx, client, cfg)
	if err != nil {
		return UpdateResult{}, err
	}

	res := UpdateResult{
		CurrentVersion:  cfg.CurrentVersion,
		LatestVersion:   rel.TagName,
		ReleaseURL:      rel.HTMLURL,
		HomebrewManaged: IsHomebrewManaged(cfg.ExecutablePath),
	}

	if cfg.TargetVersion != "" {
		res.UpdateAvailable = normalizeSemver(cfg.CurrentVersion) != normalizeSemver(rel.TagName)
	} else {
		res.UpdateAvailable = CompareVersions(rel.TagName, cfg.CurrentVersion) > 0
	}

	if cfg.CheckOnly {
		return res, nil
	}
	if res.HomebrewManaged {
		return res, nil
	}
	if !res.UpdateAvailable && cfg.TargetVersion == "" {
		return res, nil
	}

	asset, ok := selectReleaseAsset(rel.Assets, rel.TagName, cfg.GOOS, cfg.GOARCH)
	if !ok {
		return res, fmt.Errorf("no release asset found for %s/%s in %s", cfg.GOOS, cfg.GOARCH, rel.TagName)
	}
	res.AssetName = asset.Name

	checksumsAsset, ok := findChecksumsAsset(rel.Assets, asset.Name)
	if !ok {
		return res, errs.New(errs.ReasonUpdateChecksumMismatch,
			fmt.Sprintf("release %s does not publish checksums.txt for %s; refusing unverified download", rel.TagName, asset.Name),
			map[string]string{"release": rel.TagName, "asset": asset.Name})
	}
	if err := validateUpdateURL(checksumsAsset.BrowserDownloadURL, cfg.AllowInsecureHTTP); err != nil {
		return res, err
	}
	if err := validateUpdateURL(asset.BrowserDownloadURL, cfg.AllowInsecureHTTP); err != nil {
		return res, err
	}

	checksumData, err := downloadBytes(ctx, client, checksumsAsset.BrowserDownloadURL, maxChecksumsFileBytes)
	if err != nil {
		return res, fmt.Errorf("download checksums %s: %w", checksumsAsset.Name, err)
	}
	expectedHash, ok := parseChecksumForAsset(string(checksumData), asset.Name)
	if !ok {
		return res, errs.New(errs.ReasonUpdateChecksumMismatch,
			fmt.Sprintf("checksums file %s does not contain an entry for %s", checksumsAsset.Name, asset.Name),
			map[string]string{"release": rel.TagName, "asset": asset.Name})
	}

	tmpDir, err := os.MkdirTemp("", "gty-update-dl-*")
	if err != nil {
		return res, fmt.Errorf("create update temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	dlPath := filepath.Join(tmpDir, filepath.Base(asset.Name))
	gotHash, err := downloadAndHashFile(ctx, client, asset.BrowserDownloadURL, dlPath, maxReleaseAssetBytes)
	if err != nil {
		return res, fmt.Errorf("download asset %s: %w", asset.Name, err)
	}
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(gotHash)), []byte(strings.ToLower(expectedHash))) != 1 {
		return res, errs.New(errs.ReasonUpdateChecksumMismatch,
			fmt.Sprintf("SHA-256 mismatch for %s: expected %s, got %s", asset.Name, expectedHash, gotHash),
			map[string]string{
				"asset":    asset.Name,
				"expected": expectedHash,
				"actual":   gotHash,
			})
	}

	binSource := dlPath
	if strings.HasSuffix(strings.ToLower(asset.Name), ".tar.gz") || strings.HasSuffix(strings.ToLower(asset.Name), ".tgz") {
		extracted := filepath.Join(tmpDir, "gty-extracted")
		if err := extractBinaryFromTarGz(dlPath, extracted); err != nil {
			return res, fmt.Errorf("extract %s: %w", asset.Name, err)
		}
		binSource = extracted
	}

	installedPath, err := atomicReplaceExecutable(binSource, cfg.ExecutablePath)
	if err != nil {
		return res, err
	}

	res.Updated = true
	res.SHA256 = gotHash
	res.InstalledPath = installedPath
	return res, nil
}

// IsHomebrewManaged reports whether execPath (or its symlink target) lives
// inside a Homebrew Cellar or prefix.
func IsHomebrewManaged(execPath string) bool {
	if strings.TrimSpace(execPath) == "" {
		return false
	}
	candidates := []string{filepath.Clean(execPath)}
	if real, err := filepath.EvalSymlinks(execPath); err == nil {
		candidates = append(candidates, filepath.Clean(real))
	}
	for _, p := range candidates {
		sl := filepath.ToSlash(p)
		if strings.Contains(sl, "/Cellar/") ||
			strings.HasPrefix(sl, "/opt/homebrew/") ||
			strings.HasPrefix(sl, "/home/linuxbrew/.linuxbrew/") {
			return true
		}
	}
	return false
}

// CompareVersions compares two semver tags (e.g. "v0.2.0" vs "0.1.0-rc2"),
// returning >0 if a > b, <0 if a < b, and 0 if equal.
func CompareVersions(a, b string) int {
	pa := parseSemver(a)
	pb := parseSemver(b)
	for i := 0; i < 3; i++ {
		if pa.nums[i] != pb.nums[i] {
			if pa.nums[i] > pb.nums[i] {
				return 1
			}
			return -1
		}
	}
	// Release > prerelease when major.minor.patch match (0.2.0 > 0.2.0-rc1).
	if pa.pre == "" && pb.pre != "" {
		return 1
	}
	if pa.pre != "" && pb.pre == "" {
		return -1
	}
	return strings.Compare(pa.pre, pb.pre)
}

type parsedSemver struct {
	nums [3]int
	pre  string
}

func normalizeSemver(s string) string {
	return strings.TrimPrefix(strings.TrimSpace(s), "v")
}

func parseSemver(s string) parsedSemver {
	s = normalizeSemver(s)
	core, pre, _ := strings.Cut(s, "-")
	core, _, _ = strings.Cut(core, "+")
	parts := strings.Split(core, ".")
	var out parsedSemver
	out.pre = pre
	for i := 0; i < 3 && i < len(parts); i++ {
		out.nums[i], _ = strconv.Atoi(parts[i])
	}
	return out
}

func validateUpdateURL(raw string, allowInsecureLoopback bool) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid update URL %q", raw)
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" && allowInsecureLoopback && isLoopbackHost(u.Hostname()) {
		return nil
	}
	return fmt.Errorf("refusing non-HTTPS update URL %q", raw)
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func buildUpdateHTTPClient(base *http.Client, allowInsecureLoopback bool) *http.Client {
	var transport http.RoundTripper
	timeout := 60 * time.Second
	if base != nil {
		transport = base.Transport
		if base.Timeout > 0 {
			timeout = base.Timeout
		}
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			return validateUpdateURL(req.URL.String(), allowInsecureLoopback)
		},
	}
}

func fetchRelease(ctx context.Context, client *http.Client, cfg UpdateConfig) (githubRelease, error) {
	base := strings.TrimRight(cfg.APIBaseURL, "/")
	var endpoint string
	if tag := strings.TrimSpace(cfg.TargetVersion); tag != "" {
		if strings.ContainsAny(tag, "/\\?#@ \t\r\n") || tag == "." || tag == ".." {
			return githubRelease{}, fmt.Errorf("invalid release version tag %q", tag)
		}
		if !strings.HasPrefix(tag, "v") {
			tag = "v" + tag
		}
		endpoint = fmt.Sprintf("%s/repos/%s/releases/tags/%s", base, cfg.Repo, url.PathEscape(tag))
	} else {
		endpoint = fmt.Sprintf("%s/repos/%s/releases/latest", base, cfg.Repo)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return githubRelease{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "gravity-gty/"+cfg.CurrentVersion)

	resp, err := client.Do(req)
	if err != nil {
		return githubRelease{}, fmt.Errorf("fetch release metadata: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return githubRelease{}, fmt.Errorf("GitHub Releases API returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReleaseJSONBytes+1))
	if err != nil {
		return githubRelease{}, fmt.Errorf("read release metadata: %w", err)
	}
	if len(body) > maxReleaseJSONBytes {
		return githubRelease{}, fmt.Errorf("release metadata exceeds %d bytes", maxReleaseJSONBytes)
	}
	var rel githubRelease
	if err := json.Unmarshal(body, &rel); err != nil {
		return githubRelease{}, fmt.Errorf("decode release metadata: %w", err)
	}
	if strings.TrimSpace(rel.TagName) == "" {
		return githubRelease{}, errors.New("release metadata missing tag_name")
	}
	return rel, nil
}

func selectReleaseAsset(assets []githubAsset, tag, goos, goarch string) (githubAsset, bool) {
	ver := normalizeSemver(tag)
	preferred := []string{
		fmt.Sprintf("gty_%s_%s_%s.tar.gz", ver, goos, goarch),
		fmt.Sprintf("gty_%s_%s_%s.tar.gz", tag, goos, goarch),
		fmt.Sprintf("gravity_%s_%s_%s.tar.gz", ver, goos, goarch),
		fmt.Sprintf("gty_%s_%s.tar.gz", goos, goarch),
		fmt.Sprintf("gty-%s-%s.tar.gz", goos, goarch),
		fmt.Sprintf("gty_%s_%s", goos, goarch),
		fmt.Sprintf("gty-%s-%s", goos, goarch),
	}
	// GoReleaser universal_binaries produces darwin_all archives for macOS
	// (arm64 + amd64 fat binary); check universal candidates after exact arch.
	if goos == "darwin" {
		preferred = append(preferred,
			fmt.Sprintf("gty_%s_darwin_all.tar.gz", ver),
			fmt.Sprintf("gty_%s_darwin_all.tar.gz", tag),
			fmt.Sprintf("gravity_%s_darwin_all.tar.gz", ver),
			"gty_darwin_all.tar.gz",
			"gty-darwin-all.tar.gz",
			"gty_darwin_all",
			"gty-darwin-all",
		)
	}
	for _, want := range preferred {
		for _, a := range assets {
			if a.Name == want {
				return a, true
			}
		}
	}
	// Fallback match on goos+goarch substring, strictly restricted to tarballs
	// (preferred) or bare executables so installers/signatures (.dmg, .pkg, .deb,
	// .rpm, .zip, .asc, .sbom, etc.) can never be installed raw over the binary.
	matchNeedles := func(needles []string) (githubAsset, bool) {
		matches := func(name string) bool {
			low := strings.ToLower(name)
			if strings.Contains(low, "checksum") {
				return false
			}
			for _, n := range needles {
				if strings.Contains(low, n) {
					return true
				}
			}
			return false
		}
		for _, a := range assets {
			if matches(a.Name) && isTarGzAsset(a.Name) {
				return a, true
			}
		}
		for _, a := range assets {
			if matches(a.Name) && isBareExecutableAsset(a.Name, goos) {
				return a, true
			}
		}
		return githubAsset{}, false
	}
	if a, ok := matchNeedles([]string{strings.ToLower(goos + "_" + goarch), strings.ToLower(goos + "-" + goarch)}); ok {
		return a, true
	}
	if goos == "darwin" {
		if a, ok := matchNeedles([]string{"darwin_all", "darwin-all", "darwin_universal", "darwin-universal"}); ok {
			return a, true
		}
	}
	return githubAsset{}, false
}

func isTarGzAsset(name string) bool {
	low := strings.ToLower(name)
	return strings.HasSuffix(low, ".tar.gz") || strings.HasSuffix(low, ".tgz")
}

func isBareExecutableAsset(name, goos string) bool {
	low := strings.ToLower(name)
	if goos == "windows" {
		return strings.HasSuffix(low, ".exe")
	}
	// Reject any asset whose final path/token segment carries a file extension
	// (e.g. .dmg, .pkg, .deb, .rpm, .zip, .tar.xz, .asc, .sig, .sha256, .json),
	// while permitting semver dots inside earlier segments like gty_0.2.0_darwin_arm64.
	ext := filepath.Ext(low)
	if ext == "" {
		return true
	}
	return strings.ContainsAny(ext, "_-")
}

func findChecksumsAsset(assets []githubAsset, assetName string) (githubAsset, bool) {
	for _, want := range []string{"checksums.txt", "SHA256SUMS", assetName + ".sha256"} {
		for _, a := range assets {
			if a.Name == want {
				return a, true
			}
		}
	}
	return githubAsset{}, false
}

// parseChecksumForAsset parses standard `sha256sum` lines (`<64-hex>  <name>`
// or `<64-hex> *<name>`) and returns the expected lowercase hex SHA-256 digest.
func parseChecksumForAsset(content, assetName string) (string, bool) {
	sc := bufio.NewScanner(strings.NewReader(content))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		hash := strings.ToLower(fields[0])
		if len(hash) != 64 {
			continue
		}
		if _, err := hex.DecodeString(hash); err != nil {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimPrefix(name, "./")
		if name == assetName || filepath.Base(name) == assetName {
			return hash, true
		}
	}
	return "", false
}

func downloadBytes(ctx context.Context, client *http.Client, rawURL string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("download exceeds %d bytes", maxBytes)
	}
	return data, nil
}

func downloadAndHashFile(ctx context.Context, client *http.Client, rawURL, dstPath string, maxBytes int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxBytes+1))
	closeErr := f.Close()
	if err != nil {
		_ = os.Remove(dstPath)
		return "", err
	}
	if closeErr != nil {
		_ = os.Remove(dstPath)
		return "", closeErr
	}
	if n > maxBytes {
		_ = os.Remove(dstPath)
		return "", fmt.Errorf("asset exceeds maximum allowed size of %d bytes", maxBytes)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// extractBinaryFromTarGz extracts the regular `gty` binary file from a tar.gz
// archive with strict zip-slip/symlink/size guards, scanning the entire archive
// before succeeding so malicious entries after `gty` can never slip past.
func extractBinaryFromTarGz(archivePath, dstPath string) (retErr error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	defer func() {
		if retErr != nil {
			_ = os.Remove(dstPath)
		}
	}()

	tr := tar.NewReader(gz)
	found := false
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if strings.Contains(hdr.Name, "\\") {
			return fmt.Errorf("unsafe archive entry path %q", hdr.Name)
		}
		clean := filepath.Clean(hdr.Name)
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe archive entry path %q", hdr.Name)
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			if strings.Contains(hdr.Linkname, "\\") {
				return fmt.Errorf("unsafe archive link %q -> %q", hdr.Name, hdr.Linkname)
			}
			linkClean := filepath.Clean(hdr.Linkname)
			if filepath.IsAbs(linkClean) || linkClean == ".." || strings.HasPrefix(linkClean, ".."+string(filepath.Separator)) {
				return fmt.Errorf("unsafe archive link %q -> %q", hdr.Name, hdr.Linkname)
			}
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		base := filepath.Base(clean)
		if base != "gty" && base != "gty.exe" {
			continue
		}
		if found {
			return fmt.Errorf("archive contains duplicate gty binary entry %q", hdr.Name)
		}
		out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
		if err != nil {
			return err
		}
		n, copyErr := io.Copy(out, io.LimitReader(tr, maxExtractedBinBytes+1))
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if n > maxExtractedBinBytes {
			return fmt.Errorf("extracted binary exceeds %d bytes", maxExtractedBinBytes)
		}
		found = true
	}
	if !found {
		return errors.New("archive did not contain a gty binary")
	}
	return nil
}

// atomicReplaceExecutable replaces targetPath (after resolving symlinks) using
// a same-directory temporary file with chmod 0755, fsync, and atomic rename.
func atomicReplaceExecutable(srcPath, targetPath string) (string, error) {
	resolved := targetPath
	if real, err := filepath.EvalSymlinks(targetPath); err == nil {
		resolved = real
	}
	dir := filepath.Dir(resolved)
	src, err := os.Open(srcPath)
	if err != nil {
		return "", fmt.Errorf("open verified binary: %w", err)
	}
	defer src.Close()

	tmp, err := os.CreateTemp(dir, ".gty-update-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create staging binary in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write staging binary: %w", err)
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("chmod staging binary: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("fsync staging binary: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close staging binary: %w", err)
	}
	if err := os.Rename(tmpPath, resolved); err != nil {
		return "", fmt.Errorf("replace executable %s: %w", resolved, err)
	}
	cleanup = false
	return resolved, nil
}
