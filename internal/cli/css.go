package cli

import (
	"fmt"
	"os"

	"github.com/gothicframework/cli/v4/internal/cssmodules"
)

// BuildCSS runs the CSS stage: the global Tailwind stylesheet, every CSS
// module under src/css, and the generated css_modules_gen.go manifest.
func (cli *GothicCli) BuildCSS() error {
	_, err := cli.runCSSModules(false)
	return err
}

// BuildCSSModulesOnly builds the CSS modules and the manifest without
// touching public/styles.css (the Tailwind watcher owns it in hot reload).
func (cli *GothicCli) BuildCSSModulesOnly() error {
	_, err := cli.runCSSModules(true)
	return err
}

func (cli *GothicCli) runCSSModules(skipGlobal bool) ([]cssmodules.Warning, error) {
	if st, err := os.Stat("src/css"); err != nil || !st.IsDir() {
		if skipGlobal {
			return nil, nil
		}
		return nil, cli.Tailwind.Build()
	}
	res, err := cssmodules.Build(cssmodules.Options{
		Root:            ".",
		SkipGlobal:      skipGlobal,
		TailwindVersion: cli.Tailwind.Version,
		Tailwind: func(inputAbs, outputAbs string) error {
			return cli.Tailwind.RunFile(inputAbs, outputAbs)
		},
	})
	if err != nil {
		return nil, err
	}
	cli.CSSWarnings = res.Warnings
	for _, w := range res.Warnings {
		location := w.File
		if w.Line > 0 {
			location = fmt.Sprintf("%s:%d", w.File, w.Line)
		}
		fmt.Fprintf(os.Stderr, "warning [%s] %s: %s\n", w.Kind, location, w.Message)
		if w.Fix != "" {
			fmt.Fprintf(os.Stderr, "  fix: %s\n", w.Fix)
		}
	}
	return res.Warnings, nil
}
