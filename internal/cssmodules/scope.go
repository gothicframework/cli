package cssmodules

// Class scoping for *.module.css files: local class selectors and @keyframes
// get a deterministic hashed name, :global(...) escapes, composes is resolved
// into the exported class string. Plain *.css modules skip this pass entirely.
// The scoped CSS is what the Tailwind step compiles, so @apply keeps working.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"

	tparse "github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/css"
)

const scopeVersion = "scope-v1"

// ScopeError is a positioned error inside a *.module.css file.
type ScopeError struct {
	File string
	Line int
	Msg  string
}

func (e *ScopeError) Error() string {
	return fmt.Sprintf("%s:%d: %s", e.File, e.Line, e.Msg)
}

// ComposeRef is one entry of a `composes` declaration.
type ComposeRef struct {
	Name string
	From string // "" local, "global", or a relative .module.css path
}

// ScopedClass is one local class exported by a scoped module.
type ScopedClass struct {
	Local  string
	Scoped string
	Line   int
	Refs   []ComposeRef
	value  []string
}

// Value is the class string exported in the manifest (own scoped name plus
// composed classes, flattened and deduplicated).
func (c *ScopedClass) Value() string { return strings.Join(c.value, " ") }

// ScopedModule is a parsed, scoped *.module.css file.
type ScopedModule struct {
	Key       string // key relative to src/css, e.g. "pages/scoped.module.css"
	Base      string // file name without .module.css
	CSS       string // scoped stylesheet
	Classes   map[string]*ScopedClass
	Order     []string
	Keyframes map[string]string
}

func (m *ScopedModule) class(local string, line int) *ScopedClass {
	if c, ok := m.Classes[local]; ok {
		if c.Line == 0 {
			c.Line = line
		}
		return c
	}
	c := &ScopedClass{Local: local, Scoped: scopedIdent(m.Key, m.Base, local), Line: line}
	m.Classes[local] = c
	m.Order = append(m.Order, local)
	return c
}

// ScopedClassValues returns local -> exported class string sorted by local name.
func (m *ScopedModule) classValues() map[string]string {
	out := make(map[string]string, len(m.Classes))
	for local, c := range m.Classes {
		out[local] = c.Value()
	}
	return out
}

func scopedModuleBase(key string) string {
	return strings.TrimSuffix(path.Base(key), ".module.css")
}

// scopedIdent derives the hashed class name. It depends on the module key
// (relative to src/css) and the local name only, never on file contents, so
// editing a declaration keeps the class name stable.
func scopedIdent(key, base, local string) string {
	sum := sha256.Sum256([]byte(key + "\x00" + local))
	h := hex.EncodeToString(sum[:])[:8]
	return sanitizeBase(base) + "_" + local + "__" + h
}

func sanitizeBase(base string) string {
	var b strings.Builder
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	s := b.String()
	if s == "" {
		return "m"
	}
	r := rune(s[0])
	if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r == '-') {
		s = "m-" + s
	}
	return s
}

