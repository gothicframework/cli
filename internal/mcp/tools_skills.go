package mcp

// tools_skills.go — the skill tools: skillsearch, skillinfo, skill.
// Progressive disclosure: search and info are metadata-sized; skill is the
// one request that carries full document bodies.

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/gothicframework/cli/v4/internal/skills"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/mod/semver"
)

// ── version resolution echo ────────────────────────────────────────────────

// resolutionEcho computes the resolved_for/baseline/advisory echo every skill
// response carries: the pin matrix the skill set was built with (a copy,
// never nil), whether that matrix is the versionless embedded baseline, and
// the one-line divergence advisories against the CLI's own baseline.
func resolutionEcho(c *Capability, sk SkillsPort) (resolvedFor map[string]string, baseline bool, advisory []string) {
	resolvedFor = sk.Pins()
	if resolvedFor == nil {
		resolvedFor = map[string]string{}
	}
	if len(resolvedFor) == 0 {
		baseline = true
	}
	return resolvedFor, baseline, pinAdvisories(resolvedFor, c.SkillBaseline)
}

// pinAdvisories compares the project's pin matrix against the CLI's own
// baseline (the versions this binary's embedded skills target): one line per
// module that both sides pin at different versions. Project older than the
// CLI line advises a `go get`; CLI older than the project advises a CLI
// update. Equal pins, single-sided modules, an absent baseline and versions
// semver cannot parse all stay silent.
func pinAdvisories(pins, baseline map[string]string) []string {
	if len(pins) == 0 || len(baseline) == 0 {
		return nil
	}
	var out []string
	for module, project := range pins {
		line, ok := baseline[module]
		if !ok {
			continue
		}
		proj, base := semverForm(project), semverForm(line)
		if !semver.IsValid(proj) || !semver.IsValid(base) {
			continue
		}
		switch semver.Compare(proj, base) {
		case 0:
			// The project rides the CLI's own line: nothing to advise.
		case -1:
			out = append(out, fmt.Sprintf(
				"project pins %s %s; current line is %s — consider `go get %s@%s`",
				module, project, line, module, line))
		case +1:
			out = append(out, fmt.Sprintf(
				"this CLI embeds skills older than the project pins (%s %s vs %s) — update the CLI",
				module, line, project))
		}
	}
	sort.Strings(out)
	return out
}

// semverForm normalizes a version string to the leading-v form semver
// helpers require; validity is the caller's check.
func semverForm(v string) string {
	v = strings.TrimSpace(v)
	if !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	return v
}

// ── skillsearch ────────────────────────────────────────────────────────────

type skillSearchIn struct {
	Query string `json:"query" jsonschema:"case-insensitive substring matched against skill names and descriptions; empty = the whole applicable set"`
}

type skillRefOut struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type skillSearchOut struct {
	OK   bool          `json:"ok"`
	Hits []skillRefOut `json:"hits"`
	// ResolvedFor echoes the pin matrix the skill set was resolved against;
	// Baseline marks the versionless baseline (empty matrix) and Advisory
	// lists one line per module whose pin diverges from the CLI's own
	// baseline (silent when none).
	ResolvedFor map[string]string `json:"resolved_for"`
	Baseline    bool              `json:"baseline,omitempty"`
	Advisory    []string          `json:"advisory,omitempty"`
}

func (s *surface) skillSearchTool(_ context.Context, _ *mcp.CallToolRequest, in skillSearchIn) (*mcp.CallToolResult, skillSearchOut, error) {
	c, err := s.currentCap()
	if err != nil {
		return nil, skillSearchOut{}, err
	}
	sk, err := c.needSkills()
	if err != nil {
		return nil, skillSearchOut{}, err
	}
	refs := sk.Search(in.Query)
	out := skillSearchOut{OK: true}
	for _, r := range refs {
		out.Hits = append(out.Hits, skillRefOut{Name: r.Name, Description: r.Description})
	}
	out.ResolvedFor, out.Baseline, out.Advisory = resolutionEcho(c, sk)
	return nil, out, nil
}

// ── skillinfo ──────────────────────────────────────────────────────────────

type skillInfoIn struct {
	Names []string `json:"names" jsonschema:"the skill names to describe"`
}

