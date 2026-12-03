package cli

import (
	"fmt"
	"regexp"

	config "github.com/gothicframework/core/config"
)

var validS3BucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.\-]{1,61}[a-z0-9]$`)
var validStageName = regexp.MustCompile(`^[a-zA-Z0-9]+$`)

func ValidateBucketName(name string) error {
	if !validS3BucketName.MatchString(name) {
		return fmt.Errorf("invalid S3 bucket name %q: must be 3-63 characters, lowercase alphanumeric, dots, or hyphens", name)
	}
	return nil
}

func ValidateStageName(name string) error {
	if !validStageName.MatchString(name) {
		return fmt.Errorf("invalid stage name %q: must be alphanumeric only", name)
	}
	return nil
}

type Config struct {
	ProjectName       string `json:"projectName"`
	GoModName         string `json:"goModuleName"`
	TofuBinaryPath    string `json:"tofuBinaryPath,omitempty"`
	DockerfilePath    string `json:"dockerfilePath,omitempty"`
	TailwindBinary    string `json:"tailwindBinary,omitempty"`
	WasmBinary        string `json:"wasmBinary,omitempty"`
	WasmTinyGoVersion string `json:"wasmTinyGoVersion,omitempty"`
	OptimizeImages    struct {
		LowResolutionRate int `json:"lowResolutionRate"`
		Quality           int `json:"quality"`
	} `json:"optimizeImages"`
	Runtime RuntimeConfig `json:"runtime"`
	Deploy  *DeployConfig `json:"deploy"`

	// FrameworkModules records the go.mod requires of the published framework
	// libraries (anything under github.com/gothicframework/ — core,
	// components, middlewares). The WRITTEN pin in the project's go.mod is the
	// version truth: under a multi-repo workspace harness, replace =>
	// ../sibling directives make `go list -m` report local checkouts and mask
	// the real pins, while mf.Require always states the intended version.
	// Entries are sorted by module path; empty when go.mod requires none of
	// the framework libraries (e.g. a go.mod created before `gothic init` pins
	// anything, or mid-migration projects).
	FrameworkModules []FrameworkModule `json:"frameworkModules,omitempty"`
}

// RuntimeConfig mirrors the subset of config.RuntimeConfig the CLI needs to make
// build- and deploy-time decisions: ServeStaticFiles drives whether a root
// gothic_embed.go is generated to bake ./public into the server binary
// (config.EMBEDDED), and the cache strategy/config drive the deploy-time cache
// validation (a production cloud only accepts a centralized cache strategy).
// The zero value matches the documented defaults (config.CDN +
// config.CACHE_CONTROL_HEADERS) when a project omits the Runtime block.
type RuntimeConfig struct {
	ServeStaticFiles config.StaticFilesMode `json:"serveStaticFiles"`
	CacheStrategy    config.CacheType       `json:"cacheStrategy"`
	CacheConfig      *config.CacheConfig    `json:"cacheConfig,omitempty"`
}

// Provider mirrors config.Provider: the internal enum the AST parser produces to
// select a deploy target cloud. AWS is the zero value; GCP is the second value;
// Binary is the third (the self-hosting target, no cloud engine).
type Provider int

const (
	AWS Provider = iota
	GCP
	Binary
)

// DeployConfig mirrors config.DeployConfig: the active target cloud plus the
// per-provider settings. Target names which Providers block a deploy reads.
type DeployConfig struct {
	Target    Provider  `json:"target"`
	Providers Providers `json:"providers"`

	// DeclaredBlocks records which Providers blocks the config file literally
	// declared (e.g. "GCP", "AWS"), as parse metadata for validation: a Target
	// pointing at a cloud with no declared block is a config error, and the
	// zero value of an undeclared struct is indistinguishable from a declared
	// empty one without this record.
	DeclaredBlocks map[string]bool `json:"-"`
}

// Providers mirrors config.Providers.
type Providers struct {
	AWS AWSProvider `json:"aws"`
	GCP GCPProvider `json:"gcp"`
}

// AWSProvider mirrors config.AWSProvider: the AWS-specific deploy settings.
// CDN reuses the user-facing config.CDNConfig type directly (like the per-stage
// *config.EnvValue fields) so the CloudFront distribution knobs have a single
// source of truth; the parser fills it and tfgen consumes it.
type AWSProvider struct {
	ServerMemory  int                     `json:"serverMemory"`
	ServerTimeout int                     `json:"serverTimeout"`
	Region        string                  `json:"region"`
	Profile       string                  `json:"profile"`
	Stages        map[string]EnvVariables `json:"stages"`
	CDN           config.CDNConfig        `json:"cdn"`
}
type EnvVariables struct {
	BucketName     string
	LambdaName     string
	HostedZoneId   *config.EnvValue           `json:"hostedZoneId"`
	CustomDomain   *config.EnvValue           `json:"customDomain"`
	CertificateArn *config.EnvValue           `json:"certificateArn"`
	WafArn         *config.EnvValue           `json:"wafArn"`
	ENV            map[string]config.EnvValue `json:"env,omitempty"`
}

// GCPProvider mirrors config.GCPProvider: the GCP-specific deploy settings.
// Serving reuses the user-facing config.GCPServing type directly (like the
// per-stage *config.EnvValue fields) so the serving profile has a single
// source of truth; the parser fills it and tfgen consumes it.
type GCPProvider struct {
	Project       string            `json:"project"`
	Region        string            `json:"region"`
	DNSZone       string            `json:"dnsZone"`
	Serving       config.GCPServing `json:"serving"`
	ServerMemory  int               `json:"serverMemory"`
	ServerCPUs    int               `json:"serverCPUs"`
	ServerTimeout int               `json:"serverTimeout"`
	Stages        map[string]GCPStageEnv `json:"stages"`
	Provider string `json:"provider"` // "gcloud": the CLI binary the user has installed
}

// GCPStageEnv mirrors the GCP stage config with ENV variables and custom domain.
type GCPStageEnv struct {
	CustomDomain *config.EnvValue `json:"customDomain,omitempty"`
	ENV          map[string]config.EnvValue `json:"env,omitempty"`
}
