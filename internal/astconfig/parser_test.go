package astconfig

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"

	cli "github.com/gothicframework/cli/v4/internal/cli"
	config "github.com/gothicframework/core/config"
)

// runtimeMode parses a single Runtime{...} composite-literal expression and
// returns the ServeStaticFiles mode parseRuntime resolves. It exercises the same
// trailing-identifier logic the full Parse uses, without a testdata fixture per case.
func runtimeMode(t *testing.T, src string) config.StaticFilesMode {
	t.Helper()
	expr, err := parser.ParseExpr(src)
	if err != nil {
		t.Fatalf("ParseExpr(%q): %v", src, err)
	}
	rc, _ := parseRuntime(token.NewFileSet(), expr)
	return rc.ServeStaticFiles
}

func TestParseRuntimeServeStaticFilesEmbedded(t *testing.T) {
	if got := runtimeMode(t, `gothic.RuntimeConfig{ServeStaticFiles: gothic.EMBEDDED}`); got != config.EMBEDDED {
		t.Errorf("ServeStaticFiles = %d, want EMBEDDED (%d)", got, config.EMBEDDED)
	}
}

func TestParseRuntimeServeStaticFilesDisk(t *testing.T) {
	if got := runtimeMode(t, `gothic.RuntimeConfig{ServeStaticFiles: gothic.DISK}`); got != config.DISK {
		t.Errorf("ServeStaticFiles = %d, want DISK (%d)", got, config.DISK)
	}
}

// TestParseRuntimeServeStaticFilesDefaultsCDN checks that a config with
// NO Runtime block leaves cfg.Runtime.ServeStaticFiles at the zero value /
// documented default. testdata/basic declares no Runtime block.
func TestParseRuntimeServeStaticFilesDefaultsCDN(t *testing.T) {
	cfg, err := Parse("testdata/basic")
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}
	if cfg.Runtime.ServeStaticFiles != config.CDN {
		t.Errorf("ServeStaticFiles = %d, want CDN (%d) when no Runtime block is present", cfg.Runtime.ServeStaticFiles, config.CDN)
	}
}

// TestParseRuntimeServeStaticFilesUnknownMode ensures an unrecognized identifier
// falls back to CDN rather than erroring (mirrors parseProvider's
// permissive fallback for non-provider names).
func TestParseRuntimeServeStaticFilesUnknownMode(t *testing.T) {
	if got := runtimeMode(t, `gothic.RuntimeConfig{ServeStaticFiles: gothic.BOGUS_MODE}`); got != config.CDN {
		t.Errorf("ServeStaticFiles = %d, want CDN (%d) for an unknown mode", got, config.CDN)
	}
}

// TestParseRuntimeServeStaticFilesBareIdentifier covers the dot-import form where
// EMBEDDED appears as a bare Ident (no package qualifier).
func TestParseRuntimeServeStaticFilesBareIdentifier(t *testing.T) {
	if got := runtimeMode(t, `RuntimeConfig{ServeStaticFiles: EMBEDDED}`); got != config.EMBEDDED {
		t.Errorf("ServeStaticFiles = %d, want EMBEDDED (%d) for a bare identifier", got, config.EMBEDDED)
	}
}

func strPtr(s string) *string { return &s }

func TestParseBasic(t *testing.T) {
	cfg, err := Parse("testdata/basic")
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}
	if cfg.ProjectName != "basicapp" {
		t.Errorf("ProjectName = %q, want %q", cfg.ProjectName, "basicapp")
	}
	if cfg.GoModName != "example.com/basicapp" {
		t.Errorf("GoModName = %q, want %q", cfg.GoModName, "example.com/basicapp")
	}
	if cfg.Deploy == nil {
		t.Fatal("Deploy is nil")
	}
	if cfg.Deploy.Target != cli.AWS {
		t.Errorf("Target = %d, want AWS (%d)", cfg.Deploy.Target, cli.AWS)
	}
	aws := cfg.Deploy.Providers.AWS
	if aws.Region != "us-east-1" {
		t.Errorf("Region = %q, want us-east-1", aws.Region)
	}
	if aws.Profile != "default" {
		t.Errorf("Profile = %q, want default", aws.Profile)
	}
	if aws.ServerMemory != 512 {
		t.Errorf("ServerMemory = %d, want 512", aws.ServerMemory)
	}
	if aws.ServerTimeout != 30 {
		t.Errorf("ServerTimeout = %d, want 30", aws.ServerTimeout)
	}
	dev, ok := aws.Stages["dev"]
	if !ok {
		t.Fatal("missing dev stage")
	}
	port, ok := dev.ENV["PORT"]
	if !ok {
		t.Fatal("missing PORT env")
	}
	if port.Source != config.RawEnv || port.Value != "8080" {
		t.Errorf("PORT = %+v, want {RawEnv, 8080}", port)
	}
}

