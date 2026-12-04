/*
Copyright © 2025 NAME HERE <EMAIL ADDRESS>
*/
package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/gothicframework/cli/v4/internal/astconfig"
	gothic_cli "github.com/gothicframework/cli/v4/internal/cli"
	"github.com/gothicframework/cli/v4/internal/deploy"
	gothic_config "github.com/gothicframework/core/config"

	"github.com/spf13/cobra"
)

// deployCmd represents the deploy command
var deployCmd = &cobra.Command{
	Use:   "deploy",
	Short: "Deploy or remove the application on AWS using OpenTofu.",
	Long: `This command builds and deploys (or removes) the application using OpenTofu.

During deployment, it performs the following steps:
  - Converts template files into Go source files and builds Tailwind + WASM assets
  - Builds an optimized Docker image tailored for AWS Lambda environments
  - Publishes the image to AWS ECR and uses it as the Lambda runtime
  - Bootstraps the OpenTofu remote state backend (S3 + DynamoDB) on first run
  - Applies the OpenTofu stack (Lambda, S3, CloudFront)
  - Syncs the public/ assets to S3 and invalidates the CloudFront cache

This process ensures your application is efficiently built and deployed to AWS.`,
	RunE: newDeployCommand(gothic_cli.NewCli()),
}

func init() {
	rootCmd.AddCommand(deployCmd)
	deployCmd.Flags().StringP("stage", "s", "dev", "Define AWS stage to deploy or delete")
	deployCmd.Flags().StringP("action", "a", "deploy", "Action to be taken, to deploy or delete the api")
}

type DeployCommand struct {
	cli            *gothic_cli.GothicCli
	allowedActions []string
}

func newDeployCommandCli(cli *gothic_cli.GothicCli) DeployCommand {
	return DeployCommand{
		cli:            cli,
		allowedActions: []string{"delete", "deploy"},
	}
}

func newDeployCommand(cli gothic_cli.GothicCli) RunEFunc {
	return func(cmd *cobra.Command, args []string) error {
		command := newDeployCommandCli(&cli)
		stageFlag, err := cmd.Flags().GetString("stage")
		if err != nil {
			return err
		}
		action, err := cmd.Flags().GetString("action")
		if err != nil {
			return err
		}
		if !command.isValidAction(action) {
			return fmt.Errorf("error: invalid action \"%s\". Allowed values: %v", action, command.allowedActions)
		}

		return command.Deploy(stageFlag, action)
	}
}