type skillInfoOut struct {
	OK     bool            `json:"ok"`
	Skills []skillInfoItem `json:"skills"`
	// Resolution echo, same contract as skillsearch's.
	ResolvedFor map[string]string `json:"resolved_for"`
	Baseline    bool              `json:"baseline,omitempty"`
	Advisory    []string          `json:"advisory,omitempty"`
}

type skillInfoItem struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	AppliesTo   string `json:"applies_to,omitempty"`
}

func (s *surface) skillInfoTool(_ context.Context, _ *mcp.CallToolRequest, in skillInfoIn) (*mcp.CallToolResult, skillInfoOut, error) {
	c, err := s.currentCap()
	if err != nil {
		return nil, skillInfoOut{}, err
	}
	sk, err := c.needSkills()
	if err != nil {
		return nil, skillInfoOut{}, err
	}
	if len(in.Names) == 0 {
		return nil, skillInfoOut{}, fmt.Errorf("names is required (at least one skill name)")
	}
	infos := sk.Info(in.Names)
	if len(infos) == 0 {
		return nil, skillInfoOut{}, fmt.Errorf("none of the requested skills exist (known: %s)", strings.Join(sk.Names(), ", "))
	}
	out := skillInfoOut{OK: true}
	for _, i := range infos {
		out.Skills = append(out.Skills, skillInfoItem{
			Name: i.Name, Description: i.Description, AppliesTo: i.AppliesTo,
		})
	}
	out.ResolvedFor, out.Baseline, out.Advisory = resolutionEcho(c, sk)
	return nil, out, nil
}

// ── skill ──────────────────────────────────────────────────────────────────

type skillIn struct {
	Names []string `json:"names,omitempty" jsonschema:"the skill names to load (empty = only the name list; full documents only on this explicit request)"`
}

type skillDocOut struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	AppliesTo   string `json:"applies_to,omitempty"`
	Body        string `json:"body,omitempty"`
}

type skillOut struct {
	OK    bool          `json:"ok"`
	Names []string      `json:"names,omitempty" jsonschema:"every embedded skill name (when no names were requested)"`
	Docs  []skillDocOut `json:"docs,omitempty"`
	// Resolution echo, same contract as skillsearch's.
	ResolvedFor map[string]string `json:"resolved_for"`
	Baseline    bool              `json:"baseline,omitempty"`
	Advisory    []string          `json:"advisory,omitempty"`
}

func (s *surface) skillTool(_ context.Context, _ *mcp.CallToolRequest, in skillIn) (*mcp.CallToolResult, skillOut, error) {
	c, err := s.currentCap()
	if err != nil {
		return nil, skillOut{}, err
	}
	sk, err := c.needSkills()
	if err != nil {
		return nil, skillOut{}, err
	}
	// No names: the light form — the name list only.
	if len(in.Names) == 0 {
		out := skillOut{OK: true, Names: sk.Names()}
		out.ResolvedFor, out.Baseline, out.Advisory = resolutionEcho(c, sk)
		return nil, out, nil
	}
	for _, name := range in.Names {
		if !namedDoc(sk, name) {
			return nil, skillOut{}, fmt.Errorf("unknown skill %q (known: %s)", name, strings.Join(sk.Names(), ", "))
		}
	}
	// Load serves the raw embedded body; this surface renders it against the
	// set's own pins, so version-sliced :::gothic blocks resolve here — the
	// consumer always reads content resolved for the versions echoed in
	// resolved_for. A render failure is a content bug in the corpus, never a
	// consumer concern: the error names the skill and the 1-based body line.
	pins := sk.Pins()
	docs := sk.Load(in.Names)
	out := skillOut{OK: true}
	for _, d := range docs {
		body, err := skills.Render(d.Body, pins)
		if err != nil {
			return nil, skillOut{}, fmt.Errorf("skill %q: body fails to render (content bug): %w", d.Name, err)
		}
		out.Docs = append(out.Docs, skillDocOut{
			Name: d.Name, Description: d.Description, AppliesTo: d.AppliesTo, Body: body,
		})
	}
	out.ResolvedFor, out.Baseline, out.Advisory = resolutionEcho(c, sk)
	return nil, out, nil
}

// namedDoc reports whether the skill set knows the name.
func namedDoc(sk SkillsPort, name string) bool {
	for _, i := range sk.Info([]string{name}) {
		if i.Name == name {
			return true
		}
	}
	return false
}
