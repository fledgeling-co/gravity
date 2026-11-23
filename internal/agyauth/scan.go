package agyauth

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Patterns read from the agy binary, anchored so a rebuilt binary that moves
// them is still readable (AUTH-3, AUTH-6).
var (
	changelistRe   = regexp.MustCompile(`changelist ([0-9]{4,}) with baseline`)
	clientIDRe     = regexp.MustCompile(`[0-9]{6,}-[a-z0-9]{20,}\.apps\.googleusercontent\.com`)
	clientSecretRe = regexp.MustCompile(`GOCSPX-[A-Za-z0-9_-]{20,28}`)
	versionTokenRe = regexp.MustCompile(`[0-9]+\.[0-9]+\.[0-9]+`)
)

// Cred is an OAuth installed-app client id/secret pair. The secret is not
// confidential (RFC 8252 §8.5) but Gravity never logs it (AUTH-6).
type Cred struct {
	ClientID     string
	ClientSecret string
}

// ScanChangelist extracts the Blaze changelist from binary bytes (AUTH-3).
func ScanChangelist(data []byte) (string, bool) {
	m := changelistRe.FindSubmatch(data)
	if m == nil {
		return "", false
	}
	return string(m[1]), true
}

// ScanCreds returns every id×secret pairing found in the bytes (AUTH-6). The
// scan cannot tell which id pairs with which secret, so all pairings are
// returned to be tried in order; a wrong pair is one invalid_client.
func ScanCreds(data []byte) []Cred {
	ids := uniq(clientIDRe.FindAllString(string(data), -1))
	secrets := uniq(clientSecretRe.FindAllString(string(data), -1))
	var out []Cred
	for _, id := range ids {
		for _, s := range secrets {
			out = append(out, Cred{ClientID: id, ClientSecret: s})
		}
	}
	return out
}

// BinaryInfo is what Gravity reads from an installed agy binary.
type BinaryInfo struct {
	Path       string
	Changelist string
	Creds      []Cred
}

type scanEntry struct {
	mtime time.Time
	size  int64
	info  BinaryInfo
}

var (
	scanMu    sync.Mutex
	scanCache = map[string]scanEntry{}
)

// ScanBinary reads changelist and OAuth creds from the agy binary, memoised per
// path+mtime+size because the binary is ~176 MB (AUTH-6).
func ScanBinary(path string) (BinaryInfo, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return BinaryInfo{}, err
	}
	scanMu.Lock()
	if e, ok := scanCache[path]; ok && e.mtime.Equal(fi.ModTime()) && e.size == fi.Size() {
		scanMu.Unlock()
		return e.info, nil
	}
	scanMu.Unlock()

	data, err := os.ReadFile(path)
	if err != nil {
		return BinaryInfo{}, err
	}
	cl, _ := ScanChangelist(data)
	info := BinaryInfo{Path: path, Changelist: cl, Creds: ScanCreds(data)}

	scanMu.Lock()
	scanCache[path] = scanEntry{mtime: fi.ModTime(), size: fi.Size(), info: info}
	scanMu.Unlock()
	return info, nil
}

// ParseVersion extracts a version from `agy --version` output: a semver token if
// present, else the trimmed first line.
func ParseVersion(out string) string {
	line := strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
	if m := versionTokenRe.FindString(line); m != "" {
		return m
	}
	return line
}

// ReadVersion runs `<path> --version` once, with stdin and stderr pointed at
// /dev/null because the version subcommand opens a TTY and an unread stderr pipe
// deadlocks at 64 KB (AUTH-3, the lesson from P2). The call is time-bounded.
func ReadVersion(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	if dn, err := os.Open(os.DevNull); err == nil {
		defer dn.Close()
		cmd.Stdin = dn
		cmd.Stderr = dn
	}
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return ParseVersion(string(out)), nil
}

func uniq(ss []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range ss {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
