package cssmodules

import (
	"bytes"
	"strings"

	"github.com/tdewolff/minify/v2"
	minifycss "github.com/tdewolff/minify/v2/css"
	tparse "github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/css"
)

// needsTailwind reports whether src uses a construct that only the Tailwind
// build step can resolve. Plain CSS (rules, media queries, keyframes, custom
// properties, native cascade layers that are not Tailwind's base/components/
// utilities) is compiled in Go without spawning Tailwind.
//
// Tailwind-only constructs:
//   - @apply, @tailwind, @screen, @responsive, @variants
//   - @import (Tailwind inlines it via postcss-import; a raw copy would keep a
//     source-relative URL that breaks under /public/css)
//   - @layer base | components | utilities (Tailwind's layer directive)
//   - theme(...) and config(...) functions
func needsTailwind(src []byte) (bool, string) {
	lex := css.NewLexer(tparse.NewInput(bytes.NewReader(src)))
	layerPending := false
	for {
		tt, data := lex.Next()
		if tt == css.ErrorToken {
			break
		}
		if tt == css.WhitespaceToken || tt == css.CommentToken {
			continue
		}
		if layerPending {
			layerPending = false
			if tt == css.IdentToken {
				name := strings.ToLower(string(data))
				if name == "base" || name == "components" || name == "utilities" {
					return true, "@layer " + name
				}
			}
			continue
		}
		switch tt {
		case css.AtKeywordToken:
			name := strings.ToLower(string(data))
			switch name {
			case "@apply", "@tailwind", "@screen", "@responsive", "@variants", "@import":
				return true, name
			case "@layer":
				layerPending = true
			}
		case css.FunctionToken:
			name := strings.ToLower(strings.TrimSuffix(string(data), "("))
			if name == "theme" || name == "config" {
				return true, name + "()"
			}
		}
	}
	return false, ""
}

var fastCSSMinifier = func() *minify.M {
	m := minify.New()
	m.AddFunc("text/css", minifycss.Minify)
	return m
}()

// fastBuildCSS minifies plain CSS in Go, without invoking Tailwind.
func fastBuildCSS(src []byte) ([]byte, error) {
	out, err := fastCSSMinifier.Bytes("text/css", src)
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []byte{}
	}
	return out, nil
}
