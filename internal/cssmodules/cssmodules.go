// Package cssmodules implements the file-level CSS modules build stage:
//
//   - discover every *.css under src/css/ recursively;
//   - src/css/app.css is the global Tailwind entry -> public/styles.css;
//   - every other file is a CSS module -> public/css/<relative path>;
//   - compile each unit through Tailwind only when its input hash changed
//     (.gothicCli/css-cache.json, the same idea as the WASM cache);
//   - emit the content-hashed public URL of each module into
//     css_modules_gen.go, which registers the manifest for
//     gothicComponents.CSSModule(name) at init time.
package cssmodules

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const cacheSchemaVersion = 1

// Options configures a build run. Zero values fall back to the Gothic
// defaults so the common call is just cssmodules.Build(cssmodules.Options{
// Root: ".", Tailwind: runner}).
type Options struct {
	Root                string // project root (default ".")
	SrcCSSDir           string // default "src/css"
	ContentDir          string // default "src" (scanned by Tailwind for classes)
	PublicDir           string // default "public"
	CacheFile           string // default ".gothicCli/css-cache.json"
	ManifestFile        string // default "css_modules_gen.go"
	ManifestPackage     string // default "main"
	ManifestImport      string // default "github.com/gothicframework/components"
	ManifestSetter      string // default "SetCSSModuleManifest"
	ManifestClassSetter string // default "SetCSSClassManifest"
	WarningsFile        string // default ".gothicCli/css-warnings.json"
	SkipGlobal          bool   // only compile modules + manifest (leave public/styles.css to the caller)
	GlobalEntry         string // default "app.css" (relative to SrcCSSDir)
	ConfigFile          string // default "tailwind.config.js"
	TailwindVersion     string // default "v3.4.14"; folded into every input hash
	// Tailwind compiles inputAbs into outputAbs (for example
	// `tailwindcss -i <in> -o <out> --minify`). Required.
	Tailwind func(inputAbs, outputAbs string) error
}

// UnitResult is the outcome for one CSS unit (the global stylesheet or one
// module).
type UnitResult struct {
	Key       string // "app.css" for the global unit, else the module key (e.g. "pages/home.css")
	Kind      string // "global" or "module"
	Src       string // project-relative source path (slash separated)
	Out       string // project-relative output path (slash separated)
	URL       string // public URL; modules carry ?v=<hash>
	Hash      string // output content hash (16 hex chars)
	Bytes     int64
	Rebuilt   bool
	UpToDate  bool
	InputHash string
	Engine    string // "tailwind" or "go" (plain CSS fast path)
}

// Result reports what Build did.
type Result struct {
	Units            []UnitResult
	ManifestPath     string // project-relative generated manifest, "" when no modules exist
	ManifestChanged  bool
	Pruned           []string // stale output files removed
	ScopedClassCount int
	Warnings         []Warning
}

type cacheFile struct {
	Version int                   `json:"version"`
	Units   map[string]cacheEntry `json:"units"`
}

type cacheEntry struct {
	Src    string `json:"src"`
	Out    string `json:"out"`
	Input  string `json:"input"`
	Output string `json:"output"`
	Stage  string `json:"stage,omitempty"` // generated scoped CSS input for *.module.css
}

type sourceFile struct {
	key    string // path relative to src/css (slash)
	relSrc string // path relative to project root (slash)
	absSrc string
	data   []byte
}

type unit struct {
	sourceFile
	kind       string // "global", "module" or "scoped"
	relOut     string
	absOut     string
	tailwindIn string // absolute input handed to Tailwind (staging file for scoped modules)
	stageRel   string // project-relative staging file for scoped modules
	scopedCSS  []byte
	engine     string // "tailwind" or "go"
	fastInput  []byte // input for the Go minifier path
	inputHash  string
	urlPrefix  string
}

func (u unit) isModule() bool { return u.kind != "global" }