// scopeModule parses src and returns the scoped module (classes unresolved).
func scopeModule(displayPath, key string, src []byte) (*ScopedModule, error) {
	base := scopedModuleBase(key)
	keyframes, err := precollectKeyframes(displayPath, key, base, src)
	if err != nil {
		return nil, err
	}
	m := &ScopedModule{
		Key:       key,
		Base:      base,
		Classes:   map[string]*ScopedClass{},
		Keyframes: keyframes,
	}
	scoped := func(local string) string { return scopedIdent(key, base, local) }
	lineAt := func(off int) int {
		if off > len(src) {
			off = len(src)
		}
		return 1 + bytes.Count(src[:off], []byte("\n"))
	}

	const (
		fRoot = iota
		fNestedAt
		fKeyframes
		fKeyframeStop
		fRule
		fAtDecl
	)
	type frame struct {
		kind      int
		ruleClass string
	}
	stack := []frame{{kind: fRoot}}
	top := func() *frame { return &stack[len(stack)-1] }

	var out strings.Builder
	p := css.NewParser(tparse.NewInput(bytes.NewReader(src)), false)
	for {
		gt, _, data := p.Next()
		if gt == css.ErrorGrammar {
			if err := p.Err(); err != nil && !errors.Is(err, io.EOF) {
				return nil, &ScopeError{File: displayPath, Line: lineAt(p.Offset()), Msg: fmt.Sprintf("CSS parse error: %v", err)}
			}
			break
		}
		line := lineAt(p.Offset())
		switch gt {
		case css.CommentGrammar:
			out.Write(data)
			out.WriteByte('\n')

		case css.AtRuleGrammar:
			name := strings.ToLower(string(data))
			prelude := joinTokens(p.Values())
			if name == "@import" {
				return nil, &ScopeError{
					File: displayPath,
					Line: line,
					Msg:  "@import is not supported inside a *.module.css file; put global imports in src/css/app.css or compose classes",
				}
			}
			out.WriteString(string(data))
			out.WriteString(prelude)
			out.WriteString(";\n")

		case css.BeginAtRuleGrammar:
			name := strings.ToLower(string(data))
			prelude := strings.TrimSpace(joinTokens(p.Values()))
			switch {
			case isKeyframesAtRule(name):
				kfLocal, isGlobal, err := parseKeyframeName(prelude)
				if err != nil {
					return nil, &ScopeError{File: displayPath, Line: line, Msg: err.Error()}
				}
				outName := kfLocal
				if !isGlobal {
					outName = scoped(kfLocal)
					m.Keyframes[kfLocal] = outName
				}
				out.WriteString(string(data))
				if outName != "" {
					out.WriteString(" " + outName)
				}
				out.WriteString(" {\n")
				stack = append(stack, frame{kind: fKeyframes})

			case isNestedAtRule(name):
				writeAtPrelude(&out, string(data), prelude)
				stack = append(stack, frame{kind: fNestedAt})

			default:
				writeAtPrelude(&out, string(data), prelude)
				stack = append(stack, frame{kind: fAtDecl})
			}

		case css.BeginRulesetGrammar:
			toks := p.Values()
			switch top().kind {
			case fKeyframes:
				out.WriteString(joinTokens(toks) + " {\n")
				stack = append(stack, frame{kind: fKeyframeStop})
			default:
				sel, single, err := transformSelector(toks, m, line)
				if err != nil {
					return nil, &ScopeError{File: displayPath, Line: line, Msg: err.Error()}
				}
				out.WriteString(sel + " {\n")
				stack = append(stack, frame{kind: fRule, ruleClass: single})
			}

		case css.DeclarationGrammar:
			prop := strings.ToLower(string(data))
			vals := p.Values()
			if prop == "composes" {
				f := top()
				if f.kind != fRule || f.ruleClass == "" {
					return nil, &ScopeError{
						File: displayPath,
						Line: line,
						Msg:  "composes is only allowed in a rule whose selector is a single local class",
					}
				}
				refs, err := parseComposes(vals)
				if err != nil {
					return nil, &ScopeError{File: displayPath, Line: line, Msg: err.Error()}
				}
				c := m.Classes[f.ruleClass]
				if c == nil {
					return nil, &ScopeError{File: displayPath, Line: line, Msg: "composes target class not found"}
				}
				c.Refs = append(c.Refs, refs...)
				continue
			}
			val := joinTokens(vals)
			if isAnimationProperty(prop) {
				val = rewriteAnimationValue(vals, m.Keyframes)
			}
			out.WriteString(prop + ":" + val + ";\n")

		case css.CustomPropertyGrammar:
			out.WriteString(string(data) + ":" + joinTokens(p.Values()) + ";\n")

		case css.EndRulesetGrammar, css.EndAtRuleGrammar:
			out.WriteString("}\n")
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}

		case css.TokenGrammar:
			out.Write(data)
		}
	}
	if len(stack) != 1 {
		return nil, &ScopeError{File: displayPath, Line: lineAt(len(src)), Msg: "unbalanced CSS blocks"}
	}
	m.CSS = strings.TrimRight(out.String(), "\n") + "\n"
	return m, nil
}

