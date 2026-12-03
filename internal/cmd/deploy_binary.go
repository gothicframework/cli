package cmd

// The Binary deploy target: build the server binary in the user's project and
// print the hosting instructions the config implies. No cloud is touched, no
// state is kept: the binary and the ./public folder are the whole deliverable,
// which is why a delete has nothing to destroy.

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	gothic_cli "github.com/gothicframework/cli/v4/internal/cli"
	gothic_config "github.com/gothicframework/core/config"
)

// deployBinary handles `gothic deploy` / `gothic deploy -a delete` for
// Deploy.Target gothic.Binary. A deploy builds the front-end assets and then
// the server binary itself; a delete prints that there is nothing to tear
// down. The lifecycle hooks still fire around the build.
func deployBinary(command *DeployCommand, config gothic_cli.Config, stage, action string) error {
	if action != "deploy" {
		deployPhase("Nothing to destroy: the Binary target provisions no cloud resources")
		return nil
	}

	deployBanner(action, stage)
	ensureGitignore(".gothicCli/", "gothic_outputs.json")

	// The front-end artifacts are compiled into the server binary, so the
	// same build the cloud targets run applies here.
	if err := buildFrontEndAssets(command, &config); err != nil {
		return err
	}

	gctx, err := runHook(".", "BeforeDeploy", &gothic_config.GothicContext{
		Stage:       stage,
		ProjectName: config.ProjectName,
		Outputs:     map[string]string{},
	})
	if err != nil {
		return err
	}

	deployPhase("Building the server binary")
	binPath, err := buildServerBinary(".")
	if err != nil {
		return err
	}

	gctx.Outputs["binary_path"] = binPath
	gctx.Outputs["serve_static_files"] = staticModeName(config.Runtime.ServeStaticFiles)
	if _, err := runHook(".", "AfterDeploy", gctx); err != nil {
		return err
	}

	printBinaryInstructions(os.Stdout, config.Runtime, binPath)
	return nil
}

// buildServerBinary compiles the project's main package into
// .gothicCli/bin/gothic-server and returns the absolute path. The build
// resolves the user's go.mod pins directly (GOWORK=off), so a stray go.work in
// the environment can never swap the library versions the binary carries.
func buildServerBinary(projectRoot string) (string, error) {
	outPath := filepath.Join(projectRoot, ".gothicCli", "bin", "gothic-server")
	if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
		return "", fmt.Errorf("creating %q: %w", filepath.Dir(outPath), err)
	}

	cmd := exec.Command("go", "build", "-o", outPath, ".")
	cmd.Dir = projectRoot
	cmd.Env = append(os.Environ(), "GOWORK=off")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("building the server binary: %w\n%s", err, stderr.String())
	}
	abs, err := filepath.Abs(outPath)
	if err != nil {
		abs = outPath
	}
	return abs, nil
}

// staticModeName renders a StaticFilesMode as its config identifier.
func staticModeName(m gothic_config.StaticFilesMode) string {
	switch m {
	case gothic_config.DISK:
		return "DISK"
	case gothic_config.EMBEDDED:
		return "EMBEDDED"
	default:
		return "CDN"
	}
}

// printBinaryInstructions writes the hosting instructions the config implies:
// where the binary is, where the /public/* files live, which cache the process
// runs, and how to bind the listener on the user's server.
func printBinaryInstructions(w io.Writer, rc gothic_cli.RuntimeConfig, binPath string) {
	fmt.Fprintf(w, "\n  Binary built: %s (%s/%s)\n", binPath, runtime.GOOS, runtime.GOARCH)

	switch rc.ServeStaticFiles {
	case gothic_config.EMBEDDED:
		fmt.Fprintln(w, "  Assets:  the binary carries /public/* inside (go:embed). Copy this ONE file to your server and run it.")
	default: // gothic_config.DISK (CDN is rejected at config load)
		fmt.Fprintln(w, "  Assets:  copy the binary AND the ./public folder to your server; the binary serves /public/* from ./public next to it.")
	}

	switch rc.CacheStrategy {
	case gothic_config.REDIS:
		// The URL is a credential: never print it.
		fmt.Fprintln(w, "  Cache:   REDIS at the CacheConfig.RedisURL of your own server.")
	case gothic_config.LOCAL_FILES:
		fmt.Fprintln(w, "  Cache:   ./gothic-cache on disk (rename with Runtime.CacheConfig.CacheFilesPath).")
	case gothic_config.CACHE_CONTROL_HEADERS:
		fmt.Fprintln(w, "  Cache:   HTTP headers only (your browser/CDN layer caches responses).")
	default: // gothic_config.IN_MEMORY
		fmt.Fprintln(w, "  Cache:   per-process memory. Bound it with Runtime.CacheConfig.MaxEntries: an unbounded store grows with unique query strings.")
	}

	fmt.Fprintln(w, "  Run:     HTTP_LISTEN_ADDR=:8080 ./gothic-server   (binds :80 when unset)")
}