// Build runs the CSS modules stage. Unchanged units are skipped using the
// input-hash cache; only changed files invoke the Tailwind runner.
func Build(opts Options) (*Result, error) {
	if opts.Tailwind == nil {
		return nil, errors.New("cssmodules: Tailwind runner is required")
	}
	root := opts.Root
	if root == "" {
		root = "."
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("cssmodules: resolving root: %w", err)
	}
	srcCSSDir := defaultStr(opts.SrcCSSDir, "src/css")
	contentDir := defaultStr(opts.ContentDir, "src")
	publicDir := defaultStr(opts.PublicDir, "public")
	cacheFileRel := defaultStr(opts.CacheFile, ".gothicCli/css-cache.json")
	manifestFileRel := defaultStr(opts.ManifestFile, "css_modules_gen.go")
	manifestPackage := defaultStr(opts.ManifestPackage, "main")
	manifestImport := defaultStr(opts.ManifestImport, "github.com/gothicframework/components")
	manifestSetter := defaultStr(opts.ManifestSetter, "SetCSSModuleManifest")
	manifestClassSetter := defaultStr(opts.ManifestClassSetter, "SetCSSClassManifest")
	warningsFileRel := defaultStr(opts.WarningsFile, ".gothicCli/css-warnings.json")
	globalEntry := defaultStr(opts.GlobalEntry, "app.css")
	configFileRel := defaultStr(opts.ConfigFile, "tailwind.config.js")
	tailwindVersion := defaultStr(opts.TailwindVersion, "v3.4.14")

	cssAbs := filepath.Join(absRoot, filepath.FromSlash(srcCSSDir))
	if st, err := os.Stat(cssAbs); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("cssmodules: styles directory %q not found under %s", srcCSSDir, absRoot)
	}

	// ── discover every *.css under src/css recursively ───────────────────
	var sources []sourceFile
	err = filepath.WalkDir(cssAbs, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil // never follow symlinks out of the project tree
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".css") {
			return nil
		}
		relKey, err := filepath.Rel(cssAbs, p)
		if err != nil {
			return err
		}
		relSrc, err := filepath.Rel(absRoot, p)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return fmt.Errorf("reading %s: %w", relSrc, err)
		}
		sources = append(sources, sourceFile{
			key:    filepath.ToSlash(relKey),
			relSrc: filepath.ToSlash(relSrc),
			absSrc: p,
			data:   data,
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("cssmodules: scanning %s: %w", srcCSSDir, err)
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].key < sources[j].key })
	for _, s := range sources {
		if !validModuleKey(s.key) {
			return nil, fmt.Errorf("cssmodules: %s: unsupported character in CSS path (use letters, digits, '.', '_', '-', '/'; no spaces, '#', '?', percent or quotes)", s.relSrc)
		}
	}

	foundGlobal := false
	for _, s := range sources {
		if s.key == globalEntry {
			foundGlobal = true
			break
		}
	}
	if !foundGlobal {
		return nil, fmt.Errorf("cssmodules: global stylesheet %s not found under %s", globalEntry, srcCSSDir)
	}

	// CSS modules never carry @tailwind directives: the global app.css owns
	// the Tailwind entry layers; modules use @apply or plain CSS.
	for _, s := range sources {
		if s.key == globalEntry {
			continue
		}
		if off, ok := findTailwindDirective(s.data); ok {
			line := 1 + bytes.Count(s.data[:off], []byte("\n"))
			return nil, fmt.Errorf(
				"cssmodules: %s:%d: @tailwind directives belong only in the global stylesheet %s/%s; use @apply or plain CSS in CSS modules",
				s.relSrc, line, srcCSSDir, globalEntry,
			)
		}
	}

	// *.module.css files additionally get class scoping (CSS Modules): local
	// classes and @keyframes are hashed, :global escapes, composes resolves.
	scopedMods, err := scopeModules(sources, srcCSSDir)
	if err != nil {
		return nil, err
	}

	// Literal CSSModule("...") / CSSClass("...", "...") calls in .templ files
	// are validated here so typos fail the build with file:line.
	if err := validateTemplateCSSRefs(absRoot, filepath.Join(absRoot, filepath.FromSlash(contentDir)), srcCSSDir, sources, scopedMods, globalEntry); err != nil {
		return nil, err
	}

	// Plain modules can define the same class name; warn when two modules that
	// land on the same template tree collide (scoped *.module.css never do).
	warnings, err := computeCollisionWarnings(absRoot, filepath.Join(absRoot, filepath.FromSlash(contentDir)), srcCSSDir, sources, globalEntry)
	if err != nil {
		return nil, err
	}

	// ── fingerprints ─────────────────────────────────────────────────────
	configHash := hashHex([]byte("<no-tailwind-config>"))
	if raw, err := os.ReadFile(filepath.Join(absRoot, filepath.FromSlash(configFileRel))); err == nil {
		configHash = hashHex(raw)
	}
	toolprint := "gothic-cssmodules-v3\x00" + scopeVersion + "\x00tailwind=" + tailwindVersion
	contentHash, err := hashContentSources(filepath.Join(absRoot, filepath.FromSlash(contentDir)))
	if err != nil {
		return nil, fmt.Errorf("cssmodules: hashing %s: %w", contentDir, err)
	}
	allCSSHash := hashAllCSS(sources)
	urlBase := "/" + strings.Trim(publicDir, "/")

	var units []unit
	var modules []unit
	for _, s := range sources {
		if s.key == globalEntry {
			if opts.SkipGlobal {
				continue
			}
			u := unit{sourceFile: s, kind: "global"}
			u.relOut = path.Join(publicDir, "styles.css")
			u.absOut = filepath.Join(absRoot, filepath.FromSlash(u.relOut))
			u.tailwindIn = s.absSrc
			u.engine = "tailwind"
			u.inputHash = globalInputHash(s.data, configHash, toolprint, contentHash, hasImport(s.data), allCSSHash)
			u.urlPrefix = urlBase + "/styles.css"
			units = append(units, u)
			continue
		}
		u := unit{sourceFile: s, kind: "module"}
		u.relOut = path.Join(publicDir, "css", s.key)
		u.absOut = filepath.Join(absRoot, filepath.FromSlash(u.relOut))
		inputData := s.data
		if sm, scoped := scopedMods[s.key]; scoped {
			u.kind = "scoped"
			u.scopedCSS = []byte(sm.CSS)
			inputData = u.scopedCSS
		}
		if need, _ := needsTailwind(inputData); need {
			u.engine = "tailwind"
			if u.kind == "scoped" {
				u.stageRel = path.Join(".gothicCli", "css", "scoped", s.key)
				u.tailwindIn = filepath.Join(absRoot, filepath.FromSlash(u.stageRel))
			} else {
				u.tailwindIn = s.absSrc
			}
		} else {
			// Plain CSS fast path: minified in Go, no Tailwind process.
			u.engine = "go"
			u.fastInput = inputData
		}
		u.inputHash = moduleInputHash(u.kind+"-"+u.engine, inputData, configHash, toolprint, hasImport(s.data), allCSSHash)
		u.urlPrefix = urlBase + "/css/" + s.key
		units = append(units, u)
		modules = append(modules, u)
	}
	// Global first, then modules by key (sources are already key-sorted).
	sort.SliceStable(units, func(i, j int) bool {
		if units[i].kind != units[j].kind {
			return units[i].kind == "global"
		}
		return units[i].key < units[j].key
	})

	// ── load cache ───────────────────────────────────────────────────────
	cacheAbs := filepath.Join(absRoot, filepath.FromSlash(cacheFileRel))
	oldCache := cacheFile{Version: cacheSchemaVersion, Units: map[string]cacheEntry{}}
	if raw, err := os.ReadFile(cacheAbs); err == nil {
		var c cacheFile
		if json.Unmarshal(raw, &c) == nil && c.Version == cacheSchemaVersion && c.Units != nil {
			oldCache = c
		}
	}
	// Never trust cache fields blindly: an entry must point inside the managed
	// output/staging directories and carry well-formed hex hashes.
	validated := cacheFile{Version: cacheSchemaVersion, Units: map[string]cacheEntry{}}
	cssOutDir := path.Join(publicDir, "css")
	for key, entry := range oldCache.Units {
		if !validModuleKey(key) {
			continue
		}
		if !isHex(entry.Input, 64) || !isHex(entry.Output, 16) {
			continue
		}
		if !isUnder(entry.Out, cssOutDir) && entry.Out != path.Join(publicDir, "styles.css") {
			continue
		}
		if entry.Stage != "" && !isUnder(entry.Stage, ".gothicCli/css/scoped") {
			continue
		}
		validated.Units[key] = entry
	}
	oldCache = validated
	newCache := cacheFile{Version: cacheSchemaVersion, Units: map[string]cacheEntry{}}

	if opts.SkipGlobal {
		if prev, ok := oldCache.Units[globalEntry]; ok {
			newCache.Units[globalEntry] = prev
		}
	}

	// ── compile / reuse each unit ────────────────────────────────────────
	result := &Result{}
	for _, u := range units {
		prev, hasPrev := oldCache.Units[u.key]
		hit := hasPrev &&
			prev.Src == u.relSrc &&
			prev.Out == u.relOut &&
			prev.Input == u.inputHash &&
			prev.Output != "" &&
			fileExists(u.absOut)

		var outHash string
		if hit {
			outHash = prev.Output
		} else {
			if err := os.MkdirAll(filepath.Dir(u.absOut), 0o755); err != nil {
				return nil, fmt.Errorf("cssmodules: creating output directory for %s: %w", u.relOut, err)
			}
			if u.engine == "go" {
				outBytes, err := fastBuildCSS(u.fastInput)
				if err != nil {
					return nil, fmt.Errorf("cssmodules: minifying %s: %w", u.relSrc, err)
				}
				if _, err := writeIfChanged(u.absOut, outBytes); err != nil {
					return nil, fmt.Errorf("cssmodules: writing %s: %w", u.relOut, err)
				}
				outHash = hash16(outBytes)
			} else {
				tailwindInput := u.tailwindIn
				if u.kind == "scoped" {
					if err := os.MkdirAll(filepath.Dir(u.tailwindIn), 0o755); err != nil {
						return nil, fmt.Errorf("cssmodules: creating staging directory for %s: %w", u.relSrc, err)
					}
					if _, err := writeIfChanged(u.tailwindIn, u.scopedCSS); err != nil {
						return nil, fmt.Errorf("cssmodules: writing scoped input for %s: %w", u.relSrc, err)
					}
				}
				if err := opts.Tailwind(tailwindInput, u.absOut); err != nil {
					return nil, fmt.Errorf("cssmodules: compiling %s: %w", u.relSrc, err)
				}
				outBytes, err := os.ReadFile(u.absOut)
				if err != nil {
					return nil, fmt.Errorf("cssmodules: reading compiled %s: %w", u.relOut, err)
				}
				outHash = hash16(outBytes)
			}
		}
		newCache.Units[u.key] = cacheEntry{
			Src:    u.relSrc,
			Out:    u.relOut,
			Input:  u.inputHash,
			Output: outHash,
			Stage:  u.stageRel,
		}
		var size int64
		if fi, err := os.Stat(u.absOut); err == nil {
			size = fi.Size()
		}
		url := u.urlPrefix
		if u.isModule() {
			url += "?v=" + outHash
		}
		result.Units = append(result.Units, UnitResult{
			Key:       u.key,
			Kind:      u.kind,
			Src:       u.relSrc,
			Out:       u.relOut,
			URL:       url,
			Hash:      outHash,
			Bytes:     size,
			Rebuilt:   !hit,
			UpToDate:  hit,
			InputHash: u.inputHash,
			Engine:    u.engine,
		})
	}

	// ── prune stale units (removed or moved modules) ─────────────────────
	oldKeys := make([]string, 0, len(oldCache.Units))
	for k := range oldCache.Units {
		oldKeys = append(oldKeys, k)
	}
	sort.Strings(oldKeys)
	for _, k := range oldKeys {
		old := oldCache.Units[k]
		if cur, ok := newCache.Units[k]; ok && cur.Out == old.Out {
			// The output path is still current (for example a scoped module
			// moved from Tailwind to the Go fast path): keep the output, and
			// only drop a staging file that is no longer used.
			if old.Stage != "" && old.Stage != cur.Stage && isUnder(old.Stage, ".gothicCli/css/scoped") {
				stageAbs := filepath.Join(absRoot, filepath.FromSlash(old.Stage))
				if err := os.Remove(stageAbs); err == nil {
					result.Pruned = append(result.Pruned, old.Stage)
					removeEmptyParents(filepath.Dir(stageAbs), filepath.Join(absRoot, filepath.FromSlash(".gothicCli/css/scoped")))
				}
			}
			continue
		}
		if old.Stage != "" && isUnder(old.Stage, ".gothicCli/css/scoped") {
			stageAbs := filepath.Join(absRoot, filepath.FromSlash(old.Stage))
			if err := os.Remove(stageAbs); err == nil {
				result.Pruned = append(result.Pruned, old.Stage)
				removeEmptyParents(filepath.Dir(stageAbs), filepath.Join(absRoot, filepath.FromSlash(".gothicCli/css/scoped")))
			}
		}
		if !isUnder(old.Out, publicDir) {
			continue
		}
		absOld := filepath.Join(absRoot, filepath.FromSlash(old.Out))
		if err := os.Remove(absOld); err == nil {
			result.Pruned = append(result.Pruned, old.Out)
			removeEmptyParents(filepath.Dir(absOld), filepath.Join(absRoot, filepath.FromSlash(publicDir)))
		}
	}

	// ── generate the manifest consumed by gothicComponents.CSSModule ─────
	manifestAbs := filepath.Join(absRoot, filepath.FromSlash(manifestFileRel))
	if len(modules) > 0 {
		urls := map[string]string{}
		for _, r := range result.Units {
			if r.Kind == "global" {
				continue
			}
			urls[r.Key] = r.URL
		}
		classModules := map[string]map[string]string{}
		for _, r := range result.Units {
			if r.Kind != "scoped" {
				continue
			}
			sm := scopedMods[r.Key]
			if sm == nil {
				continue
			}
			values := sm.classValues()
			if len(values) > 0 {
				classModules[r.Key] = values
				result.ScopedClassCount += len(values)
			}
		}
		src, err := renderManifest(srcCSSDir, manifestPackage, manifestImport, manifestSetter, manifestClassSetter, urls, classModules)
		if err != nil {
			return nil, fmt.Errorf("cssmodules: rendering %s: %w", manifestFileRel, err)
		}
		changed, err := writeIfChanged(manifestAbs, src)
		if err != nil {
			return nil, fmt.Errorf("cssmodules: writing %s: %w", manifestFileRel, err)
		}
		result.ManifestPath = manifestFileRel
		result.ManifestChanged = changed
	} else if raw, err := os.ReadFile(manifestAbs); err == nil && bytes.HasPrefix(raw, []byte("// Code generated by gothic css")) {
		if err := os.Remove(manifestAbs); err == nil {
			result.ManifestChanged = true
		}
	}

	result.Warnings = warnings
	if warnings == nil {
		warnings = []Warning{}
	}
	warnBytes, err := json.MarshalIndent(struct {
		Version  int       `json:"version"`
		Warnings []Warning `json:"warnings"`
	}{Version: 1, Warnings: warnings}, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("cssmodules: encoding warnings: %w", err)
	}
	warnBytes = append(warnBytes, '\n')
	if _, err := writeIfChanged(filepath.Join(absRoot, filepath.FromSlash(warningsFileRel)), warnBytes); err != nil {
		return nil, fmt.Errorf("cssmodules: writing warnings: %w", err)
	}

	// ── persist cache ────────────────────────────────────────────────────
	cacheBytes, err := json.MarshalIndent(newCache, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("cssmodules: encoding cache: %w", err)
	}
	cacheBytes = append(cacheBytes, '\n')
	if _, err := writeIfChanged(cacheAbs, cacheBytes); err != nil {
		return nil, fmt.Errorf("cssmodules: writing cache: %w", err)
	}
	return result, nil
}

