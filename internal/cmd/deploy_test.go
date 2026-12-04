package cmd

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gothic_cli "github.com/gothicframework/cli/v4/internal/cli"
	gothic_config "github.com/gothicframework/core/config"
	"github.com/spf13/cobra"
)

func newTestDeployCommand() DeployCommand {
	cli := gothic_cli.NewCli()
	return newDeployCommandCli(&cli)
}

func TestNewDeployCommandCli(t *testing.T) {
	cmd := newTestDeployCommand()
	if cmd.cli == nil {
		t.Fatal("expected cli set")
	}
	if len(cmd.allowedActions) != 2 {
		t.Errorf("expected 2 allowed actions, got %v", cmd.allowedActions)
	}
}

func TestIsValidAction(t *testing.T) {
	cmd := newTestDeployCommand()
	cases := map[string]bool{
		"deploy":  true,
		"delete":  true,
		"destroy": false,
		"":        false,
		"DEPLOY":  false,
	}
	for action, want := range cases {
		if got := cmd.isValidAction(action); got != want {
			t.Errorf("isValidAction(%q) = %v, want %v", action, got, want)
		}
	}
}

// TestDeployCleanupRemovesFiles and TestDeployCleanupTolerantOfMissingFiles
// covered the v2 SAM cleanup() method (since removed).
// Replacement tests live alongside.

func TestDeployRunEInvalidAction(t *testing.T) {
	chdirTemp(t)
	runE := newDeployCommand(gothic_cli.NewCli())
	c := &cobra.Command{}
	c.Flags().StringP("stage", "s", "dev", "")
	c.Flags().StringP("action", "a", "destroy", "")
	if err := runE(c, nil); err == nil {
		t.Fatal("expected error for invalid action")
	}
}

func TestDeployRunEInvalidStage(t *testing.T) {
	chdirTemp(t)
	runE := newDeployCommand(gothic_cli.NewCli())
	c := &cobra.Command{}
	c.Flags().StringP("stage", "s", "bad stage!", "")
	c.Flags().StringP("action", "a", "deploy", "")
	if err := runE(c, nil); err == nil {
		t.Fatal("expected error for invalid stage name")
	}
}

func TestDeployInvalidStageName(t *testing.T) {
	chdirTemp(t)
	cmd := newTestDeployCommand()
	if err := cmd.Deploy("bad stage!", "deploy"); err == nil {
		t.Fatal("expected error for invalid stage name")
	}
}

// TestDeploySetupSucceeds, TestDeploySetupFailsWithoutDeployConfig,
// TestDeploySetupCustomDomainRequiresFields covered the v2 setup() method
// (since removed). Replacement tests live alongside.

func TestDeployRunsFrontEndBuildBeforeAnyAwsCall(t *testing.T) {
	bin := writeFakeTailwind(t, true)
	chdirTemp(t)
	scaffoldSrc(t)
	writeConfig(t, `{
		"projectName":"demo","goModuleName":"demo","tailwindBinary":"`+bin+`",
		"deploy":{"region":"us-east-1","profile":"default","stages":{"dev":{}}}
	}`)

	// Exercises the bulk of Deploy() without ever reaching AWS: Templ.Render,
	// FileBasedRouter.Render, Tailwind.Build (fake) and the WASM scan all run,
	// then the container-image stage fails because the scaffold is not a
	// buildable image context. cleanup() also runs via the deferred call.
	cmd := newTestDeployCommand()
	err := cmd.Deploy("dev", "deploy")
	if err == nil {
		t.Fatal("expected Deploy to fail before reaching AWS")
	}

	// The routes codegen writes this file, so its presence proves Deploy got
	// through the templ and routes stages rather than bailing at config.
	if _, statErr := os.Stat(filepath.Join("src", "routes", "routes_gen.go")); statErr != nil {
		t.Fatalf("routes codegen did not run before the failure: %v (deploy error: %v)", statErr, err)
	}

	// The scan finds no ClientSideState pages in an empty scaffold and returns
	// cleanly. It reports load errors only for the packages it was asked to
	// scan, not for unresolved dependencies, so a scaffold whose module graph
	// is incomplete no longer stops the deploy here. Deploy() is the only
	// caller that wraps a scan failure with this prefix.
	if strings.Contains(err.Error(), "wasm: scan pages") {
		t.Fatalf("expected the wasm scan to succeed on an empty scaffold, got: %v", err)
	}
}

// TestDeployRejectsUndeclaredStage locks in that deploying a stage absent from
// gothic.config.go (Deploy.Providers.AWS.Stages) is refused before any build/AWS work — the
// guard that catches typos like "de" for "dev". The error must name the offending
// stage and list the declared ones.
func TestDeployRejectsUndeclaredStage(t *testing.T) {
	chdirTemp(t)
	writeConfig(t, `{
		"projectName":"demo","goModuleName":"demo",
		"deploy":{"region":"us-east-1","profile":"default","stages":{"dev":{}}}
	}`)

	cmd := newTestDeployCommand()
	err := cmd.Deploy("de", "deploy") // "de" is not declared; "dev" is
	if err == nil {
		t.Fatal("expected Deploy to reject an undeclared stage")
	}
	if !strings.Contains(err.Error(), `"de"`) || !strings.Contains(err.Error(), "dev") {
		t.Fatalf("error should name the bad stage and list declared ones, got: %v", err)
	}
}

