package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestDistributeAndScanWorkflow(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FILEAKED_KEY", "")
	_, key, _ := runCLI(t, "keygen")
	key = strings.TrimSpace(key)
	if len(key) != 64 {
		t.Fatalf("keygen output %q", key)
	}
	keyFile := filepath.Join(dir, "key")
	os.WriteFile(keyFile, []byte(key+"\n"), 0o600)

	src := filepath.Join(dir, "memo.txt")
	os.WriteFile(src, []byte("alpha\nbeta\ngamma\n"), 0o644)
	outDir := filepath.Join(dir, "out")

	code, stdout, stderr := runCLI(t, "distribute", "-key-file", keyFile, "-o", outDir, src, "alice", "bob")
	if code != 0 {
		t.Fatalf("distribute: %d %s", code, stderr)
	}
	if strings.Count(stdout, "->") != 2 {
		t.Fatalf("stdout %q", stdout)
	}

	leak := filepath.Join(outDir, "memo__bob.txt")
	code, stdout, _ = runCLI(t, "scan", "-key-file", keyFile, leak)
	if code != 0 || !strings.Contains(stdout, "LEAK SOURCE: bob") {
		t.Fatalf("scan leak: %d %q", code, stdout)
	}

	code, stdout, _ = runCLI(t, "scan", "-key-file", keyFile, "-json", leak)
	var parsed struct {
		Found   bool
		Matches []struct{ Recipient string }
	}
	if err := json.Unmarshal([]byte(stdout), &parsed); err != nil || !parsed.Found || parsed.Matches[0].Recipient != "bob" {
		t.Fatalf("json: %v %q", err, stdout)
	}

	code, stdout, _ = runCLI(t, "scan", "-key-file", keyFile, src)
	if code != 1 || !strings.Contains(stdout, "no fingerprint found") {
		t.Fatalf("scan clean: %d %q", code, stdout)
	}

	// key via environment
	t.Setenv("FILEAKED_KEY", key)
	if code, _, _ := runCLI(t, "scan", leak); code != 0 {
		t.Fatalf("env key: %d", code)
	}
}

func TestUsageErrors(t *testing.T) {
	t.Setenv("FILEAKED_KEY", "")
	for _, args := range [][]string{
		nil,
		{"bogus"},
		{"distribute"},
		{"distribute", "file-only"},
		{"scan"},
		{"scan", "no-such-file"},
		{"scan", "-key", "short", "x"},
	} {
		if code, _, _ := runCLI(t, args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
	if code, out, _ := runCLI(t, "help"); code != 0 || !strings.Contains(out, "Usage") {
		t.Errorf("help: %d", code)
	}
}
