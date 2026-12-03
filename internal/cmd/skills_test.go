package cmd

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/gothicframework/cli/v4/internal/skills"
	"github.com/spf13/cobra"
)

// runSkillsCmd executes the real skills command tree under a fresh root —
// the seam the other command tests use — returning the stdout buffer and
// the run error.
func runSkillsCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	resetSkillsFlags(t)
	root := &cobra.Command{Use: "gothic"}
	root.AddCommand(skillsCmd)
	stdout := &bytes.Buffer{}
	root.SetOut(stdout) // the command writes through cmd.OutOrStdout
	root.SetErr(&bytes.Buffer{})
	root.SetArgs(append([]string{"skills"}, args...))
	t.Cleanup(func() { root.SetArgs(nil) })
	err := root.Execute()
	return stdout.String(), err
}

// resetSkillsFlags clears the package-level flag vars so tests never inherit
// each other's flag state.
func resetSkillsFlags(t *testing.T) {
	t.Helper()
	skillsSnapshotLine, skillsRenderPins, skillsRenderLine = "", "", ""
	t.Cleanup(func() {
		skillsSnapshotLine, skillsRenderPins, skillsRenderLine = "", "", ""
	})
}

// TestSkillsRenderPrintsRenderedBody: `render <known skill>` prints the
// document body to stdout. The default pins (the rolling next line) must
// not change what a block-free document like the philosophy skill prints.
func TestSkillsRenderPrintsRenderedBody(t *testing.T) {
	out, err := runSkillsCmd(t, "render", "gothic-philosophy")
	if err != nil {
		t.Fatalf("execute render: %v", err)
	}
	if !strings.Contains(out, "# Gothic philosophy") {
		t.Errorf("render output %q does not contain the philosophy heading", out)
	}
	if !strings.Contains(out, "gothic-pages") {
		t.Errorf("render output %q lost the task → skill index", out)
	}
}

// TestSkillsRenderUnknownSkillListsKnown: an unknown name is an error that
// names every skill the corpus actually embeds.
func TestSkillsRenderUnknownSkillListsKnown(t *testing.T) {
	_, err := runSkillsCmd(t, "render", "no-such-skill")
	if err == nil {
		t.Fatal("render of an unknown skill must fail")
	}
	if !strings.Contains(err.Error(), `unknown skill "no-such-skill"`) {
		t.Errorf("error %q does not name the unknown skill", err)
	}
	for _, known := range skills.New(nil).Names() {
		if !strings.Contains(err.Error(), known) {
			t.Errorf("error %q does not list known skill %q", err, known)
		}
	}
}

// TestSkillsRenderPinFlagContract: --pins is parsed as module@version pairs
// and rejected loudly on shapes and versions it cannot honor.
func TestSkillsRenderPinFlagContract(t *testing.T) {
	if _, err := runSkillsCmd(t, "render", "gothic-philosophy", "--pins", "core@1.6.0,components@v1.3.0"); err != nil {
		t.Fatalf("valid --pins rejected: %v", err)
	}
	if _, err := runSkillsCmd(t, "render", "gothic-philosophy", "--pins", "core@not-a-version"); err == nil || !strings.Contains(err.Error(), "not a valid semver") {
		t.Errorf("bad version: got %v, want a semver error", err)
	}
	if _, err := runSkillsCmd(t, "render", "gothic-philosophy", "--pins", "core"); err == nil || !strings.Contains(err.Error(), "invalid pin") {
		t.Errorf("pin without @version: got %v, want an invalid-pin error", err)
	}
	if _, err := runSkillsCmd(t, "render", "gothic-philosophy", "--pins", "core@v1.0.0,core@v1.1.0"); err == nil || !strings.Contains(err.Error(), "pinned twice") {
		t.Errorf("duplicate module: got %v, want a duplicate error", err)
	}
}