func TestParseFull(t *testing.T) {
	cfg, err := Parse("testdata/full")
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}
	if cfg.ProjectName != "fullapp" {
		t.Errorf("ProjectName = %q", cfg.ProjectName)
	}
	if cfg.GoModName != "example.com/fullapp" {
		t.Errorf("GoModName = %q", cfg.GoModName)
	}
	if cfg.TofuBinaryPath != "/usr/local/bin/tofu" {
		t.Errorf("TofuBinaryPath = %q", cfg.TofuBinaryPath)
	}
	if cfg.WasmBinary != "/opt/tinygo/bin/tinygo" {
		t.Errorf("WasmBinary = %q", cfg.WasmBinary)
	}
	if cfg.TailwindBinary != "/opt/tailwind/tailwindcss" {
		t.Errorf("TailwindBinary = %q", cfg.TailwindBinary)
	}
	if cfg.OptimizeImages.LowResolutionRate != 20 {
		t.Errorf("LowResolutionRate = %d, want 20", cfg.OptimizeImages.LowResolutionRate)
	}
	if cfg.OptimizeImages.Quality != 82 {
		t.Errorf("Quality = %d, want 82", cfg.OptimizeImages.Quality)
	}
	if cfg.Deploy == nil {
		t.Fatal("Deploy is nil")
	}
	if cfg.Deploy.Target != cli.AWS {
		t.Errorf("Target = %d, want AWS (%d)", cfg.Deploy.Target, cli.AWS)
	}
	aws := cfg.Deploy.Providers.AWS
	if aws.ServerMemory != 1024 || aws.ServerTimeout != 60 {
		t.Errorf("server mem/timeout = %d/%d", aws.ServerMemory, aws.ServerTimeout)
	}
	if aws.Region != "us-west-2" || aws.Profile != "prod-profile" {
		t.Errorf("region/profile = %q/%q", aws.Region, aws.Profile)
	}

	if _, ok := aws.Stages["dev"]; !ok {
		t.Error("missing dev stage")
	}
	prod, ok := aws.Stages["prod"]
	if !ok {
		t.Fatal("missing prod stage")
	}

	// Optional source-aware domain fields: each parses to an *EnvValue carrying the
	// builder's source (raw / SSM / Secrets Manager) and argument.
	checkVal := func(name string, got *config.EnvValue, want config.EnvValue) {
		if got == nil {
			t.Errorf("%s is nil, want %+v", name, want)
		} else if *got != want {
			t.Errorf("%s = %+v, want %+v", name, *got, want)
		}
	}
	checkVal("HostedZoneId", prod.HostedZoneId, config.EnvValue{Source: config.SSMParamEnv, Value: "/fullapp/prod/hosted-zone"})
	checkVal("CustomDomain", prod.CustomDomain, config.EnvValue{Source: config.RawEnv, Value: "app.example.com"})
	checkVal("CertificateArn", prod.CertificateArn, config.EnvValue{Source: config.SecretsManagerEnv, Value: "/fullapp/prod/cert-arn"})
	checkVal("WafArn", prod.WafArn, config.EnvValue{Source: config.RawEnv, Value: "arn:aws:wafv2:us-west-2:111122223333:global/webacl/xyz"})

	// ENV source types.
	want := map[string]config.EnvValue{
		"PORT":        {Source: config.RawEnv, Value: "443"},
		"DB_URL":      {Source: config.SSMParamEnv, Value: "/fullapp/prod/db-url"},
		"API_KEY":     {Source: config.SecretsManagerEnv, Value: "/fullapp/prod/api-key"},
		"JSON_SECRET": {Source: config.SecretsManagerEnv, Value: "/fullapp/prod/creds", JSONKey: "password"},
		"JSON_PARAM":  {Source: config.SSMParamEnv, Value: "/fullapp/prod/config", JSONKey: "host"},
	}
	for k, w := range want {
		got, ok := prod.ENV[k]
		if !ok {
			t.Errorf("missing env %q", k)
			continue
		}
		if got != w {
			t.Errorf("env %q = %+v, want %+v", k, got, w)
		}
	}
}