func (command *DeployCommand) Deploy(stage string, action string) error {
	if err := gothic_cli.ValidateStageName(stage); err != nil {
		return err
	}

	config, err := command.cli.GetConfig()
	if err != nil {
		return err
	}
	if config.Deploy == nil {
		return fmt.Errorf("Deploy configuration missing in gothic.config.go")
	}

	// The Binary target builds a self-hosting binary instead of touching a
	// cloud: same front-end build, then the binary + hosting instructions.
	if config.Deploy.Target == gothic_cli.Binary {
		return deployBinary(command, config, stage, action)
	}

	// A stage must be declared in gothic.config.go under the selected provider
	// (Deploy.Providers.AWS.Stages or Deploy.Providers.GCP.Stages). Deploying an
	// undeclared stage is almost always a typo (e.g. "de" instead of "dev") that
	// would silently stand up an entire parallel set of cloud resources under the
	// wrong name. Block it. Delete stays permissive so an orphaned or renamed
	// stage can still be torn down.
	stagePath, stageNames, declared := declaredStages(config.Deploy)
	if !declared[stage] {
		if action == "deploy" {
			return fmt.Errorf("%q is not a stage declared in gothic.config.go (%s).%s", stage, stagePath, declaredStagesHint(stagePath, stageNames))
		}
		fmt.Println(paint(clrYellow, fmt.Sprintf("⚠ stage %q is not declared in gothic.config.go — proceeding with teardown anyway.", stage)))
	}

	deployBanner(action, stage)

	// Guard existing/migrated projects. The scaffold's .gitignore already excludes
	// these, but a project created before that entry existed (or migrated from v2)
	// would otherwise commit .gothicCli/ — which holds the OpenTofu provider
	// binaries under tofu/<stage>/.terraform (hundreds of MB, over GitHub's 100 MB
	// limit) — and gothic_outputs.json (deploy outputs that may carry sensitive
	// values). Append any missing entry idempotently before we generate them.
	ensureGitignore(".gothicCli/", "gothic_outputs.json")

	// Front-end artifacts are compiled into the server binary and uploaded to S3,
	// so they matter only for a deploy — a teardown needs none of them. Build them
	// first (and only here) so a local build failure aborts before we touch AWS.
	if action == "deploy" {
		if err := buildFrontEndAssets(command, &config); err != nil {
			return err
		}
	}

	suffix := tofu.ResourceSuffix(config.GoModName, config.ProjectName)
	bucketName := config.ProjectName + "-" + stage + "-" + suffix
	if err := gothic_cli.ValidateBucketName(bucketName); err != nil {
		return err
	}

	ctx := context.Background()
	engine := command.cli.Engine
	cdn := command.cli.CDN
	if engine == nil || cdn == nil {
		return errors.New("deployment engine not initialized (config failed to load)")
	}

	if err := engine.Prepare(ctx, stage); err != nil {
		return err
	}

	switch action {
	case "deploy":
		// Build the lifecycle-hook context from the resolved config + stage.
		gctx := &gothic_config.GothicContext{
			Stage:       stage,
			ProjectName: config.ProjectName,
			Suffix:      suffix,
			Region:      deployRegion(config.Deploy),
			Outputs:     map[string]string{},
		}
		gctx.Env = stageEnv(config.Deploy, stage)
		// BeforeDeploy fires after Prepare but before any image build / apply so a
		// failing hook aborts the deploy without touching ECR or tofu state.
		if gctx, err = runHook(".", "BeforeDeploy", gctx); err != nil {
			return err
		}

		// Build + push the Lambda image — only a deploy needs one; a delete never
		// touches Docker or ECR. The repo name is owned by the engine (computed in
		// Prepare, namespaced per stage), so it is not passed here.
		tag := fmt.Sprintf("%d", time.Now().Unix())
		deployPhase("Building & pushing container image")
		if _, err := engine.Build(ctx, tag); err != nil {
			return err
		}

		// Apply FIRST: the asset S3 bucket (+ Lambda + CloudFront) is created by
		// tofu, so assets can only be uploaded after the bucket exists.
		deployPhase("Provisioning infrastructure")
		outputs, err := engine.Deploy(ctx)
		if err != nil {
			return err
		}
		// The managed certificate of the serving profile is provisioned
		// asynchronously by Google (the LB certificate on the CDN profile,
		// the domain mapping's certificate on Basic with a domain): hold the
		// deploy until the site URL actually answers over HTTPS, so "Deploy
		// complete" means the same thing it means on AWS (where the
		// CloudFront distribution is gated on the ACM validation inside the
		// tofu graph). Basic without a domain has nothing to wait for (the
		// engine no-ops).
		if config.Deploy.Target == gothic_cli.GCP {
			if gcpEngine, ok := engine.(*tofu.GcpEngine); ok {
				deployPhase("Waiting for the domain's HTTPS to serve")
				live, _, err := gcpEngine.WaitServing(ctx, outputs, func(elapsed time.Duration, cert string) {
					fmt.Println(paint(clrYellow, fmt.Sprintf("  still waiting (%.0f s elapsed, certificate status: %s)", elapsed.Seconds(), cert)))
				})
				if err != nil {
					return err
				}
				if !live {
					fmt.Println(paint(clrYellow, "⚠ could not verify that the site is serving (the certificate status stayed unreadable) — the resources are all created and the site URL opens once Google's issuance finishes."))
				}
			}
		}
		if basicGCP := config.Deploy.Target == gothic_cli.GCP && config.Deploy.Providers.GCP.Serving == gothic_config.GCPCloudRunBasic; basicGCP {
			// The basic profile has no asset bucket: the assets ride inside the
			// container image (baked with the binary on EMBEDDED, copied next to
			// it on DISK), so there is nothing to upload.
			deployPhase("Assets are baked into the container image (GCPCloudRunBasic: no asset bucket)")
		} else {
			deployPhase("Uploading static assets to the asset bucket")
			if err := cdn.SyncAssets(ctx, bucketName, "public/"); err != nil {
				return fmt.Errorf("error uploading assets to the asset bucket: %w", err)
			}
			if distID := outputs["cloudfront_distribution_id"]; distID != "" {
				if err := cdn.InvalidateCache(ctx, distID); err != nil {
					return fmt.Errorf("error invalidating CloudFront cache: %w", err)
				}
			}
			if urlMap := outputs["cdn_url_map_name"]; urlMap != "" {
				deployPhase("Invalidating the Cloud CDN edge (/*)")
				if err := cdn.InvalidateCache(ctx, urlMap); err != nil {
					return fmt.Errorf("error invalidating the Cloud CDN cache: %w", err)
				}
			}
		}
		// AfterDeploy receives the stack outputs (CloudFront ID, S3 ARN, etc.).
		gctx.Outputs = outputs
		if _, err := runHook(".", "AfterDeploy", gctx); err != nil {
			return err
		}
		printDeploySummary(stage, outputs)
		if config.Deploy.Target == gothic_cli.GCP && config.Deploy.Providers.GCP.Serving == gothic_config.GCPCloudRunBasic {
			fmt.Println(paint(clrYellow, "ℹ GCPCloudRunBasic caches per instance: every instance Cloud Run scales up starts with an empty cache, and a deploy replaces all instances at once. Set Runtime.CacheConfig.MaxEntries to bound the per-instance memory (an unbounded store grows with unique query strings)."))
		}
		if config.Deploy.Target == gothic_cli.GCP && config.Deploy.Providers.GCP.Serving == gothic_config.GCPCDNWithLoadBalancer {
			fmt.Println(paint(clrYellow, "ℹ GCPCDNWithLoadBalancer carries a fixed cost: about US$ 18.25/month for the forwarding rule plus US$ 0.008 per GiB of cache-fill processing, for as long as the stack exists. Tear it down with gothic deploy -a delete when you are done testing."))
		}
	case "delete":
		if config.Deploy.Target == gothic_cli.GCP && config.Deploy.Providers.GCP.Serving == gothic_config.GCPCloudRunBasic {
			deployPhase("No asset bucket exists on GCPCloudRunBasic: assets ride inside the image")
		} else {
			deployPhase("Removing static assets from the asset bucket")
			if err := cdn.RemoveAssets(ctx, bucketName); err != nil {
				return err
			}
		}
		deployPhase("Destroying infrastructure")
		if err := engine.Destroy(ctx); err != nil {
			return err
		}
		promptDeleteRemoteState(ctx, command.cli, config, stage, suffix, engine)
		printDeleteSummary(stage, deleteProviderLabel(config.Deploy.Target))
	}
	return nil
}

