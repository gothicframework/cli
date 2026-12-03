package astconfig

import (
	"fmt"
	"sort"

	cli "github.com/gothicframework/cli/v4/internal/cli"
	config "github.com/gothicframework/core/config"
)

// validateParsed enforces the production cache and serving rules at config
// load. The config is the contract: whatever it cannot deliver fails here with
// the reason, and the deploy never downgrades silently. The rules:
//
//   - Target must name a Providers block the file actually declared.
//   - Every cloud stack provisions ONLY services of its own cloud, built by
//     OpenTofu: no third-party cache or storage is wired in. The centralized
//     caches that exist are the cloud's own (CloudFront on AWS, Cloud CDN on
//     GCP's CDN profile); per-instance memory is the accepted basic-profile
//     cache, whose known cost is one cache per instance that starts empty.
//   - ServeStaticFiles must agree with the serving profile: the basic GCP
//     profile serves from the container (DISK/EMBEDDED), the CDN profile
//     streams the assets from the private bucket (CDN), and every CDN-profile
//     stage needs a CustomDomain (the managed certificate has nothing to
//     issue otherwise).
func validateParsed(cfg *cli.Config) error {
	if cfg.Deploy == nil {
		return nil
	}
	dc := cfg.Deploy
	rc := cfg.Runtime

	// The Target must point at a cloud the file declared. Binary is exempt: it
	// targets the user's own server and has no cloud settings block.
	target := providerTypeName(dc.Target)
	if dc.Target != cli.Binary && !dc.DeclaredBlocks[target] {
		return fmt.Errorf("Deploy.Target selects gothic.%s but no Deploy.Providers.%s block is declared in gothic.config.go: declare the %s block or point Target at a cloud you declared", target, target, target)
	}

	switch dc.Target {
	case cli.GCP:
		if err := validateGCP(dc, rc); err != nil {
			return err
		}
	case cli.AWS:
		if rc.CacheStrategy != config.CACHE_CONTROL_HEADERS {
			return fmt.Errorf("AWS deploys cache at the CDN layer (CloudFront) only: Lambda instances are ephemeral, so per-instance memory diverges, and the stack provisions AWS services only, with no AWS Redis wired. Set Runtime.CacheStrategy: gothic.CACHE_CONTROL_HEADERS (found %s)", strategyName(rc.CacheStrategy))
		}
	case cli.Binary:
		// The self-hosting target builds a binary for the user's own server;
		// every cache strategy is allowed there, it is their box. Two
		// deliverable questions remain. CDN statics are a cloud provider's
		// managed CDN, which does not exist on a self-hosted box: the files
		// ride inside the binary or travel as the ./public folder. And REDIS
		// has no provisioner here: the URL of the user's own server is the
		// only home it can have.
		if rc.ServeStaticFiles == config.CDN {
			return fmt.Errorf("ServeStaticFiles gothic.CDN is not deliverable on the Binary target: CDN here means the provider's managed CDN serving /public/*, and your own server has none. Bake the files with gothic.EMBEDDED or ship the ./public folder with gothic.DISK")
		}
		if rc.CacheStrategy == config.REDIS && (rc.CacheConfig == nil || rc.CacheConfig.RedisURL == "") {
			return fmt.Errorf("Runtime.CacheStrategy gothic.REDIS on the Binary target needs a home: set CacheConfig.RedisURL to the Redis of your own server (there is no provisioner here)")
		}
	}
	return nil
}

// validateGCP checks the cache and serving matrix of the declared GCP profile.
func validateGCP(dc *cli.DeployConfig, rc cli.RuntimeConfig) error {
	serving := dc.Providers.GCP.Serving

	// REDIS has no wired in-cloud home on GCP: the stack provisions GCP
	// services only, Memorystore is not provisioned by this deploy, and no
	// third-party Redis is accepted. The centralized cache of the cloud is
	// Cloud CDN, on the CDN profile.
	if rc.CacheStrategy == config.REDIS {
		return fmt.Errorf("Runtime.CacheStrategy gothic.REDIS has no wired in-cloud home on GCP: the stack provisions GCP services only and no Redis is provisioned. For centralized caching use Serving gothic.GCPCDNWithLoadBalancer (Cloud CDN at the edge); on the basic profile the cache is per-instance gothic.IN_MEMORY")
	}

	if serving == config.GCPCDNWithLoadBalancer {
		if rc.CacheStrategy != config.CACHE_CONTROL_HEADERS {
			return fmt.Errorf("Serving gothic.GCPCDNWithLoadBalancer caches at the Cloud CDN edge: Runtime.CacheStrategy must stay gothic.CACHE_CONTROL_HEADERS (found %s)", strategyName(rc.CacheStrategy))
		}
		// CDN profile: assets live in the private bucket and stream through the
		// app; serving from the container contradicts it.
		if rc.ServeStaticFiles == config.DISK || rc.ServeStaticFiles == config.EMBEDDED {
			return fmt.Errorf("ServeStaticFiles %s contradicts Serving gothic.GCPCDNWithLoadBalancer: the assets live in the private GCS bucket the app streams, so keep ServeStaticFiles gothic.CDN (the default)", staticFilesName(rc.ServeStaticFiles))
		}
		// Every stage needs a CustomDomain: the managed certificate is issued
		// for a domain, not for a run.app URL.
		names := make([]string, 0, len(dc.Providers.GCP.Stages))
		for name := range dc.Providers.GCP.Stages {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if dc.Providers.GCP.Stages[name].CustomDomain == nil {
				return fmt.Errorf("Serving gothic.GCPCDNWithLoadBalancer requires CustomDomain on every stage: stage %q declares none (the Google-managed certificate needs a domain to issue for)", name)
			}
		}
		return nil
	}

	// Basic profile: the container serves the site itself, and the cache is
	// per-instance memory. Nothing else is deliverable here.
	if rc.CacheStrategy != config.IN_MEMORY {
		return fmt.Errorf("GCP Cloud Run basic serving caches per instance with gothic.IN_MEMORY: there is no CDN and no Redis in front, per-instance memory diverges as instances scale (each new one starts with an empty cache), and a deploy replaces every instance at once. Set Runtime.CacheStrategy: gothic.IN_MEMORY (found %s)", strategyName(rc.CacheStrategy))
	}
	if rc.ServeStaticFiles == config.CDN {
		return fmt.Errorf("ServeStaticFiles gothic.CDN contradicts Serving gothic.GCPCloudRunBasic: there is no CDN in front of the container, so serve the assets with gothic.DISK or bake them with gothic.EMBEDDED")
	}
	return nil
}

// providerTypeName renders a cli.Provider as the Providers key it must name.
func providerTypeName(p cli.Provider) string {
	switch p {
	case cli.GCP:
		return "GCP"
	default:
		return "AWS"
	}
}

// strategyName renders a CacheType the way the config would write it.
func strategyName(t config.CacheType) string {
	switch t {
	case config.IN_MEMORY:
		return "gothic.IN_MEMORY"
	case config.REDIS:
		return "gothic.REDIS"
	case config.LOCAL_FILES:
		return "gothic.LOCAL_FILES"
	default:
		return "gothic.CACHE_CONTROL_HEADERS"
	}
}

// staticFilesName renders a StaticFilesMode the way the config would write it.
func staticFilesName(m config.StaticFilesMode) string {
	switch m {
	case config.DISK:
		return "gothic.DISK"
	case config.EMBEDDED:
		return "gothic.EMBEDDED"
	default:
		return "gothic.CDN"
	}
}
