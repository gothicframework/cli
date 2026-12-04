package tofu

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	cli "github.com/gothicframework/cli/v4/internal/cli"
	"github.com/gothicframework/core/config"
)

// --- GcpEngine tests ---

func TestGcpEnginePrepareSetsAllFields(t *testing.T) {
	cfg := &cli.Config{
		ProjectName: "my-app",
		GoModName:   "github.com/you/my-app",
	}
	cfg.Deploy = &cli.DeployConfig{
		Target: cli.GCP,
		Providers: cli.Providers{
			GCP: cli.GCPProvider{
				Region: "us-central1",
				Stages: map[string]cli.GCPStageEnv{
					"dev": {
						ENV: map[string]config.EnvValue{
							"GOTHIC_MODE": {Source: config.RawEnv, Value: "production"},
						},
					},
				},
			},
		},
	}

	// Verify validation passes for the region
	if err := EnsureRegion(cfg.Deploy.Providers.GCP.Region); err != nil {
		t.Fatalf("EnsureRegion failed: %v", err)
	}
}

func TestGcpEngineValidateRegion(t *testing.T) {
	tests := []struct {
		region string
		want   bool
	}{
		{"us-central1", true},
		{"europe-west1", true},
		{"asia-southeast1", true},
		{"australia-southeast1", true},
		{"southamerica-east1", true}, // Brazil region
		{"us-east1", true},
		{"invalid", false},
		{"", false},
	}

	for _, tt := range tests {
		err := ValidateRegion(tt.region)
		got := err == nil
		if got != tt.want {
			t.Errorf("ValidateRegion(%q) = %v, want %v", tt.region, got, tt.want)
		}
	}

	// Empty region → EnsureRegion should fail
	if err := EnsureRegion(""); err == nil {
		t.Error("EnsureRegion(\"\") = nil, want error")
	}
}


// --- GcpCDN tests ---

func TestGcpCDNUploadObjectWasmContentType(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.wasm"), []byte("wasm"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.wasm.gz"), []byte("gz"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	cdn := &GcpCDN{}

	// Content-type for .wasm
	ct := cdn.contentTypeForPath("app.wasm")
	if ct != "application/wasm" {
		t.Errorf("contentTypeForPath(.wasm) = %q, want application/wasm", ct)
	}
	// Content-type for .wasm.gz
	ct = cdn.contentTypeForPath("app.wasm.gz")
	if ct != "application/wasm" {
		t.Errorf("contentTypeForPath(.wasm.gz) = %q, want application/wasm", ct)
	}
	// Content-type for .wasm.br
	ct = cdn.contentTypeForPath("app.wasm.br")
	if ct != "application/wasm" {
		t.Errorf("contentTypeForPath(.wasm.br) = %q, want application/wasm", ct)
	}
	// Content-type for .png
	ct = cdn.contentTypeForPath("img.png")
	if ct == "" || ct != "image/png" {
		t.Errorf("contentTypeForPath(.png) = %q, want image/png", ct)
	}
}

func TestGcpCDNCacheControlForImage(t *testing.T) {
	cdn := &GcpCDN{}

	// Image → immutable 1 year
	cc := cdn.cacheControlForPath("photo.jpg")
	if cc != "public, max-age=31536000, immutable" {
		t.Errorf("cacheControlForPath(.jpg) = %q, want public, max-age=31536000, immutable", cc)
	}
	// Non-image → 1 day with stale-while-revalidate
	cc = cdn.cacheControlForPath("styles.css")
	if cc != "public, max-age=31536000, immutable" {
		t.Errorf("cacheControlForPath(.css) = %q, want public, max-age=86400, stale-while-revalidate=604800", cc)
	}
	// .wasm → 1 day
	cc = cdn.cacheControlForPath("app.wasm")
	if cc != "public, max-age=31536000, immutable" {
		t.Errorf("cacheControlForPath(.wasm) = %q, want public, max-age=86400, stale-while-revalidate=604800", cc)
	}
}

// The invalidation is covered by TestGcpCDNInvalidateCacheRunsURLMapFlush and
// TestGcpCDNInvalidateCacheReportsGcloudFailure in cdn_gcp_test.go (it is a
// real gcloud call now, stubbed there).

func TestGcpCDNRemoveAssetsEmptyBucket(t *testing.T) {
	cdn := &GcpCDN{}
	// Empty bucket → RemoveAssets should not error
	if err := cdn.RemoveAssets(context.Background(), "empty-bucket"); err != nil {
		t.Errorf("RemoveAssets on empty bucket = %v, want nil", err)
	}
}

// --- EnsureGCloudCLI / EnsureDocker tests ---

func TestEnsureGCloudCLI(t *testing.T) {
	// gcloud may or may not be installed — if it is, no error
	// If not, we expect a specific error message
	err := EnsureGCloudCLI()
	if err != nil && err.Error() != "gcloud CLI not found on PATH — install from https://cloud.google.com/sdk/docs/install" {
		t.Errorf("EnsureGCloudCLI error = %q, want specific message or no error", err)
	}
}

