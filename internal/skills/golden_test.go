package skills

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// updateGoldens rewrites the golden rendering snapshots. From the cli module:
//
//	GOWORK=off go test ./internal/skills -run TestGoldenRendering -args -update
var updateGoldens = flag.Bool("update", false, "rewrite the golden rendering snapshots under testdata/rendered")

// goldenLines are the render lines the corpus is snapshotted against.
//
// Line "next" is the rolling pre-release line: its snapshots are regenerated
// for every beta and never retained between betas — the beta history lives in
// the git tags, not in golden artifacts. A stable line is frozen at each
// final release, appended here, and never rewritten afterwards.
//
// The pins mirror FrameworkModules in cli/internal/cmd/version.go as of the
// last regeneration (read by hand — importing the cmd package from here would
// create an import cycle). When version.go moves, update this matrix and
// regenerate.
var goldenLines = []Line{{
	Name: "next",
	Pins: map[string]string{
		"github.com/gothicframework/core":        "v1.7.0-beta.1",
		"github.com/gothicframework/components":  "v1.3.2-beta.1",
		"github.com/gothicframework/middlewares": "v1.3.2-beta.1",
	},
}}

// TestGoldenRendering compares every line × skill rendering byte for byte
// against the committed golden snapshot. A divergence means the corpus or the
// renderer moved without the snapshots being refreshed: regenerate with the
// -update flag, review the diff, and commit it with the change. Snapshots are
// never edited by hand.
func TestGoldenRendering(t *testing.T) {
	if *updateGoldens {
		if err := Snapshot(goldenLines, "testdata/rendered"); err != nil {
			t.Fatalf("Snapshot: %v", err)
		}
	}
	for _, line := range goldenLines {
		for _, name := range allNames {
			want, err := Render(embedded[name].body, line.Pins)
			if err != nil {
				t.Fatalf("render line %q skill %q: %v", line.Name, name, err)
			}
			goldenPath := filepath.Join("testdata", "rendered", line.Name, name+".md")
			got, err := os.ReadFile(goldenPath)
			if err != nil {
				if os.IsNotExist(err) {
					t.Errorf("golden %s is missing — regenerate with: go test ./internal/skills -run TestGoldenRendering -args -update (from the cli module)", goldenPath)
					continue
				}
				t.Fatalf("read golden %s: %v", goldenPath, err)
			}
			if !bytes.Equal(got, []byte(want)) {
				t.Errorf("golden %s diverged from the rendered corpus — regenerate with: go test ./internal/skills -run TestGoldenRendering -args -update (from the cli module)\n%s", goldenPath, firstDiff(string(got), want))
			}
		}
	}
}

// firstDiff reports the first byte position where the strings differ, with a
// small window of each side for context.
func firstDiff(golden, rendered string) string {
	i := 0
	for i < len(golden) && i < len(rendered) && golden[i] == rendered[i] {
		i++
	}
	lo := i - 40
	if lo < 0 {
		lo = 0
	}
	hiGolden := min(i+60, len(golden))
	hiRendered := min(i+60, len(rendered))
	return fmt.Sprintf("first divergence at byte %d:\n  golden:  %q\n  rendered: %q", i, golden[lo:hiGolden], rendered[lo:hiRendered])
}

func TestSnapshotCreatesAndCorrectsGoldens(t *testing.T) {
	dir := t.TempDir()
	// Seed one golden with the correct content and one with garbage: the
	// correct one must survive untouched, the garbage one must be rewritten.
	line := goldenLines[0]
	for _, name := range allNames {
		path := filepath.Join(dir, line.Name, name+".md")
		content := ""
		if name == allNames[1] {
			content = "stale golden bytes"
		} else {
			rendered, err := Render(embedded[name].body, line.Pins)
			if err != nil {
				t.Fatalf("render %q: %v", name, err)
			}
			content = rendered
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("seed mkdir: %v", err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("seed write: %v", err)
		}
	}
	untouched, err := os.Stat(filepath.Join(dir, line.Name, allNames[0]+".md"))
	if err != nil {
		t.Fatalf("stat seeded golden: %v", err)
	}
	if err := Snapshot(goldenLines, dir); err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	after, err := os.Stat(filepath.Join(dir, line.Name, allNames[0]+".md"))
	if err != nil {
		t.Fatalf("stat golden after Snapshot: %v", err)
	}
	if !untouched.ModTime().Equal(after.ModTime()) {
		t.Errorf("Snapshot rewrote an unchanged golden (mtime %v -> %v); write-if-changed is broken", untouched.ModTime(), after.ModTime())
	}
	fixed, err := os.ReadFile(filepath.Join(dir, line.Name, allNames[1]+".md"))
	if err != nil {
		t.Fatalf("read rewritten golden: %v", err)
	}
	want, err := Render(embedded[allNames[1]].body, line.Pins)
	if err != nil {
		t.Fatalf("render %q: %v", allNames[1], err)
	}
	if string(fixed) != want {
		t.Errorf("stale golden was not corrected: got %q, want %q", fixed, want)
	}
}

func TestSnapshotValidatesLineNames(t *testing.T) {
	for _, name := range []string{"", ".", "..", "../escape", "a/b", "with space", "trailing "} {
		err := Snapshot([]Line{{Name: name}}, t.TempDir())
		if err == nil {
			t.Errorf("Snapshot accepted line name %q", name)
		}
	}
	if err := Snapshot([]Line{}, t.TempDir()); err == nil {
		t.Errorf("Snapshot accepted an empty line list")
	}
}
