package cssmodules

import "testing"

func TestNeedsTailwindDetection(t *testing.T) {
	cases := []struct {
		name string
		src  string
		need bool
	}{
		{"plain css", `.a { color: red; } @media (min-width: 700px) { .b { color: blue; } }`, false},
		{"keyframes and vars", `:root { --x: 1px; } @keyframes spin { from { opacity: 0 } to { opacity: 1 } } .a { animation: spin 1s; }`, false},
		{"native custom layer", `@layer typography { .a { color: red; } }`, false},
		{"apply", `.a { @apply p-4; }`, true},
		{"tailwind directive", `@tailwind utilities;`, true},
		{"screen", `@screen md { .a { color: red; } }`, true},
		{"responsive", `@responsive { .a { color: red; } }`, true},
		{"theme function", `.a { padding: theme(spacing.4); }`, true},
		{"config function", `.a { color: config(theme.colors.red.500); }`, true},
		{"import", `@import "./base.css"; .a { color: red; }`, true},
		{"tailwind layer utilities", `@layer utilities { .a { color: red; } }`, true},
		{"tailwind layer components", `@layer components { .a { color: red; } }`, true},
		{"tailwind layer base", `@layer base { .a { color: red; } }`, true},
		{"string with apply/theme is plain", `.a::after { content: "@apply theme(spacing.4) @tailwind"; }`, false},
		{"comment with apply is plain", `/* @apply p-4; theme(x) */ .a { color: red; }`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, reason := needsTailwind([]byte(tc.src))
			if got != tc.need {
				t.Fatalf("needsTailwind(%q) = %v (%s), want %v", tc.src, got, reason, tc.need)
			}
		})
	}
}

func TestFastBuildCSSMinifiesAndKeepsRules(t *testing.T) {
	out, err := fastBuildCSS([]byte("/* comment */\n.a {\n  color: red;\n  padding: 1rem 2rem;\n}\n@media (min-width: 700px) {\n  .a { color: blue; }\n}\n"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if len(out) == 0 || len(out) >= len("/* comment */\n.a {\n  color: red;\n  padding: 1rem 2rem;\n}\n@media (min-width: 700px) {\n  .a { color: blue; }\n}\n") {
		t.Errorf("expected minified output smaller than input, got %q", s)
	}
	for _, want := range []string{".a{color:red", "padding:1rem 2rem", "@media(min-width:700px)"} {
		if !contains(s, want) {
			t.Errorf("minified css missing %q: %s", want, s)
		}
	}
}
