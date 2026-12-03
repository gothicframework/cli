package skills

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// Line is one named render line: a pin matrix the embedded corpus is rendered
// and snapshotted against. The pre-release workflow keeps one rolling line
// (conventionally "next") whose snapshots are regenerated for every beta and
// never retained between betas — the beta history lives in the git tags. A
// stable line is frozen at each final release and never rewritten after.
type Line struct {
	// Name becomes the directory name under the golden root
	// (testdata/rendered/<name>/<skill>.md). It must be a plain, portable
	// directory name.
	Name string
	// Pins is the render matrix (same key forms as New).
	Pins map[string]string
}

// GoldenDir is the conventional golden root, relative to this package's
// directory; Snapshot uses it when called with an empty dir.
const GoldenDir = "testdata/rendered"

// Pins returns a copy of the pin matrix the Set was built with. The returned
// map is never nil (an unpinned Set yields an empty map) and mutating it
// never affects the Set.
func (s *Set) Pins() map[string]string {
	out := make(map[string]string, len(s.pins))
	for key, value := range s.pins {
		out[key] = value
	}
	return out
}

// Snapshot renders every embedded skill body against each line's pin matrix
// and writes the results to <dir>/<line name>/<skill name>.md, creating
// directories as needed. Files whose content would be unchanged are left
// untouched, so regenerating a snapshot set only rewrites what actually
// moved. Nothing is written unless every line renders cleanly.
//
// Golden snapshots are committed artifacts: the corpus test re-renders and
// compares byte for byte, so they are never edited by hand — only regenerated
// through the test's -update flag.
func Snapshot(lines []Line, dir string) error {
	if dir == "" {
		dir = GoldenDir
	}
	if len(lines) == 0 {
		return fmt.Errorf("skills: Snapshot: no render lines given")
	}
	for _, line := range lines {
		if err := validLineName(line.Name); err != nil {
			return err
		}
		// Render everything before touching the disk: a render error aborts
		// the whole snapshot with no partially written golden set.
		rendered := make(map[string]string, len(allNames))
		for _, name := range allNames {
			body, err := Render(embedded[name].body, line.Pins)
			if err != nil {
				return fmt.Errorf("skills: render line %q skill %q: %w", line.Name, name, err)
			}
			rendered[name] = body
		}
		for _, name := range allNames {
			path := filepath.Join(dir, line.Name, name+".md")
			if err := writeFileIfChanged(path, []byte(rendered[name])); err != nil {
				return fmt.Errorf("skills: write golden %s: %w", path, err)
			}
		}
	}
	return nil
}

// validLineName rejects anything that is not a plain single-level directory
// name on any platform — no separators, no whitespace, no dot-only names.
func validLineName(name string) error {
	if name == "" {
		return fmt.Errorf("skills: golden line name must not be empty")
	}
	if strings.ContainsAny(name, `/\:*?"<>|`) || strings.IndexFunc(name, func(r rune) bool { return unicode.IsSpace(r) }) >= 0 || name == "." || name == ".." {
		return fmt.Errorf("skills: golden line name %q is not a plain directory name", name)
	}
	return nil
}

// writeFileIfChanged writes data to path, creating parent directories, but
// skips the write entirely when the file already holds exactly these bytes.
func writeFileIfChanged(path string, data []byte) error {
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