// TestParseProviderDefaultsToAWS locks in that a Deploy block omitting Provider
// still resolves to AWS (the zero value) and the AWS settings under
// Providers.AWS are read.
func TestParseProviderDefaultsToAWS(t *testing.T) {
	cfg, err := Parse("testdata/noprovider")
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}
	if cfg.Deploy == nil {
		t.Fatal("Deploy is nil")
	}
	if cfg.Deploy.Target != cli.AWS {
		t.Errorf("Target = %d, want AWS (%d) by default", cfg.Deploy.Target, cli.AWS)
	}
	if cfg.Deploy.Providers.AWS.Region != "eu-west-1" {
		t.Errorf("Region = %q, want eu-west-1", cfg.Deploy.Providers.AWS.Region)
	}
}

// TestParseUnknownProvider ensures an unsupported provider name (e.g. gothic.Azure)
// is rejected with a clear error naming the valid providers.
func TestParseUnknownProvider(t *testing.T) {
	_, err := Parse("testdata/badprovider")
	if err == nil {
		t.Fatal("expected error for unknown deploy target, got nil")
	}
	if !strings.Contains(err.Error(), "unknown deploy target") {
		t.Errorf("error = %q, want it to contain %q", err.Error(), "unknown deploy target")
	}
}

// TestParseGCPProvider ensures a full GCP selection parses end to end: the
// provider selector, the project/region and the per-stage settings land in the
// internal mirror types.
func TestParseGCPProvider(t *testing.T) {
	cfg, err := Parse("testdata/gcpprovider")
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}
	if cfg.Deploy == nil {
		t.Fatal("Deploy is nil")
	}
	if cfg.Deploy.Target != cli.GCP {
		t.Errorf("Target = %d, want GCP (%d)", cfg.Deploy.Target, cli.GCP)
	}
	gcp := cfg.Deploy.Providers.GCP
	if gcp.Project != "my-app-prod" {
		t.Errorf("Project = %q, want my-app-prod", gcp.Project)
	}
	if gcp.Region != "southamerica-east1" {
		t.Errorf("Region = %q, want southamerica-east1", gcp.Region)
	}
	if gcp.DNSZone != "example-com" {
		t.Errorf("DNSZone = %q, want example-com", gcp.DNSZone)
	}
	dev, ok := gcp.Stages["dev"]
	if !ok {
		t.Fatal("stage dev was not parsed")
	}
	if dev.ENV["PORT"].Source != config.RawEnv || dev.ENV["PORT"].Value != "8080" {
		t.Errorf("dev ENV PORT = %+v, want raw gothic.Env(\"8080\")", dev.ENV["PORT"])
	}
	prod, ok := gcp.Stages["prod"]
	if !ok {
		t.Fatal("stage prod was not parsed")
	}
	if prod.CustomDomain == nil || prod.CustomDomain.Source != config.RawEnv || prod.CustomDomain.Value != "app.example.com" {
		t.Errorf("prod CustomDomain = %+v, want raw gothic.Env(\"app.example.com\")", prod.CustomDomain)
	}
	// Nothing was declared under Providers.AWS, so the AWS subtree stays empty.
	if len(cfg.Deploy.Providers.AWS.Stages) != 0 {
		t.Errorf("AWS stages = %d, want 0", len(cfg.Deploy.Providers.AWS.Stages))
	}
}

func TestParseUnknownEnvBuilder(t *testing.T) {
	_, err := Parse("testdata/badenv")
	if err == nil {
		t.Fatal("expected error for unknown ENV builder, got nil")
	}
	if !strings.Contains(err.Error(), "unknown builder") {
		t.Errorf("error = %q, want it to contain %q", err.Error(), "unknown builder")
	}
}

