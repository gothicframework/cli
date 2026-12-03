package cmd

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/gothicframework/cli/v4/internal/skills"
	"github.com/gothicframework/cli/v4/internal/termcolor"
	"github.com/spf13/cobra"
	"golang.org/x/mod/semver"
)

// skillsCmd maintains the skill corpus embedded in this binary
// (internal/skills/skills): the documents that steer AI agents working on a
// Gothic project. Render a document against a framework version matrix,
// regenerate the golden snapshots the corpus test compares byte for byte,
// and run the content linter that screens the corpus for unsafe material.
var skillsCmd = &cobra.Command{
	Use:   "skills",
	Short: "Render, snapshot, and lint the bundled AI-agent skill corpus.",
	Long: `The skill documents embedded in this binary (internal/skills/skills)
steer AI agents working on a Gothic project. This command group maintains
that corpus:

  gothic skills snapshot   regenerate the golden rendered snapshots
  gothic skills render     print a skill rendered against version pins
  gothic skills lint       screen the corpus for unsafe content

A render line pins the corpus to a framework version matrix: the rolling
"next" line follows this CLI's FrameworkModules, and frozen stable lines
are declared in this file when final releases ship.`,
}

// stableLines are the frozen release render lines. A stable line is declared
// ONCE, at a final framework release: it renders the corpus against that
// release's exact module versions and its golden snapshots are never
// rewritten afterwards, so projects pinned to that release keep byte-stable
// documents forever. No final release exists yet, so the slice stays empty;
// when the first final release ships, append its Line here and never touch
// it again. The rolling "next" line carries the opposite contract:
// regenerated for every beta, overwritten freely.
var stableLines = []skills.Line{}

// nextLine builds the rolling pre-release render line: the module versions
// this CLI scaffolds new projects against (FrameworkModules, version.go).
// Keys are full module paths; the skills package also accepts short names.
func nextLine() skills.Line {
	pins := make(map[string]string, len(FrameworkModules))
	for _, module := range FrameworkModules {
		pins[module.Path] = module.Version
	}
	return skills.Line{Name: "next", Pins: pins}
}

// skillLines lists every render line in the order Snapshot walks them: the
// rolling line first, then the frozen ones.
func skillLines() []skills.Line {
	lines := make([]skills.Line, 0, 1+len(stableLines))
	lines = append(lines, nextLine())
	lines = append(lines, stableLines...)
	return lines
}

// findLine resolves a render line by name.
func findLine(name string) (skills.Line, bool) {
	for _, line := range skillLines() {
		if line.Name == name {
			return line, true
		}
	}
	return skills.Line{}, false
}

// lineNames lists the declared render line names, in walk order.
func lineNames() []string {
	lines := skillLines()
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, line.Name)
	}
	return out
}

// skillsSnapshotLine filters snapshot to one render line.
var skillsSnapshotLine string

var skillsSnapshotCmd = &cobra.Command{
	Use:   "snapshot",
	Short: "Regenerate the golden rendered-skill snapshots.",
	Long: `Renders every embedded skill document against each declared render
line and rewrites the golden snapshots under testdata/rendered. The golden
root resolves relative to the current directory — run from the corpus
package's directory (internal/skills in this module) so the corpus test's
byte comparison reads exactly what this command wrote.

Snapshot writes only files whose rendered content changed, so this command
prints one line per moved golden and stays silent when the corpus is
already up to date. Silence is the normal, healthy outcome.`,
	RunE: runSkillsSnapshot,
}

func runSkillsSnapshot(cmd *cobra.Command, args []string) error {
	lines, err := selectRenderLines(skillsSnapshotLine)
	if err != nil {
		return err
	}
	// Snapshot is write-if-changed and reports nothing, so diff the golden
	// tree around the call: only paths whose bytes moved get a line.
	before := goldenContents(lines)
	if err := skills.Snapshot(lines, skills.GoldenDir); err != nil {
		return fmt.Errorf("snapshot: %w", err)
	}
	after := goldenContents(lines)
	out := cmd.OutOrStdout()
	for _, path := range sortedGoldenPaths(after) {
		if !bytes.Equal(before[path], after[path]) {
			fmt.Fprintln(out, paint(clrGreen, "✓ wrote")+" "+paint(termcolor.Blue, path))
		}
	}
	return nil
}