func precollectKeyframes(displayPath, key, base string, src []byte) (map[string]string, error) {
	kf := map[string]string{}
	p := css.NewParser(tparse.NewInput(bytes.NewReader(src)), false)
	for {
		gt, _, data := p.Next()
		if gt == css.ErrorGrammar {
			break
		}
		if gt == css.BeginAtRuleGrammar && isKeyframesAtRule(string(data)) {
			prelude := strings.TrimSpace(joinTokens(p.Values()))
			local, global, err := parseKeyframeName(prelude)
			if err != nil {
				line := 1 + bytes.Count(src[:min(p.Offset(), len(src))], []byte("\n"))
				return nil, &ScopeError{File: displayPath, Line: line, Msg: err.Error()}
			}
			if !global {
				kf[local] = scopedIdent(key, base, local)
			}
		}
	}
	return kf, nil
}

func joinTokens(toks []css.Token) string {
	var b strings.Builder
	for _, t := range toks {
		b.Write(t.Data)
	}
	return b.String()
}

func writeAtPrelude(out *strings.Builder, data, prelude string) {
	out.WriteString(data)
	if prelude != "" {
		out.WriteByte(' ')
		out.WriteString(prelude)
	}
	out.WriteString(" {\n")
}

func atRuleBase(name string) string {
	n := strings.TrimPrefix(strings.ToLower(name), "@")
	if strings.HasPrefix(n, "-") {
		if i := strings.IndexByte(n[1:], '-'); i >= 0 {
			n = n[i+2:]
		}
	}
	return n
}

func isKeyframesAtRule(name string) bool { return atRuleBase(name) == "keyframes" }

func isNestedAtRule(name string) bool {
	switch atRuleBase(name) {
	case "media", "supports", "layer", "container", "document", "scope", "starting-style":
		return true
	}
	return false
}

func isAnimationProperty(prop string) bool {
	switch prop {
	case "animation", "animation-name",
		"-webkit-animation", "-webkit-animation-name",
		"-moz-animation", "-moz-animation-name",
		"-o-animation", "-o-animation-name":
		return true
	}
	return false
}

var cssIdentRe = regexp.MustCompile(`^-?[A-Za-z_][A-Za-z0-9_-]*$`)

var keyframeWrapperRe = regexp.MustCompile(`^:(global|local)\(\s*(.+?)\s*\)$`)

func parseKeyframeName(prelude string) (name string, global bool, err error) {
	s := strings.TrimSpace(prelude)
	if m := keyframeWrapperRe.FindStringSubmatch(s); m != nil {
		inner := m[2]
		if !cssIdentRe.MatchString(inner) && !(len(inner) >= 2 && inner[0] == '"' && inner[len(inner)-1] == '"') {
			return "", false, fmt.Errorf("invalid @keyframes name %q", prelude)
		}
		return inner, m[1] == "global", nil
	}
	if cssIdentRe.MatchString(s) {
		return s, false, nil
	}
	return "", false, fmt.Errorf("invalid @keyframes name %q", prelude)
}

func rewriteAnimationValue(vals []css.Token, kf map[string]string) string {
	var b strings.Builder
	for _, t := range vals {
		if t.TokenType == css.IdentToken {
			if sc, ok := kf[string(t.Data)]; ok {
				b.WriteString(sc)
				continue
			}
		}
		b.Write(t.Data)
	}
	return b.String()
}