func TestParseDynamicEnvDropped(t *testing.T) {
	cfg, err := Parse("testdata/dynamic")
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}
	dev := cfg.Deploy.Providers.AWS.Stages["dev"]
	if _, ok := dev.ENV["PORT"]; !ok {
		t.Error("static PORT should be present")
	}
	if _, ok := dev.ENV["DYNAMIC"]; ok {
		t.Error("dynamic os.Getenv value should be silently dropped")
	}
}

func TestHasHook(t *testing.T) {
	tests := []struct {
		dir  string
		hook string
		want bool
	}{
		{"testdata/full", "BeforeDeploy", true},
		{"testdata/full", "AfterDeploy", false},
		{"testdata/nohook", "BeforeDeploy", false},
	}
	for _, tt := range tests {
		got, err := HasHook(tt.dir, tt.hook)
		if err != nil {
			t.Fatalf("HasHook(%s, %s) error: %v", tt.dir, tt.hook, err)
		}
		if got != tt.want {
			t.Errorf("HasHook(%s, %s) = %v, want %v", tt.dir, tt.hook, got, tt.want)
		}
	}
}

// TestParseCDN verifies the CDN block parses into the internal config via the
// gothic.Allow* builders: an omitted field stays unset (Behavior ""), and an
// Allow(...) whitelist captures its names.
func TestParseCDN(t *testing.T) {
	cfg, err := Parse("testdata/cdn")
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}
	cdn := cfg.Deploy.Providers.AWS.CDN

	if b := cdn.QueryParams.Behavior(); b != "" {
		t.Errorf("QueryParams.Behavior() = %q, want \"\" (unset → field default) when omitted", b)
	}

	if b := cdn.Cookies.Behavior(); b != "whitelist" {
		t.Errorf("Cookies.Behavior() = %q, want whitelist", b)
	}
	if got, want := strings.Join(cdn.Cookies.Items(), ","), "session,theme"; got != want {
		t.Errorf("Cookies.Items() = %q, want %q", got, want)
	}

	if b := cdn.Headers.Behavior(); b != "whitelist" {
		t.Errorf("Headers.Behavior() = %q, want whitelist", b)
	}
	if got, want := strings.Join(cdn.Headers.Items(), ","), "CloudFront-Viewer-Country"; got != want {
		t.Errorf("Headers.Items() = %q, want %q", got, want)
	}
}

func TestParseMissingFile(t *testing.T) {
	_, err := Parse("testdata/does-not-exist")
	if err == nil {
		t.Fatal("expected error for missing gothic.config.go")
	}
}

// TestParseFrameworkModulesPinned covers a go.mod that requires the published
// framework libraries at pinned versions, alongside non-framework requires and
// a dev-harness-style replace directive (the replace must not change what's
// recorded — the require version is the truth).
func TestParseFrameworkModulesPinned(t *testing.T) {
	cfg, err := Parse("testdata/pinned")
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}
	got := cfg.FrameworkModules
	want := []cli.FrameworkModule{
		{Path: "github.com/gothicframework/components", Version: "v1.3.0"},
		{Path: "github.com/gothicframework/core", Version: "v1.6.0"},
		{Path: "github.com/gothicframework/middlewares", Version: "v1.3.0"},
	}
	if len(got) != len(want) {
		t.Fatalf("FrameworkModules = %d entries (%v), want %d", len(got), got, len(want))
	}
	for i, w := range want {
		if got[i] != w {
			t.Errorf("FrameworkModules[%d] = %+v, want %+v", i, got[i], w)
		}
	}
	// Sorted by module path: components < core < middlewares.
	if !(got[0].Path < got[1].Path && got[1].Path < got[2].Path) {
		t.Errorf("FrameworkModules not sorted by path: %v", got)
	}
}

// TestParseFrameworkModulesNone covers a project whose go.mod (in its most
// literal form) declares no gothicframework requires — the field stays nil/empty.
func TestParseFrameworkModulesNone(t *testing.T) {
	cfg, err := Parse("testdata/basic")
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}
	if len(cfg.FrameworkModules) != 0 {
		t.Errorf("FrameworkModules = %v, want empty when go.mod has no gothicframework require", cfg.FrameworkModules)
	}
}