var cssModuleCallRe = regexp.MustCompile(`\bCSSModule\(\s*"([^"]+)"\s*\)`)
var cssClassCallRe = regexp.MustCompile(`\bCSSClass\(\s*"([^"]+)"\s*,\s*"([^"]+)"`)

// validateTemplateCSSRefs checks literal CSSModule and CSSClass calls in
// *.templ files against the discovered modules and scoped classes.
func validateTemplateCSSRefs(rootAbs, contentAbs, srcCSSDir string, sources []sourceFile, scopedMods map[string]*ScopedModule, globalEntry string) error {
	modules := map[string]bool{}
	var moduleList []string
	for _, s := range sources {
		if s.key == globalEntry {
			continue
		}
		modules[s.key] = true
		moduleList = append(moduleList, s.key)
	}
	sort.Strings(moduleList)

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
		return fmt.Errorf("cssmodules: scanning templates: %w", err)
	}
	sort.Strings(paths)
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return fmt.Errorf("cssmodules: reading %s: %w", p, err)
		}
		rel, err := filepath.Rel(rootAbs, p)
		if err != nil {
			rel = p
		}
		rel = filepath.ToSlash(rel)
		for i, line := range bytes.Split(data, []byte("\n")) {
			lineNo := i + 1
			for _, m := range cssModuleCallRe.FindAllSubmatch(line, -1) {
				key := normalizeRefName(string(m[1]))
				if !modules[key] {
					return fmt.Errorf("cssmodules: %s:%d: CSSModule(%q) references an unknown CSS module under %s (available: %s)",
						rel, lineNo, string(m[1]), srcCSSDir, joinOrNone(moduleList))
				}
			}
			for _, m := range cssClassCallRe.FindAllSubmatch(line, -1) {
				modKey := normalizeRefName(string(m[1]))
				local := string(m[2])
				sm := scopedMods[modKey]
				if sm == nil {
					var scopedKeys []string
					for k := range scopedMods {
						scopedKeys = append(scopedKeys, k)
					}
					sort.Strings(scopedKeys)
					return fmt.Errorf("cssmodules: %s:%d: CSSClass(%q, %q) requires a scoped *.module.css module (scoped modules: %s)",
						rel, lineNo, string(m[1]), local, joinOrNone(scopedKeys))
				}
				if sm.Classes[local] == nil {
					classes := make([]string, 0, len(sm.Classes))
					for k := range sm.Classes {
						classes = append(classes, k)
					}
					sort.Strings(classes)
					return fmt.Errorf("cssmodules: %s:%d: CSSClass(%q, %q): unknown class in that module (available: %s)",
						rel, lineNo, string(m[1]), local, joinOrNone(classes))
				}
			}
		}
	}
	return nil
}

