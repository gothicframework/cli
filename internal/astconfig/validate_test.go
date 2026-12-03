package astconfig

import (
	"strings"
	"testing"

	cli "github.com/gothicframework/cli/v4/internal/cli"
	config "github.com/gothicframework/core/config"
)

// basicProfile builds the canonical valid GCP basic profile: the simple setup
// (container serves the site, per-instance in-memory cache).
func basicProfile(gcpBlock bool, serving config.GCPServing, rc cli.RuntimeConfig) *cli.Config {
	cfg := &cli.Config{
		Runtime: rc,
		Deploy: &cli.DeployConfig{
			Target: cli.GCP,
			Providers: cli.Providers{
				GCP: cli.GCPProvider{
					Project: "my-app-prod",
					Region:  "southamerica-east1",
					Serving: serving,
					Stages: map[string]cli.GCPStageEnv{
						"dev": {},
					},
				},
			},
		},
	}
	if gcpBlock {
		cfg.Deploy.DeclaredBlocks = map[string]bool{"GCP": true}
	}
	return cfg
}

func basicRuntime() cli.RuntimeConfig {
	return cli.RuntimeConfig{
		ServeStaticFiles: config.DISK,
		CacheStrategy:    config.IN_MEMORY,
	}
}

func TestValidateTargetWithoutDeclaredBlock(t *testing.T) {
	err := validateParsed(basicProfile(false, config.GCPCloudRunBasic, basicRuntime()))
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	if !strings.Contains(err.Error(), "Deploy.Providers.GCP") {
		t.Errorf("error should name the missing block, got: %v", err)
	}
}

func TestValidateBasicProfileCacheMatrix(t *testing.T) {
	// IN_MEMORY is the only deliverable cache of the basic profile.
	if err := validateParsed(basicProfile(true, config.GCPCloudRunBasic, basicRuntime())); err != nil {
		t.Errorf("basic profile with per-instance cache must validate, got: %v", err)
	}

	rc := basicRuntime()
	rc.CacheStrategy = config.CACHE_CONTROL_HEADERS
	err := validateParsed(basicProfile(true, config.GCPCloudRunBasic, rc))
	if err == nil || !strings.Contains(err.Error(), "gothic.IN_MEMORY") {
		t.Errorf("basic profile with header-only caching must name IN_MEMORY, got: %v", err)
	}

	rc.CacheStrategy = config.REDIS
	err = validateParsed(basicProfile(true, config.GCPCloudRunBasic, rc))
	if err == nil || !strings.Contains(err.Error(), "no wired in-cloud home") {
		t.Errorf("REDIS without an in-cloud home must fail loudly, got: %v", err)
	}
}

func TestValidateCDNProfileMatrix(t *testing.T) {
	cfg := basicProfile(true, config.GCPCDNWithLoadBalancer, cli.RuntimeConfig{
		ServeStaticFiles: config.CDN,
		CacheStrategy:    config.CACHE_CONTROL_HEADERS,
	})
	// Without the stage domain: error naming the stage.
	err := validateParsed(cfg)
	if err == nil || !strings.Contains(err.Error(), `"dev"`) {
		t.Errorf("CDN profile without a stage domain must name the stage, got: %v", err)
	}

	// With the domain declared on every stage the profile validates.
	cfg.Deploy.Providers.GCP.Stages["dev"] = cli.GCPStageEnv{
		CustomDomain: &config.EnvValue{Source: config.RawEnv, Value: "app.example.com"},
	}
	if err := validateParsed(cfg); err != nil {
		t.Errorf("CDN profile with domains must validate, got: %v", err)
	}

	// Container-side serving contradicts the bucket-streaming CDN profile.
	cfg.Runtime.ServeStaticFiles = config.EMBEDDED
	if err := validateParsed(cfg); err == nil || !strings.Contains(err.Error(), "private GCS bucket") {
		t.Errorf("EMBEDDED under the CDN profile must be rejected, got: %v", err)
	}

	// In-memory under the CDN profile: the edge is the cache.
	cfg.Runtime.ServeStaticFiles = config.CDN
	cfg.Runtime.CacheStrategy = config.IN_MEMORY
	if err := validateParsed(cfg); err == nil || !strings.Contains(err.Error(), "Cloud CDN edge") {
		t.Errorf("IN_MEMORY under the CDN profile must point at the edge, got: %v", err)
	}
}