// transformSelector scopes local class selectors and returns the selector and,
// when it is exactly one local class (.foo), that local name (the only shape
// where composes is valid).
func transformSelector(toks []css.Token, m *ScopedModule, line int) (string, string, error) {
	var nonWS []css.Token
	for _, t := range toks {
		if t.TokenType == css.WhitespaceToken || t.TokenType == css.CommentToken {
			continue
		}
		nonWS = append(nonWS, t)
	}
	single := ""
	if len(nonWS) == 2 &&
		nonWS[0].TokenType == css.DelimToken && string(nonWS[0].Data) == "." &&
		nonWS[1].TokenType == css.IdentToken {
		single = string(nonWS[1].Data)
	}

	type pframe struct {
		wrapper   int // 0 generic, 1 global(...), 2 local(...)
		prevLocal bool
	}
	var pstack []pframe
	local := true
	var sb strings.Builder

	writeWS := func() {
		if sb.Len() == 0 || strings.HasSuffix(sb.String(), " ") {
			return
		}
		sb.WriteByte(' ')
	}

	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.TokenType == css.WhitespaceToken {
			writeWS()
			continue
		}
		if t.TokenType == css.ColonToken {
			if i+1 < len(toks) {
				n := toks[i+1]
				if n.TokenType == css.FunctionToken {
					fname := strings.ToLower(strings.TrimSuffix(string(n.Data), "("))
					if fname == "global" || fname == "local" {
						w := 1
						if fname == "local" {
							w = 2
						}
						pstack = append(pstack, pframe{wrapper: w, prevLocal: local})
						local = fname == "local"
						i++
						continue
					}
				}
				if n.TokenType == css.IdentToken {
					nm := strings.ToLower(string(n.Data))
					if nm == "global" || nm == "local" {
						local = nm == "local"
						i++
						continue
					}
				}
			}
			sb.WriteByte(':')
			continue
		}
		switch t.TokenType {
		case css.FunctionToken, css.LeftParenthesisToken:
			pstack = append(pstack, pframe{wrapper: 0, prevLocal: local})
			sb.Write(t.Data)

		case css.RightParenthesisToken:
			if len(pstack) > 0 {
				topf := pstack[len(pstack)-1]
				pstack = pstack[:len(pstack)-1]
				if topf.wrapper != 0 {
					local = topf.prevLocal
					continue
				}
			}
			sb.Write(t.Data)

		case css.CommaToken:
			if len(pstack) == 0 {
				local = true
			}
			sb.Write(t.Data)

		case css.DelimToken:
			if string(t.Data) == "." && i+1 < len(toks) && toks[i+1].TokenType == css.IdentToken {
				name := string(toks[i+1].Data)
				if local {
					c := m.class(name, line)
					sb.WriteByte('.')
					sb.WriteString(c.Scoped)
				} else {
					sb.WriteByte('.')
					sb.WriteString(name)
				}
				i++
				continue
			}
			sb.Write(t.Data)

		default:
			sb.Write(t.Data)
		}
	}
	return strings.TrimSpace(sb.String()), single, nil
}

func parseComposes(vals []css.Token) ([]ComposeRef, error) {
	var toks []css.Token
	for _, t := range vals {
		if t.TokenType == css.WhitespaceToken || t.TokenType == css.CommentToken {
			continue
		}
		toks = append(toks, t)
	}
	if len(toks) == 0 {
		return nil, fmt.Errorf("composes expects one or more class names")
	}
	var names []string
	i := 0
	for i < len(toks) && toks[i].TokenType == css.IdentToken && strings.ToLower(string(toks[i].Data)) != "from" {
		names = append(names, string(toks[i].Data))
		i++
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("composes expects one or more class names")
	}
	from := ""
	if i < len(toks) {
		if toks[i].TokenType != css.IdentToken || strings.ToLower(string(toks[i].Data)) != "from" {
			return nil, fmt.Errorf("unexpected %q in composes", string(toks[i].Data))
		}
		i++
		if i >= len(toks) {
			return nil, fmt.Errorf("composes: expected a module path or global after from")
		}
		switch toks[i].TokenType {
		case css.IdentToken:
			if string(toks[i].Data) != "global" {
				return nil, fmt.Errorf("composes: expected a quoted path or global after from, got %q", string(toks[i].Data))
			}
			from = "global"
		case css.StringToken:
			p, err := strconv.Unquote(string(toks[i].Data))
			if err != nil {
				return nil, fmt.Errorf("composes: invalid path %s", string(toks[i].Data))
			}
			from = p
		default:
			return nil, fmt.Errorf("composes: expected a quoted path or global after from, got %q", string(toks[i].Data))
		}
		i++
	}
	if i != len(toks) {
		return nil, fmt.Errorf("unexpected %q after composes source", string(toks[i].Data))
	}
	refs := make([]ComposeRef, len(names))
	for idx, n := range names {
		refs[idx] = ComposeRef{Name: n, From: from}
	}
	return refs, nil
}

