package cmd

// The front-end build both deploy targets share: cloud targets compile these
// artifacts into the container image, and the Binary target compiles them into
// the server binary. A local build failure aborts the deploy before any cloud
// call is made.

import (
	"fmt"

	gothic_cli "github.com/gothicframework/cli/v4/internal/cli"
)

// buildFrontEndAssets renders the templ files, the file-based router, keeps
// ./gothic_embed.go in sync with the config, builds Tailwind and generates the
// WASM pages into ./public/wasm.
func buildFrontEndAssets(command *DeployCommand, config *gothic_cli.Config) error {
	// Deploying EMBEDDED to AWS bakes ./public into the Lambda even though
	// CloudFront/S3 serve /public/*. Warn (don't block) — the file is still
	// generated below so the build stays consistent with the config.
	if w := embeddedOnAWSWarning(config); w != "" {
		fmt.Println(paint(clrYellow, "⚠ "+w))
	}
	deployPhase("Building front-end assets (Templ · Tailwind · WASM)")
	if err := command.cli.Templ.Render(); err != nil {
		return err
	}
	if err := command.cli.FileBasedRouter.Render(config.GoModName); err != nil {
		return err
	}
	if err := syncEmbeddedPublicFile(config); err != nil {
		return err
	}
	if err := command.cli.Tailwind.Build(); err != nil {
		return err
	}
	command.cli.Wasm.PregenerateTopicStubs()
	wasmPages, err := command.cli.Wasm.ScanPages("src/pages", "src/components")
	if err != nil {
		return fmt.Errorf("wasm: scan pages: %w", err)
	}
	if len(wasmPages) > 0 {
		if err := command.cli.Wasm.GenerateAll(wasmPages, "public/wasm"); err != nil {
			return fmt.Errorf("wasm: build: %w", err)
		}
	}
	return nil
}