func normalizeRefName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.TrimPrefix(name, "./")
	name = strings.TrimPrefix(name, "/")
	return name
}

func joinOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}

func defaultStr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

func hasImport(data []byte) bool {
	return bytes.Contains(data, []byte("@import"))
}

var cssCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
var tailwindDirectiveRe = regexp.MustCompile(`(?m)@tailwind\b`)

// findTailwindDirective reports the byte offset of an @tailwind directive in
// data, ignoring CSS comments (comments are masked with spaces so offsets stay
// valid for line numbers).
func findTailwindDirective(data []byte) (int, bool) {
	masked := cssCommentRe.ReplaceAllFunc(data, func(m []byte) []byte {
		out := make([]byte, len(m))
		for i := range out {
			out[i] = ' '
		}
		return out
	})
	loc := tailwindDirectiveRe.FindIndex(masked)
	if loc == nil {
		return 0, false
	}
	return loc[0], true
}

func moduleInputHash(kind string, data []byte, configHash, toolprint string, imports bool, allCSSHash string) string {
	h := sha256.New()
	h.Write([]byte("module\x00"))
	h.Write([]byte(kind))
	h.Write([]byte{0})
	h.Write(data)
	h.Write([]byte("\x00config\x00"))
	h.Write([]byte(configHash))
	h.Write([]byte("\x00tool\x00"))
	h.Write([]byte(toolprint))
	if imports {
		h.Write([]byte("\x00css-tree\x00"))
		h.Write([]byte(allCSSHash))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func globalInputHash(data []byte, configHash, toolprint, contentHash string, imports bool, allCSSHash string) string {
	h := sha256.New()
	h.Write([]byte("global\x00"))
	h.Write(data)
	h.Write([]byte("\x00config\x00"))
	h.Write([]byte(configHash))
	h.Write([]byte("\x00tool\x00"))
	h.Write([]byte(toolprint))
	h.Write([]byte("\x00content\x00"))
	h.Write([]byte(contentHash))
	if imports {
		h.Write([]byte("\x00css-tree\x00"))
		h.Write([]byte(allCSSHash))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func hashAllCSS(sources []sourceFile) string {
	h := sha256.New()
	for _, s := range sources {
		h.Write([]byte(s.key))
		h.Write([]byte{0})
		h.Write([]byte(hashHex(s.data)))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

var contentExtensions = map[string]bool{".templ": true, ".go": true, ".html": true}

// hashContentSources hashes the user-authored files Tailwind scans for utility
// classes (generated *_templ.go / *_gen.go are skipped, matching the scaffold
// content globs).
func hashContentSources(dirAbs string) (string, error) {
	h := sha256.New()
	if st, err := os.Stat(dirAbs); err != nil || !st.IsDir() {
		return hex.EncodeToString(h.Sum(nil)), nil
	}
	var paths []string
	err := filepath.WalkDir(dirAbs, func(p string, d fs.DirEntry, walkErr error) error {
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
		name := d.Name()
		if strings.HasSuffix(name, "_templ.go") || strings.HasSuffix(name, "_gen.go") {
			return nil
		}
		if !contentExtensions[strings.ToLower(filepath.Ext(name))] {
			return nil
		}
		paths = append(paths, p)
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(paths)
	for _, p := range paths {
		rel, err := filepath.Rel(dirAbs, p)
		if err != nil {
			return "", err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return "", err
		}
		h.Write([]byte(filepath.ToSlash(rel)))
		h.Write([]byte{0})
		fmt.Fprintf(h, "%d", len(data))
		h.Write([]byte{0})
		h.Write(data)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func renderManifest(srcCSSDir, pkg, importPath, setter, classSetter string, urls map[string]string, classModules map[string]map[string]string) ([]byte, error) {
	keys := make([]string, 0, len(urls))
	for k := range urls {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b bytes.Buffer
	fmt.Fprintf(&b, "// Code generated by gothic css from %s. DO NOT EDIT.\n\n", srcCSSDir)
	fmt.Fprintf(&b, "package %s\n\n", pkg)
	fmt.Fprintf(&b, "import gothicComponents %q\n\n", importPath)
	fmt.Fprintf(&b, "// init registers the CSS module manifest rendered by gothicComponents.CSSModule.\n")
	fmt.Fprintf(&b, "func init() {\n")
	fmt.Fprintf(&b, "\tgothicComponents.%s(map[string]string{\n", setter)
	for _, k := range keys {
		fmt.Fprintf(&b, "\t\t%q: %q,\n", k, urls[k])
	}
	fmt.Fprintf(&b, "\t})\n")
	if len(classModules) > 0 {
		fmt.Fprintf(&b, "\t// Scoped classes from *.module.css files (gothicComponents.CSSClass).\n")
		fmt.Fprintf(&b, "\tgothicComponents.%s(map[string]map[string]string{\n", classSetter)
		modKeys := make([]string, 0, len(classModules))
		for k := range classModules {
			modKeys = append(modKeys, k)
		}
		sort.Strings(modKeys)
		for _, mod := range modKeys {
			fmt.Fprintf(&b, "\t\t%q: {\n", mod)
			locals := make([]string, 0, len(classModules[mod]))
			for local := range classModules[mod] {
				locals = append(locals, local)
			}
			sort.Strings(locals)
			for _, local := range locals {
				fmt.Fprintf(&b, "\t\t\t%s: %s,\n", strconv.Quote(local), strconv.Quote(classModules[mod][local]))
			}
			fmt.Fprintf(&b, "\t\t},\n")
		}
		fmt.Fprintf(&b, "\t})\n")
	}
	fmt.Fprintf(&b, "}\n")
	formatted, err := format.Source(b.Bytes())
	if err != nil {
		return nil, fmt.Errorf("invalid generated Go: %w", err)
	}
	return formatted, nil
}

var moduleKeyRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/-]*$`)

// validModuleKey restricts CSS keys to URL-safe path characters so the
// generated URLs and the generated Go manifest never need escaping tricks and
// cannot contain query/fragment delimiters or whitespace.
func validModuleKey(key string) bool {
	if !moduleKeyRe.MatchString(key) {
		return false
	}
	if strings.Contains(key, "..") || strings.Contains(key, "//") {
		return false
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

var hexRe = regexp.MustCompile(`^[0-9a-f]+$`)

func isHex(s string, n int) bool {
	return len(s) == n && hexRe.MatchString(s)
}

func hashHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hash16(b []byte) string {
	return hashHex(b)[:16]
}

func fileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}

func isUnder(relPath, dir string) bool {
	cleanRel := path.Clean(relPath)
	cleanDir := path.Clean(dir)
	return cleanRel != cleanDir && strings.HasPrefix(cleanRel, cleanDir+"/")
}

func removeEmptyParents(dirAbs, stopAbs string) {
	stop := filepath.Clean(stopAbs)
	for {
		dir := filepath.Clean(dirAbs)
		if dir == stop || !strings.HasPrefix(dir, stop+string(filepath.Separator)) {
			return
		}
		if err := os.Remove(dir); err != nil {
			return
		}
		dirAbs = filepath.Dir(dir)
	}
}

func writeIfChanged(path string, data []byte) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return false, err
	}
	return true, nil
}