// selectRenderLines resolves the --line filter against the declared render
// lines; an empty name selects them all.
func selectRenderLines(name string) ([]skills.Line, error) {
	if name == "" {
		return skillLines(), nil
	}
	line, ok := findLine(name)
	if !ok {
		return nil, fmt.Errorf("unknown render line %q (declared lines: %s)", name, strings.Join(lineNames(), ", "))
	}
	return []skills.Line{line}, nil
}

// goldenContents reads the golden files the lines write, keyed by path. A
// file that does not exist yet is simply absent — and counts as moved once
// the snapshot creates it.
func goldenContents(lines []skills.Line) map[string][]byte {
	out := make(map[string][]byte)
	for _, line := range lines {
		for _, name := range skills.New(nil).Names() {
			path := filepath.Join(skills.GoldenDir, line.Name, name+".md")
			if data, err := os.ReadFile(path); err == nil {
				out[path] = data
			}
		}
	}
	return out
}

// sortedGoldenPaths returns the golden paths in deterministic order, so the
// snapshot output is stable run to run.
func sortedGoldenPaths(contents map[string][]byte) []string {
	paths := make([]string, 0, len(contents))
	for path := range contents {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

// Render flags: the pin matrix may come from --pins directly or from a
// declared render line; both set means the caller must pick one.
var (
	skillsRenderPins string
	skillsRenderLine string
)

var skillsRenderCmd = &cobra.Command{
	Use:   "render <skill>",
	Short: "Print a skill document rendered against module version pins.",
	Long: `Loads the named skill document and prints it with its version-sliced
blocks resolved against a pin matrix (the :::gothic block syntax the
internal/skills package defines). Version pins come from --pins
(comma-separated module@version pairs) or --line (a declared render line);
with neither flag, the rolling "next" line's pins (FrameworkModules) are
used.`,
	Args: cobra.ExactArgs(1),
	RunE: runSkillsRender,
}

func runSkillsRender(cmd *cobra.Command, args []string) error {
	if skillsRenderPins != "" && skillsRenderLine != "" {
		return fmt.Errorf("use either --pins or --line, not both")
	}
	pins, err := renderPins()
	if err != nil {
		return err
	}
	name := args[0]
	// Load serves by exact name and is deliberately not version-gated: an
	// explicit request wins over the pin filter (internal/skills contract).
	docs := skills.Load([]string{name})
	if len(docs) == 0 {
		return fmt.Errorf("unknown skill %q (known skills: %s)", name, strings.Join(skills.New(nil).Names(), ", "))
	}
	body, err := skills.Render(docs[0].Body, pins)
	if err != nil {
		return fmt.Errorf("render %s: %w", name, err)
	}
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	_, err = fmt.Fprint(cmd.OutOrStdout(), body)
	return err
}

// renderPins resolves the render pin matrix from the command flags.
func renderPins() (map[string]string, error) {
	switch {
	case skillsRenderPins != "":
		return parsePinsFlag(skillsRenderPins)
	case skillsRenderLine != "":
		line, ok := findLine(skillsRenderLine)
		if !ok {
			return nil, fmt.Errorf("unknown render line %q (declared lines: %s)", skillsRenderLine, strings.Join(lineNames(), ", "))
		}
		return line.Pins, nil
	default:
		return nextLine().Pins, nil
	}
}

// parsePinsFlag parses a --pins value: comma-separated module@version pairs.
// A module may be the short name (core) or the full module path; the version
// must be valid semver, with or without the leading v.
func parsePinsFlag(spec string) (map[string]string, error) {
	pins := make(map[string]string)
	for _, tok := range strings.Split(spec, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		module, version, ok := strings.Cut(tok, "@")
		if !ok || module == "" || version == "" {
			return nil, fmt.Errorf("invalid pin %q (want module@version, e.g. core@v1.6.1-beta.3)", tok)
		}
		if _, dup := pins[module]; dup {
			return nil, fmt.Errorf("module %q is pinned twice", module)
		}
		if !semver.IsValid(ensureVPrefix(version)) {
			return nil, fmt.Errorf("pin %q: %q is not a valid semver", tok, version)
		}
		pins[module] = version
	}
	if len(pins) == 0 {
		return nil, fmt.Errorf("no module@version pins given (want e.g. core@v1.6.1-beta.3,components@v1.3.0)")
	}
	return pins, nil
}

// ensureVPrefix adds the leading v semver requires, when missing.
func ensureVPrefix(version string) string {
	if strings.HasPrefix(version, "v") {
		return version
	}
	return "v" + version
}

var skillsLintCmd = &cobra.Command{
	Use:   "lint",
	Short: "Screen the embedded skill corpus for unsafe content.",
	Long: `Runs the content linter over every embedded skill document and its
descriptions: prompt-injection phrasing, shell and network commands outside
the gothic CLI surface, URLs outside the framework's domain allowlist, and
malformed :::gothic version blocks.

Malformed blocks are error-severity and exit 1; every other rule is a
review warning that prints without failing. A clean corpus prints a single
ok line.`,
	// A gate result is not a usage error: the findings table, not the
	// usage block, is what the maintainer needs to see.
	SilenceUsage: true,
	RunE:         runSkillsLint,
}

func runSkillsLint(cmd *cobra.Command, args []string) error {
	findings := skills.Lint()
	out := cmd.OutOrStdout()
	for _, f := range findings {
		fmt.Fprintf(out, "%s  %s  %s  %s  %s\n",
			paint(clrBold, f.Skill),
			paint(termcolor.Blue, findingLocation(f)),
			paint(clrDim, f.Rule),
			findingSeverity(f),
			f.Message,
		)
	}
	errorCount := 0
	for _, f := range findings {
		if f.Severity == skills.SeverityError {
			errorCount++
		}
	}
	if errorCount > 0 {
		return fmt.Errorf("%d error-severity finding(s) in the skill corpus", errorCount)
	}
	if len(findings) == 0 {
		fmt.Fprintf(out, "%s skills lint ok — %d skills, 0 findings\n", paint(clrGreen, "✓"), len(skills.New(nil).Names()))
	} else {
		fmt.Fprintf(out, "%s %d warning(s), none error-severity\n", paint(clrYellow, "!"), len(findings))
	}
	return nil
}

// findingLocation renders "where:line", or just "where" for findings that
// are not line-specific (descriptions).
func findingLocation(f skills.Finding) string {
	if f.Line > 0 {
		return fmt.Sprintf("%s:%d", f.Where, f.Line)
	}
	return f.Where
}

// findingSeverity paints the severity by grade: red for the gate-breaking
// grade, yellow for the advisory one.
func findingSeverity(f skills.Finding) string {
	if f.Severity == skills.SeverityError {
		return paint(clrRed, string(f.Severity))
	}
	return paint(clrYellow, string(f.Severity))
}

func init() {
	skillsSnapshotCmd.Flags().StringVar(&skillsSnapshotLine, "line", "", "regenerate only the named render line (default: every declared line)")
	skillsRenderCmd.Flags().StringVar(&skillsRenderPins, "pins", "", "pin matrix as comma-separated module@version pairs (e.g. core@v1.6.1-beta.3,components@v1.3.0)")
	skillsRenderCmd.Flags().StringVar(&skillsRenderLine, "line", "", "use the pins of a declared render line (e.g. next)")
	skillsCmd.AddCommand(skillsSnapshotCmd, skillsRenderCmd, skillsLintCmd)
	rootCmd.AddCommand(skillsCmd)
}