// TestDeploySetupFailsWithBadStageBucketName exercises the bucket-name
// validation path that Deploy() runs at line `originBucketName := ...`.
//
// The bucket name is built as projectName + "-" + stage + "-" + appID. An
// uppercase project name produces an invalid S3 bucket name. In Deploy() this
// validation sits after the wasm/SAM build stages, which require real external
// tooling and so cannot be reached in a unit test. We therefore drive the same
// ValidateBucketName call with an identically-constructed name and assert the
// error is bucket-name-specific.
func TestDeploySetupFailsWithBadStageBucketName(t *testing.T) {
	const projectName = "Demo" // uppercase -> invalid S3 bucket name
	const stage = "dev"
	const appID = "abc123"

	originBucketName := projectName + "-" + stage + "-" + appID
	err := gothic_cli.ValidateBucketName(originBucketName)
	if err == nil {
		t.Fatalf("expected bucket-name validation to fail for %q", originBucketName)
	}
	if !strings.Contains(err.Error(), "bucket name") {
		t.Fatalf("expected a bucket-name-specific error, got: %v", err)
	}
}

func TestDeployFailsWhenNoConfig(t *testing.T) {
	chdirTemp(t) // empty dir: no gothic.config.go, no gothic-config.json
	cmd := newTestDeployCommand()
	err := cmd.Deploy("dev", "deploy")
	if err == nil {
		t.Fatal("expected error when no config file is present")
	}
	if !strings.Contains(err.Error(), "config") {
		t.Errorf("error = %q, want it to reference the missing config", err.Error())
	}
}

// withStdin replaces os.Stdin with a pipe carrying input for the duration of fn,
// then restores it. Captures stdout produced during fn and returns it.
func withStdinCapture(t *testing.T, input string, fn func()) string {
	t.Helper()
	// stdin pipe
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe stdin: %v", err)
	}
	// stdout pipe
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe stdout: %v", err)
	}
	origIn, origOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = inR, outW
	defer func() { os.Stdin, os.Stdout = origIn, origOut }()

	go func() {
		_, _ = inW.WriteString(input)
		_ = inW.Close()
	}()

	fn()

	_ = outW.Close()
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, outR)
	return buf.String()
}

func newDeleteTestConfig() gothic_cli.Config {
	return gothic_cli.Config{
		ProjectName: "demo",
		GoModName:   "example.com/demo",
		Deploy: &gothic_cli.DeployConfig{Target: gothic_cli.AWS, Providers: gothic_cli.Providers{AWS: gothic_cli.AWSProvider{
			Region:  "us-east-1",
			Profile: "default",
		}}},
	}
}

func TestPromptDeleteRemoteStateSkipsOnN(t *testing.T) {
	cli := gothic_cli.NewCli()
	cfg := newDeleteTestConfig()
	out := withStdinCapture(t, "N\n", func() {
		promptDeleteRemoteState(context.Background(), &cli, cfg, "dev", "sfx", nil)
	})
	if !strings.Contains(out, "Skipped") {
		t.Errorf("expected skip message, got: %q", out)
	}
	if !strings.Contains(out, "remote state preserved") {
		t.Errorf("expected preservation message, got: %q", out)
	}
}

func TestPromptDeleteRemoteStateSkipsOnEmpty(t *testing.T) {
	cli := gothic_cli.NewCli()
	cfg := newDeleteTestConfig()
	out := withStdinCapture(t, "\n", func() {
		promptDeleteRemoteState(context.Background(), &cli, cfg, "dev", "sfx", nil)
	})
	if !strings.Contains(out, "Skipped") {
		t.Errorf("default (empty) answer should skip deletion, got: %q", out)
	}
}

func TestPromptDeleteRemoteStatePromptMentionsResources(t *testing.T) {
	cli := gothic_cli.NewCli()
	cfg := newDeleteTestConfig()
	out := withStdinCapture(t, "N\n", func() {
		promptDeleteRemoteState(context.Background(), &cli, cfg, "dev", "sfx", nil)
	})
	// The prompt must name the exact state bucket + lock table so the user knows
	// what is at risk before answering.
	if !strings.Contains(out, "demo-state-sfx") {
		t.Errorf("prompt should name the state bucket, got: %q", out)
	}
	if !strings.Contains(out, "demo-lock-sfx") {
		t.Errorf("prompt should name the lock table, got: %q", out)
	}
}

func newDeleteTestConfigGCP() gothic_cli.Config {
	return gothic_cli.Config{
		ProjectName: "demo",
		GoModName:   "example.com/demo",
		Deploy: &gothic_cli.DeployConfig{Target: gothic_cli.GCP, Providers: gothic_cli.Providers{GCP: gothic_cli.GCPProvider{
			Project: "my-project-id",
			Region:  "southamerica-east1",
		}}},
	}
}