// scopeModules scopes every *.module.css source and resolves composes across
// the set. Keys are relative to src/css; displayPrefix is prepended for errors.
func scopeModules(sources []sourceFile, srcCSSDir string) (map[string]*ScopedModule, error) {
	mods := map[string]*ScopedModule{}
	var keys []string
	for _, s := range sources {
		if !strings.HasSuffix(s.key, ".module.css") {
			continue
		}
		display := path.Join(srcCSSDir, s.key)
		m, err := scopeModule(display, s.key, s.data)
		if err != nil {
			return nil, err
		}
		mods[s.key] = m
		keys = append(keys, s.key)
	}
	// Resolve field-independent composes across modules.
	type classKey struct{ mod, local string }
	memo := map[classKey][]string{}
	visiting := map[classKey]bool{}

	var resolve func(m *ScopedModule, local string, chain []string) ([]string, error)
	resolve = func(m *ScopedModule, local string, chain []string) ([]string, error) {
		k := classKey{m.Key, local}
		if v, ok := memo[k]; ok {
			return v, nil
		}
		display := path.Join(srcCSSDir, m.Key)
		if visiting[k] {
			return nil, &ScopeError{
				File: display,
				Line: m.Classes[local].Line,
				Msg:  fmt.Sprintf("composes cycle: %s", strings.Join(append(chain, display+" ."+local), " -> ")),
			}
		}
		c := m.Classes[local]
		if c == nil {
			return nil, &ScopeError{File: display, Line: 1, Msg: fmt.Sprintf("unknown class .%s", local)}
		}
		visiting[k] = true
		defer delete(visiting, k)

		tokens := []string{c.Scoped}
		seen := map[string]bool{c.Scoped: true}
		add := func(value string) {
			for _, part := range strings.Fields(value) {
				if !seen[part] {
					seen[part] = true
					tokens = append(tokens, part)
				}
			}
		}
		for _, ref := range c.Refs {
			switch {
			case ref.From == "global":
				add(ref.Name)
			case ref.From == "":
				if m.Classes[ref.Name] == nil {
					return nil, &ScopeError{File: display, Line: c.Line, Msg: fmt.Sprintf("composes: unknown local class .%s", ref.Name)}
				}
				sub, err := resolve(m, ref.Name, append(chain, display+" ."+local))
				if err != nil {
					return nil, err
				}
				for _, tok := range sub {
					add(tok)
				}
			default:
				targetKey := path.Clean(path.Join(path.Dir(m.Key), ref.From))
				if !strings.HasSuffix(targetKey, ".module.css") {
					return nil, &ScopeError{File: display, Line: c.Line, Msg: fmt.Sprintf("composes from %q: target must be a .module.css file", ref.From)}
				}
				tm := mods[targetKey]
				if tm == nil {
					return nil, &ScopeError{File: display, Line: c.Line, Msg: fmt.Sprintf("composes from %q: module %s not found", ref.From, path.Join(srcCSSDir, targetKey))}
				}
				if tm.Classes[ref.Name] == nil {
					return nil, &ScopeError{File: display, Line: c.Line, Msg: fmt.Sprintf("composes from %q: unknown class .%s", ref.From, ref.Name)}
				}
				sub, err := resolve(tm, ref.Name, append(chain, display+" ."+local))
				if err != nil {
					return nil, err
				}
				for _, tok := range sub {
					add(tok)
				}
			}
		}
		memo[k] = tokens
		m.Classes[local].value = tokens
		return tokens, nil
	}
	for _, key := range keys {
		m := mods[key]
		for _, local := range m.Order {
			if _, err := resolve(m, local, nil); err != nil {
				return nil, err
			}
		}
	}
	return mods, nil
}
