package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/diag"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/verify"
)

func TestHelpCoversAllCLISectionsAndGroups(t *testing.T) {
	var buf bytes.Buffer
	if code := printHelp("", &buf); code != outcome.ExitDone {
		t.Fatalf("printHelp code = %d", code)
	}
	out := buf.String()
	for _, sec := range cli.HelpSections {
		if !strings.Contains(out, sec) {
			t.Errorf("gty help missing CLI-7 section %q", sec)
		}
	}
	for _, c := range cli.Registry {
		if c.Group != "" && !strings.Contains(out, c.Group) {
			t.Errorf("gty help missing CLI-4 group %q", c.Group)
		}
	}

	buf.Reset()
	if code := printHelp("research", &buf); code != outcome.ExitDone {
		t.Fatalf("printHelp(research) code = %d", code)
	}
	if !strings.Contains(buf.String(), "gty research") || !strings.Contains(buf.String(), "GLOBAL FLAGS") {
		t.Fatalf("unexpected group help:\n%s", buf.String())
	}

	buf.Reset()
	if code := printHelp("nonexistent", &buf); code != outcome.ExitUsage {
		t.Fatalf("printHelp(unknown) code = %d, want ExitUsage", code)
	}
}

func TestDoctorBundleCreatesRedactedTarGzLOG4(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	logFile := filepath.Join(t.TempDir(), "diag.log")
	secret := "AIzaSyD1234567890abcdefghijklmnopqrstuvwx"
	if err := os.WriteFile(logFile, []byte("{\"msg\":\"key="+secret+"\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldLog := currentLogFile
	currentLogFile = logFile
	defer func() { currentLogFile = oldLog }()

	bundlePath := filepath.Join(t.TempDir(), "bundle.tar.gz")
	var out bytes.Buffer
	code := cmdDoctor(cli.Invocation{Group: "doctor", Flags: map[string]string{"bundle": bundlePath}}, &out)
	if code != outcome.ExitDone {
		t.Fatalf("cmdDoctor --bundle code = %d", code)
	}
	for _, want := range diag.BundleContents {
		if !strings.Contains(out.String(), want) {
			t.Errorf("doctor --bundle output missing content item %q:\n%s", want, out.String())
		}
	}

	raw, err := os.ReadFile(bundlePath)
	if err != nil {
		t.Fatalf("read bundle: %v", err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	files := map[string]string{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar read: %v", err)
		}
		body, _ := io.ReadAll(tr)
		files[hdr.Name] = string(body)
		if strings.Contains(string(body), secret) {
			t.Fatalf("bundle file %s leaked unredacted API key!", hdr.Name)
		}
	}
	for _, wantFile := range []string{
		"gravity-doctor/manifest.txt",
		"gravity-doctor/versions.txt",
		"gravity-doctor/doctor.txt",
		"gravity-doctor/config.txt",
		"gravity-doctor/diagnostic.log",
	} {
		if _, ok := files[wantFile]; !ok {
			t.Errorf("bundle missing %s", wantFile)
		}
	}
}

func TestExecuteAttemptsSelectsPassingAndReportsPass1SeparatelyVER3(t *testing.T) {
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "main.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "main.txt")
	runGit("commit", "-m", "init")

	calls := 0
	var out bytes.Buffer
	code := executeAttempts(context.Background(), dir, verify.Attempts{
		N:      3,
		Models: []string{"gemini-4-argon", "gemini-4-neon"},
	}, func(_ string, modelID string) (int, string) {
		calls++
		if calls == 1 {
			return outcome.ExitDoneUnverified, "attempt 1 unverified (" + modelID + ")"
		}
		if calls == 2 {
			return outcome.ExitDone, "attempt 2 verified (" + modelID + ")"
		}
		return outcome.ExitError, "attempt 3 failed"
	}, &out)

	if calls != 3 {
		t.Fatalf("expected 3 attempts, got %d", calls)
	}
	if code != outcome.ExitDone {
		t.Fatalf("selected code = %d, want ExitDone", code)
	}
	got := out.String()
	if !strings.Contains(got, "pass@1=false") || !strings.Contains(got, "selected=attempt 2 (gemini-4-neon, passed=true)") {
		t.Fatalf("VER-3 pass@1 vs selected summary wrong:\n%s", got)
	}
}
