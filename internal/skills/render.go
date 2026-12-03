package skills

import (
	"fmt"
	"strings"
)

// Version blocks are the body-level counterpart of the applies_to front
// matter: a region of the markdown body that belongs to certain framework
// module versions only. The syntax is a fenced pair:
//
//	:::gothic core@>=1.6.0 middlewares@>=1.3.0
//	content shown to matching versions only
//	:::
//
// The block spec uses the same constraint grammar as applies_to (see
// parseApplies): whitespace-separated "module@spec" tokens, comma-separated
// "op version" pairs, ops >=, <=, >, <, =. A block renders when EVERY one of
// its constraints is satisfied by the pin matrix; a module without a pin
// cannot satisfy a constraint, so the block is dropped — except when the pin
// matrix is empty altogether: with no versions observed, nothing can be
// disqualified, so every well-formed block renders (the same baseline rule
// that governs discovery).
//
// A body that needs to SHOW this syntax writes it as inline code or otherwise
// off the canonical line shapes, because a line whose first non-space
// characters are :::gothic is always parsed as a block opener, and a lone
// ::: line always parses as a block closer.

const blockOpenToken = ":::gothic"
const blockCloseToken = ":::"

// versionBlock is one parsed :::gothic fence region in a markdown body, in
// line indexes into the body's line slice (0-based). The content lines are
// (openLine, closeLine) exclusive at both ends.
type versionBlock struct {
	openLine    int // the :::gothic line
	closeLine   int // the ::: line
	spec        string
	constraints []constraint
}

// blockSyntaxError marks a malformed :::gothic fence. It carries the 1-based
// source line so both Render callers and the content linter can point at the
// exact spot.
type blockSyntaxError struct {
	line int // 1-based
	msg  string
}

func (e *blockSyntaxError) Error() string {
	return fmt.Sprintf("line %d: %s", e.line, e.msg)
}

// blockOpenSpec reports whether a trimmed body line is a block opener and, if
// so, returns its constraint spec. The token must be followed by whitespace or
// end of line, so ":::gothiclike" is plain text, not an opener.
func blockOpenSpec(trimmed string) (spec string, ok bool) {
	if !strings.HasPrefix(trimmed, blockOpenToken) {
		return "", false
	}
	rest := trimmed[len(blockOpenToken):]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
		return "", false
	}
	return strings.TrimSpace(rest), true
}

// scanVersionBlocks finds every version block in lines (the body split on
// "\n"), in document order. The canonical fence shapes are strict:
//
//   - an opener is a line whose trimmed form starts with :::gothic followed by
//     whitespace or end of line, with a non-empty spec;
//   - a closer is a line whose trimmed form is exactly :::;
//   - blocks do not nest.
//
// Anything else that starts with ::: is a syntax error, as is a spec that
// parseApplies rejects and a block still open at end of body. A rendering
// must never silently guess what the author meant.
func scanVersionBlocks(lines []string) ([]versionBlock, error) {
	var blocks []versionBlock
	var cur *versionBlock
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if cur == nil {
			spec, isOpen := blockOpenSpec(trimmed)
			switch {
			case trimmed == blockCloseToken:
				return nil, &blockSyntaxError{line: i + 1, msg: "stray ::: closer with no open block"}
			case isOpen:
				if spec == "" {
					return nil, &blockSyntaxError{line: i + 1, msg: ":::gothic opener without a constraint spec"}
				}
				blocks = append(blocks, versionBlock{openLine: i, spec: spec})
				cur = &blocks[len(blocks)-1]
			case strings.HasPrefix(trimmed, blockCloseToken[:2]): // any other ::: shape
				return nil, &blockSyntaxError{line: i + 1, msg: fmt.Sprintf("stray ::: fence %q (want %s <spec> or %s)", trimmed, blockOpenToken, blockCloseToken)}
			}
			continue
		}
		// Inside a block: only the closer may carry a ::: prefix.
		if trimmed == blockCloseToken {
			cur.closeLine = i
			constraints, err := parseApplies(cur.spec)
			if err != nil {
				return nil, &blockSyntaxError{line: cur.openLine + 1, msg: fmt.Sprintf("invalid block spec %q: %v", cur.spec, err)}
			}
			cur.constraints = constraints
			cur = nil
			continue
		}
		if strings.HasPrefix(trimmed, blockCloseToken[:2]) {
			return nil, &blockSyntaxError{line: i + 1, msg: "nested or stray ::: fence inside a version block"}
		}
	}
	if cur != nil {
		return nil, &blockSyntaxError{line: cur.openLine + 1, msg: "version block never closed (missing :::)"}
	}
	return blocks, nil
}

