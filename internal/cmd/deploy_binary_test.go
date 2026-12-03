package cmd

// Unit tests for the Binary deploy target: the server-binary build and the
// hosting instructions the config implies.

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gothic_cli "github.com/gothicframework/cli/v4/internal/cli"
	gothic_config "github.com/gothicframework/core/config"
)

// TestBuildServerBinary compiles a minimal main package and expects the
// binary at .gothicCli/bin/gothic-server under the project root.
func TestBuildServerBinary(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module testbin\n\ngo 1.26\n")
	writeFile(t, filepath.Join(root, "main.go"), "package main\n\nfunc main() {}\n")

	binPath, err := buildServerBinary(root)
	if err != nil {
		t.Fatalf("buildServerBinary: %v", err)
	}
	if want := filepath.Join(root, ".gothicCli", "bin", "gothic-server"); binPath != want {
		t.Errorf("binary path = %q, want %q", binPath, want)
	}
	if _, err := os.Stat(binPath); err != nil {
		t.Errorf("binary not on disk: %v", err)
	}
}

// TestBuildServerBinaryReportsGoErrors surfaces the compiler output when the
// package does not build, instead of failing with a bare exit status.
func TestBuildServerBinaryReportsGoErrors(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module testbin\n\ngo 1.26\n")
	writeFile(t, filepath.Join(root, "main.go"), "package main\n\nfunc main() { undefinedSymbol() }\n")

	_, err := buildServerBinary(root)
	if err == nil {
		t.Fatal("expected a build error, got nil")
	}
	if !strings.Contains(err.Error(), "undefinedSymbol") {
		t.Errorf("error should carry the compiler output, got: %v", err)
	}
}

// TestPrintBinaryInstructions walks the instruction matrix: where the assets
// live per ServeStaticFiles, which cache line prints per CacheStrategy, and
// that a Redis URL (a credential) never reaches the output.
func TestPrintBinaryInstructions(t *testing.T) {
	rc := gothic_cli.RuntimeConfig{
		ServeStaticFiles: gothic_config.EMBEDDED,
		CacheStrategy:    gothic_config.IN_MEMORY,
	}
	var out bytes.Buffer
	printBinaryInstructions(&out, rc, "/tmp/gothic-server")
	text := out.String()
	if !strings.Contains(text, "ONE file") {
		t.Errorf("EMBEDDED instructions should say the binary carries the assets, got: %s", text)
	}
	if !strings.Contains(text, "MaxEntries") {
		t.Errorf("IN_MEMORY cache line should mention MaxEntries, got: %s", text)
	}

	rc = gothic_cli.RuntimeConfig{
		ServeStaticFiles: gothic_config.DISK,
		CacheStrategy:    gothic_config.REDIS,
		CacheConfig:      &gothic_config.CacheConfig{RedisURL: "redis://secret-vps:6379"},
	}
	out.Reset()
	printBinaryInstructions(&out, rc, "/tmp/gothic-server")
	text = out.String()
	if !strings.Contains(text, "./public folder") {
		t.Errorf("DISK instructions should say to copy the public folder, got: %s", text)
	}
	if !strings.Contains(text, "REDIS at the CacheConfig.RedisURL") {
		t.Errorf("REDIS cache line should name the config field, got: %s", text)
	}
	if strings.Contains(text, "secret-vps") {
		t.Error("the Redis URL is a credential and must never be printed")
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