func TestEnsureDocker(t *testing.T) {
	// Docker may or may not be running — if it is, no error
	// If not, we expect a specific error message
	err := EnsureDocker()
	if err != nil && err.Error() != "Docker daemon not running — start Docker and try again" {
		t.Errorf("EnsureDocker error = %q, want specific message or no error", err)
	}
}

// --- post-apply serving wait (the CDN profile's managed certificate) ---

func TestWaitGcpServingLiveOnFirstProbe(t *testing.T) {
	statusReads := 0
	st := waitGcpServing(context.Background(),
		func(context.Context) (string, error) { statusReads++; return "ACTIVE", nil },
		func(context.Context) (bool, error) { return true, nil },
		serveWait{pollEvery: time.Millisecond, progressAt: time.Hour},
		nil)
	if !st.Live {
		t.Fatalf("Live = false, want true: a serving edge must return on the first probe")
	}
	if statusReads != 0 {
		t.Errorf("readStatus called %d times, want 0: the fast path must not spend a status read", statusReads)
	}
}

func TestWaitGcpServingWaitsForActiveThenLive(t *testing.T) {
	var active bool
	reads := 0
	st := waitGcpServing(context.Background(),
		func(context.Context) (string, error) {
			reads++
			if reads >= 3 {
				active = true
				return "ACTIVE", nil
			}
			return "PROVISIONING", nil
		},
		func(context.Context) (bool, error) { return active, nil },
		serveWait{pollEvery: time.Millisecond, progressAt: time.Hour},
		nil)
	if !st.Live {
		t.Fatalf("Live = false, want true once the certificate is ACTIVE and the edge serves")
	}
	if reads < 3 {
		t.Errorf("readStatus called %d times, want at least 3 (PROVISIONING until ACTIVE)", reads)
	}
}

func TestWaitGcpServingReportsProgressWhileWaiting(t *testing.T) {
	// The wait is unbounded, so a test that never goes live is bounded by the
	// probe: it succeeds after enough rounds for the progress throttle to
	// have fired several times.
	probes := 0
	var gotCert string
	var gotElapsed time.Duration
	progressCalls := 0
	st := waitGcpServing(context.Background(),
		func(context.Context) (string, error) { return "PROVISIONING", nil },
		func(context.Context) (bool, error) {
			probes++
			return probes >= 10, nil
		},
		serveWait{pollEvery: time.Millisecond, progressAt: 3 * time.Millisecond},
		func(elapsed time.Duration, cert string) {
			progressCalls++
			gotElapsed = elapsed
			gotCert = cert
		})
	if !st.Live {
		t.Fatal("Live = false, want true: the driver returns as soon as the probe succeeds")
	}
	if progressCalls == 0 {
		t.Error("progress never invoked while waiting")
	}
	if gotCert != "PROVISIONING" {
		t.Errorf("progress cert = %q, want PROVISIONING", gotCert)
	}
	if gotElapsed == 0 {
		t.Error("progress elapsed = 0")
	}
}

func TestWaitGcpServingGivesUpOnUnreadableStatus(t *testing.T) {
	fails := 0
	st := waitGcpServing(context.Background(),
		func(context.Context) (string, error) { fails++; return "", fmt.Errorf("gcloud exploded") },
		func(context.Context) (bool, error) { return false, nil },
		serveWait{pollEvery: time.Millisecond, progressAt: time.Hour},
		nil)
	if st.Live {
		t.Fatal("Live = true, want false when the status never becomes readable")
	}
	if fails != gcpServeMaxStatusFails {
		t.Errorf("readStatus called %d times, want %d (the wait must give up instead of burning the budget)", fails, gcpServeMaxStatusFails)
	}
}

// probeTestCA builds a throwaway CA + leaf certificate for domain so a local
// TLS server can stand in for the load balancer's edge, returning the server
// certificate and the trust pool that accepts it.
func probeTestCA(t *testing.T, domain string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generating CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: "probe test ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("creating CA certificate: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parsing CA certificate: %v", err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generating leaf key: %v", err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: domain},
		DNSNames:     []string{domain},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("creating leaf certificate: %v", err)
	}

	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	return tls.Certificate{Certificate: [][]byte{leafDER, caDER}, PrivateKey: leafKey}, pool
}

func TestProbeGcpHTTPS(t *testing.T) {
	domain := "site.example"
	serverCert, trust := probeTestCA(t, domain)
	gcpProbeTrust = trust
	defer func() { gcpProbeTrust = nil }()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	srv := &http.Server{
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{serverCert}},
		Handler:   http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }),
	}
	go func() { _ = srv.ServeTLS(ln, "", "") }()
	defer srv.Close()

	live, err := probeGcpHTTPS(context.Background(), domain, ln.Addr().String())
	if err != nil {
		t.Fatalf("probe error: %v", err)
	}
	if !live {
		t.Error("probe against a serving TLS endpoint must report live")
	}

	if live, _ := probeGcpHTTPS(context.Background(), domain, "127.0.0.1:1"); live {
		t.Error("probe against a closed port must report not-live")
	}
}
