package cssmodules

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	tparse "github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/css"
)

// Warning is a non-fatal build diagnostic (also exported to the MCP surface
// through .gothicCli/css-warnings.json and BuildResult.Warnings).
type Warning struct {
	Kind     string   `json:"kind"`
	Severity string   `json:"severity"`
	File     string   `json:"file"`
	Line     int      `json:"line,omitempty"`
	Class    string   `json:"class,omitempty"`
	Modules  []string `json:"modules,omitempty"`
	Message  string   `json:"message"`
	Fix      string   `json:"fix,omitempty"`
}

// extractPlainClasses returns every class selector (.foo) in a plain CSS
// module. Pseudo-class arguments (:not(.x)) and attribute strings are handled
// by the tokenizer, so only real class tokens are collected.
func extractPlainClasses(src []byte) map[string]bool {
	classes := map[string]bool{}
	p := css.NewParser(tparse.NewInput(bytes.NewReader(src)), false)
	for {
		gt, _, _ := p.Next()
		if gt == css.ErrorGrammar {
			break
		}
		if gt != css.BeginRulesetGrammar {
			continue
		}
		toks := p.Values()
		for i := 0; i < len(toks); i++ {
			if toks[i].TokenType == css.DelimToken && string(toks[i].Data) == "." &&
				i+1 < len(toks) && toks[i+1].TokenType == css.IdentToken {
				classes[string(toks[i+1].Data)] = true
				i++
			}
		}
	}
	return classes
}

var templFuncRe = regexp.MustCompile(`(?m)^\s*templ\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
var templRefRe = regexp.MustCompile(`@(?:[A-Za-z_][A-Za-z0-9_]*\.)?([A-Za-z_][A-Za-z0-9_]*)\s*\(`)

// computeCollisionWarnings detects the same class name defined by two plain
// CSS modules that are (heuristically) loaded together by the same template
// tree: direct CSSModule() calls in the file, its layout, and referenced
// templ components. It only warns — CSS still builds and the cascade decides.
func computeCollisionWarnings(rootAbs, contentAbs, srcCSSDir string, sources []sourceFile, globalEntry string) ([]Warning, error) {
	// Plain module class tables (scoped *.module.css files never collide).
	moduleClasses := map[string]map[string]bool{}
	for _, s := range sources {
		if s.key == globalEntry || strings.HasSuffix(s.key, ".module.css") {
			continue
		}
		moduleClasses[s.key] = extractPlainClasses(s.data)
	}
	if len(moduleClasses) == 0 {
		return nil, nil
	}

	var paths []string
	err := filepath.WalkDir(contentAbs, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".templ") {
			paths = append(paths, p)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("cssmodules: scanning templates for collisions: %w", err)
	}
	sort.Strings(paths)

	type templateInfo struct {
		rel     string
		lines   []string
		modules []string
		refs    []string
	}
	infos := map[string]*templateInfo{}
	funcToFile := map[string][]string{}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("cssmodules: reading %s: %w", p, err)
		}
		rel, err := filepath.Rel(rootAbs, p)
		if err != nil {
			rel = p
		}
		rel = filepath.ToSlash(rel)
		info := &templateInfo{rel: rel, lines: strings.Split(string(data), "\n")}
		for _, m := range cssModuleCallRe.FindAllStringSubmatch(string(data), -1) {
			key := normalizeRefName(m[1])
			if _, ok := moduleClasses[key]; ok {
				info.modules = appendUnique(info.modules, key)
			}
		}
		for _, m := range templRefRe.FindAllStringSubmatch(string(data), -1) {
			info.refs = appendUnique(info.refs, m[1])
		}
		for _, m := range templFuncRe.FindAllStringSubmatch(string(data), -1) {
			funcToFile[m[1]] = appendUnique(funcToFile[m[1]], rel)
		}
		infos[rel] = info
	}
	_ = srcCSSDir

	memo := map[string][]string{}
	visiting := map[string]bool{}
	var modulesFor func(rel string) []string
	modulesFor = func(rel string) []string {
		if v, ok := memo[rel]; ok {
			return v
		}
		info := infos[rel]
		if info == nil || visiting[rel] {
			return nil
		}
		visiting[rel] = true
		out := append([]string(nil), info.modules...)
		for _, ref := range info.refs {
			for _, target := range funcToFile[ref] {
				for _, m := range modulesFor(target) {
					out = appendUnique(out, m)
				}
			}
		}
		delete(visiting, rel)
		sort.Strings(out)
		memo[rel] = out
		return out
	}

	var warnings []Warning
	seen := map[string]bool{}
	for _, p := range paths {
		rel, err := filepath.Rel(rootAbs, p)
		if err != nil {
			rel = p
		}
		rel = filepath.ToSlash(rel)
		info := infos[rel]
		if info == nil {
			continue
		}
		mods := modulesFor(rel)
		if len(mods) < 2 {
			continue
		}
		// class -> modules that define it
		owners := map[string][]string{}
		for _, mod := range mods {
			for class := range moduleClasses[mod] {
				owners[class] = append(owners[class], mod)
			}
		}
		var classes []string
		for class, list := range owners {
			if len(list) > 1 {
				classes = append(classes, class)
			}
		}
		sort.Strings(classes)
		for _, class := range classes {
			list := append([]string(nil), owners[class]...)
			sort.Strings(list)
			key := rel + "\x00" + class + "\x00" + strings.Join(list, ",")
			if seen[key] {
				continue
			}
			seen[key] = true
			line := 0
			for i, l := range info.lines {
				if strings.Contains(l, "CSSModule(") {
					line = i + 1
					break
				}
			}
			warnings = append(warnings, Warning{
				Kind:     "css-class-collision",
				Severity: "warning",
				File:     rel,
				Line:     line,
				Class:    class,
				Modules:  list,
				Message: fmt.Sprintf(
					"CSS class %q is defined in %d modules loaded together by %s (%s); the last loaded stylesheet wins",
					class, len(list), rel, strings.Join(list, ", "),
				),
				Fix: "rename the class in one of the modules (for example prefix it with the component or page name) or move it to a *.module.css file for automatic scoping",
			})
		}
	}
	sort.Slice(warnings, func(i, j int) bool {
		if warnings[i].File != warnings[j].File {
			return warnings[i].File < warnings[j].File
		}
		return warnings[i].Class < warnings[j].Class
	})
	return warnings, nil
}

func appendUnique(list []string, item string) []string {
	for _, v := range list {
		if v == item {
			return list
		}
	}
	return append(list, item)
}