// ensureGitignore appends any of the given entries that are not already present
// to the project's .gitignore, creating the file if it does not exist. It is
// idempotent and best-effort: a missing or unwritable .gitignore is never fatal
// to a deploy (the entries are a safety net, not a hard requirement), so all
// errors are swallowed. A `git`-tracked entry that already exists is left as-is.
func ensureGitignore(entries ...string) {
	const path = ".gitignore"

	existing := map[string]bool{}
	content, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return // unreadable for a reason other than absence — don't touch it
	}
	for _, line := range strings.Split(string(content), "\n") {
		existing[strings.TrimSpace(line)] = true
	}

	var missing []string
	for _, e := range entries {
		if !existing[e] {
			missing = append(missing, e)
		}
	}
	if len(missing) == 0 {
		return
	}

	// Open for append (create if absent). Ensure the additions start on their own
	// line even when the file lacks a trailing newline.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return
	}
	defer f.Close()

	var b strings.Builder
	if len(content) > 0 && !strings.HasSuffix(string(content), "\n") {
		b.WriteString("\n")
	}
	for _, e := range missing {
		b.WriteString(e)
		b.WriteString("\n")
	}
	if _, err := f.WriteString(b.String()); err == nil {
		fmt.Println(paint(clrDim, "  added "+strings.Join(missing, ", ")+" to .gitignore"))
	}
}

