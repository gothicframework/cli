package cssmodules

import (
	"strings"
	"testing"
)

func mustScope(t *testing.T, src string) *ScopedModule {
	t.Helper()
	m, err := scopeModule("src/css/pages/scoped.module.css", "pages/scoped.module.css", []byte(src))
	if err != nil {
		t.Fatalf("scopeModule: %v", err)
	}
	return m
}

func TestScopedIdentDeterministicAndPathSensitive(t *testing.T) {
	a := scopedIdent("pages/scoped.module.css", "scoped", "hero")
	b := scopedIdent("pages/scoped.module.css", "scoped", "hero")
	c := scopedIdent("other/scoped.module.css", "scoped", "hero")
	if a != b {
		t.Fatalf("same input produced different names: %s vs %s", a, b)
	}
	if !strings.HasPrefix(a, "scoped_hero__") || len(a) != len("scoped_hero__")+8 {
		t.Fatalf("unexpected scoped name %q", a)
	}
	if a == c {
		t.Fatalf("same file base in different directories collided: %s", a)
	}
}

func TestScopeSelectorsAndGlobalEscape(t *testing.T) {
	m := mustScope(t, `
.hero-title { font-size: 2rem; }
.hero[data-x="a"] > .hero-title:hover, :global(.lib-card) .title { color: red; }
.title :global .inner .deeper { color: blue; }
.x, .y { color: pink; }
@media (min-width: 700px) { .hero { padding: 1rem; } }
`)
	hero := scopedIdent("pages/scoped.module.css", "scoped", "hero")
	title := scopedIdent("pages/scoped.module.css", "scoped", "title")
	heroTitle := scopedIdent("pages/scoped.module.css", "scoped", "hero-title")
	for _, want := range []string{
		"." + heroTitle + " {",
		"." + hero + `[data-x="a"]>.` + heroTitle + ":hover",
		".lib-card ." + title,
		"." + title + " .inner .deeper",
		"@media (min-width:700px) {",
	} {
		if !strings.Contains(m.CSS, want) {
			t.Errorf("scoped CSS missing %q\n%s", want, m.CSS)
		}
	}
	if _, ok := m.Classes["lib-card"]; ok {
		t.Errorf("global class .lib-card must not be exported")
	}
	if _, ok := m.Classes["inner"]; ok {
		t.Errorf("global switch class .inner must not be exported")
	}
}

func TestScopeKeyframesRewrittenEvenWhenDeclaredLater(t *testing.T) {
	m := mustScope(t, `
.a { animation: rise 1s infinite; }
.b { animation-name: rise, pulse; }
@keyframes rise { from { opacity: 0 } to { opacity: 1 } }
@keyframes :global(pulse) { from { opacity: 1 } to { opacity: .5 } }
`)
	rise := scopedIdent("pages/scoped.module.css", "scoped", "rise")
	if !strings.Contains(m.CSS, "@keyframes "+rise+" {") {
		t.Errorf("keyframes not scoped:\n%s", m.CSS)
	}
	if !strings.Contains(m.CSS, "@keyframes pulse {") {
		t.Errorf("global keyframes should stay untouched:\n%s", m.CSS)
	}
	if !strings.Contains(m.CSS, "animation:"+rise+" 1s infinite;") {
		t.Errorf("animation shorthand not rewritten:\n%s", m.CSS)
	}
	if !strings.Contains(m.CSS, "animation-name:"+rise+",pulse;") {
		t.Errorf("animation-name not rewritten:\n%s", m.CSS)
	}
}

func TestScopeComposesErrors(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"complex selector", ".a .b { composes: c; }\n.c {}", "single local class"},
		{"empty", ".a { composes: ; }", "one or more class names"},
		{"bad source", ".a { composes: b from nope; }", "expected a quoted path or global"},
		{"import", `@import "./x.css"; .a {}`, "@import is not supported"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := scopeModule("src/css/pages/scoped.module.css", "pages/scoped.module.css", []byte(tc.src))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestScopeKeepsApplyForTailwind(t *testing.T) {
	m := mustScope(t, ".card { @apply p-4 rounded-xl; color: red; }\n")
	if !strings.Contains(m.CSS, "@apply p-4 rounded-xl;") {
		t.Errorf("@apply must pass through to the Tailwind step:\n%s", m.CSS)
	}
}