// TestSkillsRenderLineFlagContract: --line resolves a declared render line;
// an unknown line name is an error that lists the declared ones.
func TestSkillsRenderLineFlagContract(t *testing.T) {
	if _, err := runSkillsCmd(t, "render", "gothic-philosophy", "--line", "next"); err != nil {
		t.Fatalf("--line next rejected: %v", err)
	}
	_, err := runSkillsCmd(t, "render", "gothic-philosophy", "--line", "bogus")
	if err == nil {
		t.Fatal("--line bogus must fail")
	}
	if !strings.Contains(err.Error(), "next") {
		t.Errorf("error %q does not list the declared line next", err)
	}
}

// TestSkillsRenderRejectsBothPinSources: the two pin sources are exclusive.
func TestSkillsRenderRejectsBothPinSources(t *testing.T) {
	_, err := runSkillsCmd(t, "render", "gothic-philosophy", "--pins", "core@v1.0.0", "--line", "next")
	if err == nil || !strings.Contains(err.Error(), "either --pins or --line") {
		t.Errorf("got %v, want an exclusivity error", err)
	}
}

// TestSkillsSnapshotReportsOnlyMovedGoldens: the first run on an empty tree
// writes every golden and reports each one; a second run over the same
// content writes nothing and prints nothing — write-if-changed makes
// silence the normal outcome.
func TestSkillsSnapshotReportsOnlyMovedGoldens(t *testing.T) {
	dir := chdirTemp(t)

	out, err := runSkillsCmd(t, "snapshot")
	if err != nil {
		t.Fatalf("first snapshot: %v", err)
	}
	want := len(skills.New(nil).Names()) // every golden is new on an empty tree
	if got := strings.Count(out, "✓ wrote"); got != want {
		t.Errorf("first snapshot reported %d writes, want %d (out: %q)", got, want, out)
	}
	for _, name := range skills.New(nil).Names() {
		golden := "testdata/rendered/next/" + name + ".md"
		data, err := os.ReadFile(golden)
		if err != nil {
			t.Fatalf("read freshly written golden %s: %v", golden, err)
		}
		if len(data) == 0 {
			t.Errorf("golden %s was written empty", golden)
		}
	}

	out, err = runSkillsCmd(t, "snapshot")
	if err != nil {
		t.Fatalf("second snapshot: %v", err)
	}
	if out != "" {
		t.Errorf("unchanged corpus must print nothing, got %q", out)
	}

	_ = dir // chdirTemp restores the original working dir on cleanup
}

// TestSkillsSnapshotLineFilter: an unknown --line is an error listing the
// declared lines.
func TestSkillsSnapshotLineFilter(t *testing.T) {
	_, err := runSkillsCmd(t, "snapshot", "--line", "bogus")
	if err == nil {
		t.Fatal("--line bogus must fail")
	}
	if !strings.Contains(err.Error(), "next") {
		t.Errorf("error %q does not list the declared line next", err)
	}
}

// TestSkillsLintExitContract: the exit path follows the gate — exit 0 with
// an ok line on a clean corpus, exit error naming the error-severity
// findings otherwise. Written against skills.Lint() so the test keeps
// holding if the corpus grows a finding later.
func TestSkillsLintExitContract(t *testing.T) {
	out, err := runSkillsCmd(t, "lint")
	errorCount := 0
	for _, f := range skills.Lint() {
		if f.Severity == skills.SeverityError {
			errorCount++
		}
	}
	if errorCount > 0 {
		if err == nil {
			t.Fatalf("%d error-severity findings must exit non-zero", errorCount)
		}
		if !strings.Contains(err.Error(), "error-severity") {
			t.Errorf("error %q does not name the error-severity findings", err)
		}
		return
	}
	if err != nil {
		t.Fatalf("clean corpus must exit 0, got: %v", err)
	}
	if !strings.Contains(out, "ok") {
		t.Errorf("clean corpus output %q missing the ok line", out)
	}
}