func TestValidateAWSCDNOnly(t *testing.T) {
	cfg := &cli.Config{
		Runtime: cli.RuntimeConfig{CacheStrategy: config.CACHE_CONTROL_HEADERS},
		Deploy: &cli.DeployConfig{
			Target:         cli.AWS,
			Providers:      cli.Providers{AWS: cli.AWSProvider{Region: "us-east-1"}},
			DeclaredBlocks: map[string]bool{"AWS": true},
		},
	}
	if err := validateParsed(cfg); err != nil {
		t.Errorf("AWS with CDN-level caching must validate, got: %v", err)
	}

	cfg.Runtime.CacheStrategy = config.REDIS
	err := validateParsed(cfg)
	if err == nil || !strings.Contains(err.Error(), "provisions AWS services only") {
		t.Errorf("AWS with REDIS must reject third-party/in-cloud Redis alike, got: %v", err)
	}
}

func TestValidateBinaryTargetAllowsEverythingWithAHomeForRedis(t *testing.T) {
	base := &cli.Config{
		Runtime: cli.RuntimeConfig{CacheStrategy: config.CACHE_CONTROL_HEADERS,
			ServeStaticFiles: config.DISK},
		Deploy: &cli.DeployConfig{
			Target:         cli.Binary,
			Providers:      cli.Providers{},
			DeclaredBlocks: map[string]bool{},
		},
	}
	for _, s := range []config.CacheType{config.CACHE_CONTROL_HEADERS, config.IN_MEMORY, config.LOCAL_FILES} {
		cfg := *base
		cfg.Runtime.CacheStrategy = s
		if err := validateParsed(&cfg); err != nil {
			t.Errorf("Binary target must accept %s, got: %v", strategyName(s), err)
		}
	}

	// REDIS is allowed with the URL of the user's own server.
	rc := cli.RuntimeConfig{CacheStrategy: config.REDIS,
		ServeStaticFiles: config.EMBEDDED,
		CacheConfig:      &config.CacheConfig{RedisURL: "redis://my-vps:6379"}}
	if err := validateParsed(&cli.Config{Runtime: rc, Deploy: base.Deploy}); err != nil {
		t.Errorf("Binary REDIS with a URL must validate, got: %v", err)
	}

	// REDIS without any home fails: nothing provisions Redis here.
	rc.CacheConfig = nil
	err := validateParsed(&cli.Config{Runtime: rc, Deploy: base.Deploy})
	if err == nil || !strings.Contains(err.Error(), "CacheConfig.RedisURL") {
		t.Errorf("Binary REDIS without a URL must name the fix, got: %v", err)
	}

	// Provider-CDN statics are not deliverable on a self-hosted box.
	rc.CacheConfig = nil
	rc.CacheStrategy = config.IN_MEMORY
	rc.ServeStaticFiles = config.CDN
	err = validateParsed(&cli.Config{Runtime: rc, Deploy: base.Deploy})
	if err == nil || !strings.Contains(err.Error(), "gothic.EMBEDDED") {
		t.Errorf("Binary with CDN statics must point at EMBEDDED/DISK, got: %v", err)
	}
}

func TestValidateNoDeployIsUntouched(t *testing.T) {
	// A project without a Deploy block never deploys; the runtime matrix does
	// not apply (dev and self-host keep the full strategy menu).
	cfg := &cli.Config{Runtime: cli.RuntimeConfig{CacheStrategy: config.REDIS,
		CacheConfig: &config.CacheConfig{RedisURL: "redis://localhost:6379"}}}
	if err := validateParsed(cfg); err != nil {
		t.Errorf("no Deploy block must skip validation, got: %v", err)
	}
}