// declaredStages collects the selected provider's declared stage names and the
// config path they are declared under, so the deploy guard speaks in the
// provider's own terms (AWS Stages vs GCP Stages).
func declaredStages(dc *gothic_cli.DeployConfig) (stagePath string, names []string, declared map[string]bool) {
	declared = map[string]bool{}
	switch dc.Target {
	case gothic_cli.GCP:
		stagePath = "Deploy.Providers.GCP.Stages"
		for s := range dc.Providers.GCP.Stages {
			declared[s] = true
			names = append(names, s)
		}
	default:
		stagePath = "Deploy.Providers.AWS.Stages"
		for s := range dc.Providers.AWS.Stages {
			declared[s] = true
			names = append(names, s)
		}
	}
	return stagePath, names, declared
}

// declaredStagesHint renders the " Declared stages: a, b, c." suffix (or a hint
// to add one when none exist) appended to the invalid-stage error message.
func declaredStagesHint(stagePath string, names []string) string {
	if len(names) == 0 {
		return fmt.Sprintf(" No stages are declared: add one under %s first.", stagePath)
	}
	sort.Strings(names)
	return " Declared stages: " + strings.Join(names, ", ") + "."
}

// deployRegion returns the selected provider's region for the lifecycle-hook
// context: AWS keeps it on Providers.AWS, GCP on Providers.GCP.
func deployRegion(dc *gothic_cli.DeployConfig) string {
	if dc.Target == gothic_cli.GCP {
		return dc.Providers.GCP.Region
	}
	return dc.Providers.AWS.Region
}

// stageEnv returns the selected provider's ENV map for the stage (nil when the
// stage is undeclared).
func stageEnv(dc *gothic_cli.DeployConfig, stage string) map[string]gothic_config.EnvValue {
	if dc.Target == gothic_cli.GCP {
		if s, ok := dc.Providers.GCP.Stages[stage]; ok {
			return s.ENV
		}
		return nil
	}
	if s, ok := dc.Providers.AWS.Stages[stage]; ok {
		return s.ENV
	}
	return nil
}

// runHook runs a lifecycle hook (e.g. "BeforeDeploy", "AfterDeploy") if it is
// declared in gothic.config.go. When the hook is absent it returns the context
// unchanged with no error and spawns no orchestrator subprocess.
func runHook(projectRoot, hookName string, gctx *gothic_config.GothicContext) (*gothic_config.GothicContext, error) {
	has, err := astconfig.HasHook(projectRoot, hookName)
	if err != nil {
		return gctx, err
	}
	if !has {
		return gctx, nil
	}
	return astconfig.GenerateOrchestrator(projectRoot, hookName, gctx)
}