// TestPromptDeleteRemoteStateGCPOmitsLockTable: the GCS backend has no DynamoDB
// lock table, so the GCP prompt names the state bucket only (and the GAR repo it
// also removes), never an AWS lock table.
func TestPromptDeleteRemoteStateGCPOmitsLockTable(t *testing.T) {
	orig := gcpStateCheck
	gcpStateCheck = func(context.Context, string, string, string, string) ([]string, error) { return nil, nil }
	t.Cleanup(func() { gcpStateCheck = orig })

	cli := gothic_cli.NewCli()
	cfg := newDeleteTestConfigGCP()
	out := withStdinCapture(t, "N\n", func() {
		promptDeleteRemoteState(context.Background(), &cli, cfg, "dev", "sfx", nil)
	})
	if !strings.Contains(out, "demo-state-sfx") {
		t.Errorf("prompt should name the state bucket, got: %q", out)
	}
	if strings.Contains(out, "lock table") {
		t.Errorf("GCP prompt must not mention a lock table, got: %q", out)
	}
	if !strings.Contains(out, "GAR repository") {
		t.Errorf("GCP prompt should name the GAR repository it also removes, got: %q", out)
	}
}

// TestEnsureGitignoreCreatesFile: with no .gitignore present, ensureGitignore
// creates one containing exactly the requested entries.
func TestEnsureGitignoreCreatesFile(t *testing.T) {
	chdirTemp(t)
	ensureGitignore(".gothicCli/", "gothic_outputs.json")
	b, err := os.ReadFile(".gitignore")
	if err != nil {
		t.Fatalf("expected .gitignore to be created: %v", err)
	}
	content := string(b)
	for _, want := range []string{".gothicCli/", "gothic_outputs.json"} {
		if !strings.Contains(content, want) {
			t.Errorf(".gitignore missing %q; got:\n%s", want, content)
		}
	}
}

// TestEnsureGitignoreAppendsMissingOnly: an existing .gitignore keeps its lines,
// gains only the entries it lacks, and is not duplicated on a second call. Also
// verifies a file without a trailing newline gets one before the appended lines.
func TestEnsureGitignoreAppendsMissingOnly(t *testing.T) {
	chdirTemp(t)
	// Pre-existing file: already ignores .gothicCli/ but NOT gothic_outputs.json,
	// and deliberately has no trailing newline.
	if err := os.WriteFile(".gitignore", []byte(".env\n.gothicCli/"), 0644); err != nil {
		t.Fatalf("seed .gitignore: %v", err)
	}

	ensureGitignore(".gothicCli/", "gothic_outputs.json")

	b, _ := os.ReadFile(".gitignore")
	content := string(b)
	if strings.Count(content, ".gothicCli/") != 1 {
		t.Errorf(".gothicCli/ should not be duplicated; got:\n%s", content)
	}
	if !strings.Contains(content, "\ngothic_outputs.json") {
		t.Errorf("gothic_outputs.json should be appended on its own line; got:\n%s", content)
	}
	if !strings.Contains(content, ".env") {
		t.Errorf("existing entries must be preserved; got:\n%s", content)
	}

	// Idempotent: a second call adds nothing.
	before := content
	ensureGitignore(".gothicCli/", "gothic_outputs.json")
	b2, _ := os.ReadFile(".gitignore")
	if string(b2) != before {
		t.Errorf("ensureGitignore not idempotent:\nbefore:\n%s\nafter:\n%s", before, string(b2))
	}
}

// TestDeploySetupCustomDomainNonUsEast1RequiresArn covered the v2 setup()
// method (since removed). Replacement test lives alongside.

// TestDeploy_EmbeddedWarns locks in that an AWS deploy warns when the config uses
// the EMBEDDED static-files mode (which only bloats the Lambda on AWS) and stays
// silent otherwise. The message is a pure helper so it is asserted directly,
// without driving the full Deploy() path (which needs real AWS tooling).
func TestDeploy_EmbeddedWarns(t *testing.T) {
	embedded := &gothic_cli.Config{
		Runtime: gothic_cli.RuntimeConfig{ServeStaticFiles: gothic_config.EMBEDDED},
	}
	warn := embeddedOnAWSWarning(embedded)
	if warn == "" {
		t.Fatal("expected a warning for EMBEDDED on AWS, got none")
	}
	if !strings.Contains(warn, "EMBEDDED") || !strings.Contains(warn, "CDN") {
		t.Errorf("warning should name EMBEDDED and suggest CDN, got: %q", warn)
	}

	hotReload := &gothic_cli.Config{
		Runtime: gothic_cli.RuntimeConfig{ServeStaticFiles: gothic_config.CDN},
	}
	if w := embeddedOnAWSWarning(hotReload); w != "" {
		t.Errorf("expected no warning for CDN, got: %q", w)
	}
}