// blockApplies reports whether a block's constraints hold for a pin matrix,
// with the same resolution rules as the skill-level applies_to gating.
func blockApplies(constraints []constraint, pins map[string]string) bool {
	if len(pins) == 0 {
		return true // no versions observed: the baseline serves everything
	}
	for _, c := range constraints {
		pin, ok := resolvePin(pins, c.module)
		if !ok || !c.matches(pin) {
			return false
		}
	}
	return true
}

// Render slices a markdown body by version against a pin matrix (same key
// forms as New: short module name or full module path; a leading "v" on
// versions is optional). Satisfied blocks render their content inline with
// the fences removed; unsatisfied blocks disappear entirely; text outside
// blocks always stays, byte for byte. The trailing newline of the body, if
// any, is preserved.
//
// Removing an unsatisfied block keeps the markdown seams clean, since a block
// is a paragraph-level element:
//
//	blank | block | blank  ->  one seam blank remains (the second is dropped)
//	blank | block | text   ->  the preceding blank is the seam, unchanged
//	text  | block | blank  ->  the following blank is the seam, unchanged
//	text  | block | text   ->  the block was itself the seam; one blank remains
//
// A block at the start or end of the body also never leaves a leading or
// trailing seam blank. A malformed fence is an error — it can never be
// silently rendered or dropped. Use the content linter (Lint) to catch those
// in the embedded corpus at test time.
func Render(body string, pins map[string]string) (string, error) {
	hadTrailingNewline := strings.HasSuffix(body, "\n")
	text := strings.TrimSuffix(body, "\n")
	if text == "" {
		return body, nil
	}
	lines := strings.Split(text, "\n")
	blocks, err := scanVersionBlocks(lines)
	if err != nil {
		return "", err
	}
	if len(blocks) == 0 {
		return body, nil
	}

	// owner maps every line to the index of the block covering it, or -1.
	owner := make([]int, len(lines))
	for i := range owner {
		owner[i] = -1
	}
	for bi := range blocks {
		b := &blocks[bi]
		for i := b.openLine; i <= b.closeLine; i++ {
			owner[i] = bi
		}
	}

	skip := make([]bool, len(lines))
	for bi := range blocks {
		b := &blocks[bi]
		if blockApplies(b.constraints, pins) {
			// The fences vanish; the content stays inline.
			skip[b.openLine] = true
			skip[b.closeLine] = true
			continue
		}
		for i := b.openLine; i <= b.closeLine; i++ {
			skip[i] = true
		}
		// Paragraph-seam cleanup for a removed block (see Render's comment for
		// the shape table). Only a line outside every block may be swallowed.
		beforeBlank := b.openLine > 0 && owner[b.openLine-1] == -1 && strings.TrimSpace(lines[b.openLine-1]) == ""
		afterBlank := b.closeLine+1 < len(lines) && owner[b.closeLine+1] == -1 && strings.TrimSpace(lines[b.closeLine+1]) == ""
		switch {
		case beforeBlank && afterBlank:
			skip[b.closeLine+1] = true // collapse the doubled seam to one blank
		case beforeBlank && b.closeLine+1 >= len(lines):
			skip[b.openLine-1] = true // nothing after the block: no trailing seam blank
		case b.openLine == 0 && afterBlank:
			skip[b.closeLine+1] = true // nothing before the block: no leading seam blank
		case !beforeBlank && !afterBlank && b.openLine > 0 && b.closeLine+1 < len(lines):
			// The block sat flush between two text lines and was itself the
			// seam; the opener line becomes the one blank that remains.
			lines[b.openLine] = ""
			skip[b.openLine] = false
		}
	}

	out := make([]string, 0, len(lines))
	for i, line := range lines {
		if !skip[i] {
			out = append(out, line)
		}
	}
	rendered := strings.Join(out, "\n")
	if hadTrailingNewline {
		rendered += "\n"
	}
	return rendered, nil
}