// promptDeleteRemoteState asks the user whether to delete the OpenTofu remote
// state backend. Because the state backend is shared across deploys, it is
// preserved by default; deletion only happens on an explicit "y". The backend
// is cloud-specific: AWS keeps the S3 state bucket plus a DynamoDB lock table,
// while GCP keeps a GCS bucket (whose backend locks objects itself, so there is
// no lock table to name or delete).
func promptDeleteRemoteState(ctx context.Context, cli *gothic_cli.GothicCli, config gothic_cli.Config, stage, suffix string, engine gothic_cli.DeploymentEngine) {
	stateBucket := config.ProjectName + "-state-" + suffix

	if config.Deploy.Target == gothic_cli.GCP {
		promptDeleteGCPRemoteState(ctx, config, stage, stateBucket, engine)
		return
	}

	lockTable := config.ProjectName + "-lock-" + suffix

	// The state bucket + lock table are shared across ALL stages of this project
	// (named by suffix, not stage). If any OTHER stage still keeps its state here,
	// deleting the backend would orphan that stage's resources — so refuse outright
	// rather than even offering it. On a check error, preserve state (the safe
	// default); the user can always delete the backend manually.
	others, err := tofu.OtherStageStates(ctx, config.Deploy.Providers.AWS.Region, config.Deploy.Providers.AWS.Profile, stateBucket, config.ProjectName, stage)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Remote state preserved — could not verify other stages: %v\n", err)
		return
	}
	if len(others) > 0 {
		fmt.Println(paint(clrYellow, fmt.Sprintf("Remote state preserved — the state bucket is shared and still in use by stage(s): %s.", strings.Join(others, ", "))))
		return
	}

	fmt.Printf("Delete remote state (bucket %q, lock table %q)? This cannot be undone. [y/N] ", stateBucket, lockTable)
	reader := bufio.NewReader(os.Stdin)
	line, _ := reader.ReadString('\n')
	answer := strings.ToLower(strings.TrimSpace(line))

	if !strings.HasPrefix(answer, "y") {
		fmt.Println("Skipped — remote state preserved.")
		return
	}

	if err := tofu.DeleteRemoteState(ctx, config.Deploy.Providers.AWS.Region, config.Deploy.Providers.AWS.Profile, stateBucket, lockTable); err != nil {
		fmt.Fprintf(os.Stderr, "error deleting remote state: %v\n", err)
		return
	}
	fmt.Println("Remote state deleted.")
}

// promptDeleteGCPRemoteState offers the GCP teardown leftovers for deletion: the
// GCS state bucket and the stage's GAR repository (where the pushed image lives).
// Like the AWS path, it refuses when another stage still keeps state in the
// shared bucket, and preserves everything unless the user answers "y".
func promptDeleteGCPRemoteState(ctx context.Context, config gothic_cli.Config, stage, stateBucket string, engine gothic_cli.DeploymentEngine) {
	others, err := gcpStateCheck(ctx, config.Deploy.Providers.GCP.Project, stateBucket, config.ProjectName, stage)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Remote state preserved — could not verify other stages: %v\n", err)
		return
	}
	if len(others) > 0 {
		fmt.Println(paint(clrYellow, fmt.Sprintf("Remote state preserved — the state bucket is shared and still in use by stage(s): %s.", strings.Join(others, ", "))))
		return
	}

	fmt.Printf("Delete remote state (bucket %q) and the stage's GAR repository? This cannot be undone. [y/N] ", stateBucket)
	reader := bufio.NewReader(os.Stdin)
	line, _ := reader.ReadString('\n')
	answer := strings.ToLower(strings.TrimSpace(line))

	if !strings.HasPrefix(answer, "y") {
		fmt.Println("Skipped — remote state preserved.")
		return
	}

	gcpEngine, ok := engine.(*tofu.GcpEngine)
	if !ok {
		fmt.Fprintln(os.Stderr, "error deleting remote state: the GCP engine is unavailable")
		return
	}
	if err := gcpEngine.DeleteRemoteState(ctx, config.Deploy.Providers.GCP.Region, stateBucket); err != nil {
		fmt.Fprintf(os.Stderr, "error deleting remote state: %v\n", err)
		return
	}
	fmt.Println("Remote state deleted.")
}

// gcpStateCheck lists the other stages sharing the GCS state bucket. A variable
// so command tests can stub the gcloud call and stay hermetic.
var gcpStateCheck = tofu.OtherStageStatesGCP

// deleteProviderLabel names the cloud whose resources the teardown cleaned, so
// the summary line never claims the wrong provider. Binary never reaches the
// cloud deploy path; AWS is the zero-value default.
func deleteProviderLabel(target gothic_cli.Provider) string {
	if target == gothic_cli.GCP {
		return "GCP"
	}
	return "AWS"
}

func (command *DeployCommand) isValidAction(c string) bool {
	for _, a := range command.allowedActions {
		if a == c {
			return true
		}
	}
	return false
}
