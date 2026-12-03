package tofu

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --- GcpCDN SyncAssets tests ---

func TestGcpCDNUploadObjectGzipContentTypeAndEncoding(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.wasm.gz"), []byte("gz"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	cdn := &GcpCDN{}

	// Content-type for .wasm.gz should be application/wasm
	ct := cdn.contentTypeForPath("app.wasm.gz")
	if ct != "application/wasm" {
		t.Errorf("contentTypeForPath(.wasm.gz) = %q, want application/wasm", ct)
	}

	// Cache-control for .wasm.gz should be 1-day TTL
	cc := cdn.cacheControlForPath("app.wasm.gz")
	if cc != "public, max-age=86400, stale-while-revalidate=604800" {
		t.Errorf("cacheControlForPath(.wasm.gz) = %q, want public, max-age=86400, stale-while-revalidate=604800", cc)
	}
}

func TestGcpCDNUploadObjectBrotliContentTypeAndEncoding(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.wasm.br"), []byte("br"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	cdn := &GcpCDN{}

	// Content-type for .wasm.br should be application/wasm
	ct := cdn.contentTypeForPath("app.wasm.br")
	if ct != "application/wasm" {
		t.Errorf("contentTypeForPath(.wasm.br) = %q, want application/wasm", ct)
	}

	// Cache-control for .wasm.br should be 1-day TTL
	cc := cdn.cacheControlForPath("app.wasm.br")
	if cc != "public, max-age=86400, stale-while-revalidate=604800" {
		t.Errorf("cacheControlForPath(.wasm.br) = %q, want public, max-age=86400, stale-while-revalidate=604800", cc)
	}
}

func TestGcpCDNUploadObjectImageContentType(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "image.png"), []byte("png"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	cdn := &GcpCDN{}

	// Content-type for .png should be image/png
	ct := cdn.contentTypeForPath("image.png")
	if ct != "image/png" {
		t.Errorf("contentTypeForPath(.png) = %q, want image/png", ct)
	}

	// Cache-control for .png should be immutable 1 year
	cc := cdn.cacheControlForPath("image.png")
	if cc != "public, max-age=31536000, immutable" {
		t.Errorf("cacheControlForPath(.png) = %q, want public, max-age=31536000, immutable", cc)
	}
}

// TestGcpCDNInvalidateCacheRunsURLMapFlush verifies the invalidation shells
// out to gcloud with the stage's url map and the whole-site path, through a
// stub that records the invocation.
func TestGcpCDNInvalidateCacheRunsURLMapFlush(t *testing.T) {
	log := filepath.Join(t.TempDir(), "args.log")
	stub := filepath.Join(t.TempDir(), "gcloud-stub")
	script := fmt.Sprintf("#!/bin/sh\necho \"$@\" >> %s\n", log)
	if err := os.WriteFile(stub, []byte(script), 0755); err != nil {
		t.Fatalf("writing stub: %v", err)
	}
	gcloudCommand = stub
	defer func() { gcloudCommand = "gcloud" }()

	cdn := &GcpCDN{}
	if err := cdn.InvalidateCache(context.Background(), "app-dev-url-map"); err != nil {
		t.Fatalf("InvalidateCache: %v", err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("the stub never ran: %v", err)
	}
	invocation := string(data)
	for _, want := range []string{"compute", "url-maps", "invalidate-cdn-cache", "app-dev-url-map", "--path=/*"} {
		if !strings.Contains(invocation, want) {
			t.Errorf("invocation missing %q, got: %s", want, invocation)
		}
	}
}

// TestGcpCDNInvalidateCacheReportsGcloudFailure surfaces the gcloud failure
// with the url map named, instead of a bare exit status.
func TestGcpCDNInvalidateCacheReportsGcloudFailure(t *testing.T) {
	stub := filepath.Join(t.TempDir(), "gcloud-failing")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\necho boom >&2\nexit 1\n"), 0755); err != nil {
		t.Fatalf("writing stub: %v", err)
	}
	gcloudCommand = stub
	defer func() { gcloudCommand = "gcloud" }()

	cdn := &GcpCDN{}
	err := cdn.InvalidateCache(context.Background(), "app-dev-url-map")
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	if !strings.Contains(err.Error(), "app-dev-url-map") {
		t.Errorf("error should name the url map, got: %v", err)
	}
}
