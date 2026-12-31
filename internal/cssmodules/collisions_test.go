package cssmodules

import (
	"strings"
	"testing"
)

func collisionProject(t *testing.T, root string) {
	t.Helper()
	writeFile(t, root, "src/css/app.css", "@tailwind utilities;\n")
	writeFile(t, root, "src/css/pages/a.css", ".shared { color: red; }\n.a-only { color: red; }\n")
	writeFile(t, root, "src/css/pages/b.css", ".shared { color: blue; }\n.b-only { color: blue; }\n")
}

func TestCollisionWarningsDirectModules(t *testing.T) {
	root := t.TempDir()
	collisionProject(t, root)
	writeFile(t, root, "src/pages/collide.templ", `package pages

import gothicComponents "github.com/gothicframework/components"

var CollideConfig = routes.RouteConfig[any]{Type: routes.STATIC}

templ Collide(props any) {
	@gothicComponents.CSSModule("pages/a.css")
	@gothicComponents.CSSModule("pages/b.css")
	<h1 class="shared">colide</h1>
}
`)
	f := &fakeTailwind{root: root}
	res, err := Build(opts(root, f))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(res.Warnings) != 1 {
		t.Fatalf("expected 1 warning, got %+v", res.Warnings)
	}
	w := res.Warnings[0]
	if w.Kind != "css-class-collision" || w.Class != "shared" || w.File != "src/pages/collide.templ" {
		t.Errorf("unexpected warning: %+v", w)
	}
	if len(w.Modules) != 2 || w.Modules[0] != "pages/a.css" || w.Modules[1] != "pages/b.css" {
		t.Errorf("warning should name both modules sorted, got %v", w.Modules)
	}
	if w.Message == "" || w.Fix == "" || w.Severity != "warning" {
		t.Errorf("warning needs message/fix/severity: %+v", w)
	}
	if w.Line == 0 {
		t.Errorf("warning should point to the CSSModule line")
	}

	raw := readFile(t, root, ".gothicCli/css-warnings.json")
	if !strings.Contains(raw, `"kind": "css-class-collision"`) || !strings.Contains(raw, `"class": "shared"`) {
		t.Errorf("warnings JSON malformed:\n%s", raw)
	}

	// Build still succeeds and CSS is produced (warning, not error).
	if !fileExists(root+"/public/css/pages/a.css") || !fileExists(root+"/public/css/pages/b.css") {
		t.Errorf("warning must not block the build")
	}
}

func TestCollisionWarningsThroughLayoutAndComponent(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "src/css/app.css", "@tailwind utilities;\n")
	writeFile(t, root, "src/css/shared/base.css", ".shell { padding: 0; }\n")
	writeFile(t, root, "src/css/pages/a.css", ".title { color: red; }\n")
	writeFile(t, root, "src/css/components/badge.css", ".title { color: blue; }\n")
	writeFile(t, root, "src/layouts/layout.templ", `package layouts

import gothicComponents "github.com/gothicframework/components"

templ PageLayout() {
	@gothicComponents.CSSModule("shared/base.css")
	<div>{ children... }</div>
}
`)
	writeFile(t, root, "src/components/badge.templ", `package components

import gothicComponents "github.com/gothicframework/components"

templ Badge() {
	@gothicComponents.CSSModule("components/badge.css")
	<span class="title">badge</span>
}
`)
	writeFile(t, root, "src/pages/home.templ", `package pages

import (
	"example/src/components"
	"example/src/layouts"
	gothicComponents "github.com/gothicframework/components"
)

templ Home() {
	@layouts.PageLayout() {
		@gothicComponents.CSSModule("pages/a.css")
		@components.Badge()
		<h1 class="title">home</h1>
	}
}
`)
	f := &fakeTailwind{root: root}
	res, err := Build(opts(root, f))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	var found bool
	for _, w := range res.Warnings {
		if w.Class == "title" && w.File == "src/pages/home.templ" {
			found = true
			if len(w.Modules) != 2 || w.Modules[0] != "components/badge.css" || w.Modules[1] != "pages/a.css" {
				t.Errorf("expected modules badge.css + a.css, got %v", w.Modules)
			}
		}
	}
	if !found {
		t.Errorf("expected collision warning on the page through layout/component refs, got %+v", res.Warnings)
	}
}

func TestNoCollisionAcrossSeparatePagesOrScopedModules(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "src/css/app.css", "@tailwind utilities;\n")
	writeFile(t, root, "src/css/pages/a.css", ".shared { color: red; }\n")
	writeFile(t, root, "src/css/pages/b.css", ".shared { color: blue; }\n")
	writeFile(t, root, "src/pages/pa.templ", `package pages

import gothicComponents "github.com/gothicframework/components"

templ Pa() {
	@gothicComponents.CSSModule("pages/a.css")
	<div class="shared"></div>
}
`)
	writeFile(t, root, "src/pages/pb.templ", `package pages

import gothicComponents "github.com/gothicframework/components"

templ Pb() {
	@gothicComponents.CSSModule("pages/b.css")
	<div class="shared"></div>
}
`)
	f := &fakeTailwind{root: root}
	res, err := Build(opts(root, f))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("separate pages should not warn: %+v", res.Warnings)
	}

	// Same class in two scoped *.module.css files loaded together: no warning.
	writeFile(t, root, "src/css/pages/s1.module.css", ".title { color: red; }\n")
	writeFile(t, root, "src/css/pages/s2.module.css", ".title { color: blue; }\n")
	writeFile(t, root, "src/pages/ps.templ", `package pages

import gothicComponents "github.com/gothicframework/components"

templ Ps() {
	@gothicComponents.CSSModule("pages/s1.module.css")
	@gothicComponents.CSSModule("pages/s2.module.css")
	<div class={ gothicComponents.CSSClass("pages/s1.module.css", "title") }></div>
}
`)
	res2, err := Build(opts(root, f))
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Warnings) != 0 {
		t.Errorf("scoped modules must not collide: %+v", res2.Warnings)
	}

	// Empty warnings file still written for the MCP consumer.
	raw := readFile(t, root, ".gothicCli/css-warnings.json")
	if !strings.Contains(raw, `"warnings": []`) {
		t.Errorf("empty warnings JSON should still be written:\n%s", raw)
	}
}
