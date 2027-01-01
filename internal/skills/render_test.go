package skills

import (
	"strings"
	"testing"
)

func TestRenderSatisfiedBlockStaysInline(t *testing.T) {
	body := "before\n\n:::gothic core@>=1.0.0\nsliced content\n:::\n\nafter\n"
	got, err := Render(body, map[string]string{"core": "v1.6.0"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := "before\n\nsliced content\n\nafter\n"
	if got != want {
		t.Errorf("Render = %q, want %q", got, want)
	}
}

func TestRenderUnsatisfiedBlockRemoved(t *testing.T) {
	body := "before\n\n:::gothic core@>=1.0.0\nsliced content\n:::\n\nafter\n"
	got, err := Render(body, map[string]string{"core": "v0.9.0"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	// The blank line before the block is swallowed so no doubled blank is left.
	want := "before\n\nafter\n"
	if got != want {
		t.Errorf("Render = %q, want %q", got, want)
	}
}

func TestRenderRemovedBlockKeepsTheFollowingBlankAsSeam(t *testing.T) {
	// text | block | blank: the following blank becomes the seam — nothing is
	// swallowed, no paragraph merge.
	body := "before\n:::gothic core@>=1.0.0\nsliced content\n:::\n\nafter\n"
	got, err := Render(body, map[string]string{"core": "v0.9.0"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := "before\n\nafter\n"
	if got != want {
		t.Errorf("Render = %q, want %q", got, want)
	}
}

func TestRenderRemovedBlockKeepsThePrecedingBlankAsSeam(t *testing.T) {
	// blank | block | text: the preceding blank becomes the seam.
	body := "before\n\n:::gothic core@>=1.0.0\nsliced content\n:::\nafter\n"
	got, err := Render(body, map[string]string{"core": "v0.9.0"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := "before\n\nafter\n"
	if got != want {
		t.Errorf("Render = %q, want %q", got, want)
	}
}

func TestRenderRemovedBlockBetweenTextLeavesOneBlank(t *testing.T) {
	// text | block | text: the block was itself the seam; one blank remains.
	body := "before\n:::gothic core@>=1.0.0\nsliced content\n:::\nafter\n"
	got, err := Render(body, map[string]string{"core": "v0.9.0"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := "before\n\nafter\n"
	if got != want {
		t.Errorf("Render = %q, want %q", got, want)
	}
}

func TestRenderRemovedBlockAtBodyEdges(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{
			name: "block at the start leaves no leading blank",
			body: ":::gothic core@>=1.0.0\nsliced\n:::\n\nafter\n",
			want: "after\n",
		},
		{
			name: "block at the end leaves no trailing blank",
			body: "before\n\n:::gothic core@>=1.0.0\nsliced\n:::\n",
			want: "before\n",
		},
		{
			name: "a body that is only a removed block renders empty",
			body: ":::gothic core@>=1.0.0\nsliced\n:::\n",
			want: "\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Render(tt.body, map[string]string{"core": "v0.9.0"})
			if err != nil {
				t.Fatalf("Render: %v", err)
			}
			if got != tt.want {
				t.Errorf("Render = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRenderMixedBlocks(t *testing.T) {
	body := "a\n\n" +
		":::gothic core@>=2.0.0\nfuture\n:::\n\n" +
		"mid\n\n" +
		":::gothic core@>=1.0.0\ncurrent\n:::\n\n" +
		"z\n"
	got, err := Render(body, map[string]string{"core": "v1.6.0"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := "a\n\nmid\n\ncurrent\n\nz\n"
	if got != want {
		t.Errorf("Render = %q, want %q", got, want)
	}
}

func TestRenderSpecGrammarMatchesAppliesTo(t *testing.T) {
	tests := []struct {
		name  string
		spec  string
		pins  map[string]string
		keeps bool
	}{
		{
			name:  "comma range satisfied by a beta pin",
			spec:  "core@>=1.0.0,<2.0.0",
			pins:  map[string]string{"github.com/gothicframework/core": "v1.6.1-beta.3"},
			keeps: true,
		},
		{
			name:  "pre-release pin sorts below the release it precedes",
			spec:  "core@>=1.6.0",
			pins:  map[string]string{"github.com/gothicframework/core": "v1.6.1-beta.3"},
			keeps: true,
		},
		{
			name:  "release constraint not satisfied by the pre-release of that release",
			spec:  "core@>=1.6.1",
			pins:  map[string]string{"github.com/gothicframework/core": "v1.6.1-beta.3"},
			keeps: false, // a pre-release sorts below the 1.6.1 release it precedes
		},
		{
			name:  "beta constraint satisfied by a beta pin",
			spec:  "core@>=1.6.1-beta.1",
			pins:  map[string]string{"core": "v1.6.1-beta.3"},
			keeps: true,
		},
		{
			name:  "module without a pin cannot satisfy its constraint",
			spec:  "core@>=1.0.0",
			pins:  map[string]string{"components": "v1.3.0"},
			keeps: false,
		},
		{
			name:  "invalid pin version satisfies no constraint",
			spec:  "core@>=1.0.0",
			pins:  map[string]string{"core": "not-a-version"},
			keeps: false,
		},
		{
			name:  "multi-module spec needs every module",
			spec:  "core@>=1.6.0 middlewares@>=1.3.0",
			pins:  map[string]string{"core": "v1.6.1-beta.3", "middlewares": "v1.3.1-beta.2"},
			keeps: true,
		},
		{
			name:  "multi-module spec with one unsatisfied module drops the block",
			spec:  "core@>=1.6.0 middlewares@>=1.3.0",
			pins:  map[string]string{"core": "v1.6.1-beta.3", "middlewares": "v1.2.0"},
			keeps: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := "before\n\n:::gothic " + tt.spec + "\nsliced content\n:::\n\nafter\n"
			got, err := Render(body, tt.pins)
			if err != nil {
				t.Fatalf("Render: %v", err)
			}
			want := "before\n\nsliced content\n\nafter\n"
			if !tt.keeps {
				want = "before\n\nafter\n"
			}
			if got != want {
				t.Errorf("Render = %q, want %q", got, want)
			}
		})
	}
}

func TestRenderEmptyPinMatrixServesEveryBlock(t *testing.T) {
	body := "before\n\n:::gothic core@>=2.0.0\nsliced content\n:::\n\nafter\n"
	got, err := Render(body, nil)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	// No pins observed: nothing can be disqualified, so the block renders.
	want := "before\n\nsliced content\n\nafter\n"
	if got != want {
		t.Errorf("Render = %q, want %q", got, want)
	}
}

func TestRenderMalformedFencesAreErrors(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "opener without a spec", body: ":::gothic\ncontent\n:::\n"},
		{name: "spec without an operator", body: ":::gothic core@1.0.0\ncontent\n:::\n"},
		{name: "spec with invalid semver", body: ":::gothic core@>=banana\ncontent\n:::\n"},
		{name: "block never closed", body: ":::gothic core@>=1.0.0\ncontent\n"},
		{name: "nested opener", body: ":::gothic core@>=1.0.0\n:::gothic core@>=1.0.0\n:::\n:::\n"},
		{name: "stray closer", body: "text\n:::\nmore\n"},
		{name: "stray fence shape", body: "a\n::: foo\nb\n"},
		{name: "double-colon typo", body: "a\n::\nb\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Render(tt.body, map[string]string{"core": "v1.6.0"}); err == nil {
				t.Errorf("Render(%q) = nil error, want a block-syntax error", tt.body)
			}
		})
	}
}

func TestRenderNonFenceColonsAreContent(t *testing.T) {
	body := "the token :::gothiclike is plain text\nand so is a::b\n"
	got, err := Render(body, map[string]string{"core": "v1.6.0"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if got != body {
		t.Errorf("Render = %q, want the body unchanged %q", got, body)
	}
}

func TestRenderPreservesTrailingNewline(t *testing.T) {
	body := ":::gothic core@>=1.0.0\ncontent\n:::"
	got, err := Render(body, map[string]string{"core": "v1.6.0"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if got != "content" {
		t.Errorf("Render = %q, want %q (no trailing newline added)", got, "content")
	}
}

func TestRenderIsDeterministic(t *testing.T) {
	body := "a\n\n:::gothic core@>=1.0.0\ncontent\n:::\n\nb\n"
	pins := map[string]string{"core": "v1.6.0"}
	first, err := Render(body, pins)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	second, err := Render(body, pins)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if first != second {
		t.Errorf("Render is not deterministic: %q vs %q", first, second)
	}
}

// TestEmbeddedBodiesVersionBlocks pins the current corpus shape: the
// CSS Modules feature content is version-gated behind components/middlewares
// >= v1.4.0-beta.1. Rendering with older pins drops those blocks; rendering
// with the beta pins (or an empty pin matrix) includes them.
func TestEmbeddedBodiesVersionBlocks(t *testing.T) {
	wantBlocks := map[string]int{
		"gothic-config-deploy": 5,
		"gothic-dev-mcp":       6,
		"gothic-engine":        4,
		"gothic-pages":         11,
		"gothic-philosophy":    6,
		"gothic-seo-geo":       0,
	}
	betaPins := map[string]string{
		"core":        "v1.7.0",
		"components":  "v1.4.0-beta.1",
		"middlewares": "v1.4.0-beta.1",
	}
	for _, name := range allNames {
		sk := embedded[name]
		blocks, err := scanVersionBlocks(strings.Split(sk.body, "\n"))
		if err != nil {
			t.Errorf("skill %q: body has a malformed version block: %v", name, err)
			continue
		}
		if len(blocks) != wantBlocks[name] {
			t.Errorf("skill %q: body carries %d version blocks, want %d", name, len(blocks), wantBlocks[name])
		}
		oldRendered, err := Render(sk.body, fullPins)
		if err != nil {
			t.Errorf("skill %q: Render(old pins) failed: %v", name, err)
			continue
		}
		newRendered, err := Render(sk.body, betaPins)
		if err != nil {
			t.Errorf("skill %q: Render(beta pins) failed: %v", name, err)
			continue
		}
		baseline, err := Render(sk.body, nil)
		if err != nil {
			t.Errorf("skill %q: Render(nil pins) failed: %v", name, err)
			continue
		}
		if len(blocks) == 0 {
			for _, got := range []string{oldRendered, newRendered, baseline} {
				if got != sk.body {
					t.Errorf("skill %q: Render changed a block-free body", name)
				}
			}
			continue
		}
		if oldRendered == sk.body || strings.Contains(oldRendered, "CSSModule") {
			t.Errorf("skill %q: old pins should drop the CSS Modules blocks", name)
		}
		if newRendered == sk.body || !strings.Contains(newRendered, "CSSModule") {
			t.Errorf("skill %q: beta pins should render the CSS Modules blocks", name)
		}
		if baseline == sk.body || !strings.Contains(baseline, "CSSModule") {
			t.Errorf("skill %q: empty pin matrix should render every block (baseline)", name)
		}
	}
}

func TestSetPinsReturnsCopy(t *testing.T) {
	original := map[string]string{"core": "v1.6.0"}
	set := New(original)
	// The Set is immune to later mutation of the caller's map.
	original["core"] = "v2.0.0"
	pins := set.Pins()
	if pins["core"] != "v1.6.0" {
		t.Errorf("Pins()[core] = %q, want v1.6.0 (the built-with matrix)", pins["core"])
	}
	// Mutating the returned copy never reaches the Set.
	pins["core"] = "v9.9.9"
	if got := set.Pins()["core"]; got != "v1.6.0" {
		t.Errorf("Pins()[core] = %q after mutating a previous copy, want v1.6.0", got)
	}
	if got := New(nil).Pins(); got == nil || len(got) != 0 {
		t.Errorf("New(nil).Pins() = %v, want a non-nil empty map", got)
	}
}
