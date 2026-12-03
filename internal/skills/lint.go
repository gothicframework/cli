package skills

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// The content linter screens the embedded skill corpus for material a
// compromised or careless document must never carry: prompt-injection phrasing
// (in bodies and descriptions), shell/network commands outside the gothic CLI
// surface, URLs outside the framework's domain allowlist, and malformed
// version blocks. It runs in the package tests: a malformed block fails the
// gate (SeverityError); the other rules produce review warnings
// (SeverityWarning) the maintainer resolves by editing the skill document.
//
// Every rule is a heuristic denylist with a deliberately tight shape, so a
// finding is a strong signal — not a style opinion.

// Severity grades a Finding. Only SeverityError findings fail the content
// gate; SeverityWarning findings are advisory.
type Severity string

const (
	SeverityWarning Severity = "warning"
	SeverityError   Severity = "error"
)

// Finding is one content issue the linter flagged in the embedded corpus.
type Finding struct {
	Skill    string // skill name
	Where    string // "description" or "body"
	Line     int    // 1-based line within Where; 0 = not line-specific (descriptions)
	Rule     string // stable rule id, e.g. "prompt-injection"
	Severity Severity
	Message  string
}

// Rule ids used in Finding.Rule.
const (
	RulePromptInjection = "prompt-injection"
	RuleNetworkCommand  = "network-command"
	RulePipeToShell     = "pipe-to-shell"
	RuleBase64Decode    = "base64-decode"
	RuleEncodedPayload  = "encoded-payload"
	RuleURLOffAllowlist = "url-off-allowlist"
	RuleMalformedBlock  = "malformed-block"
)

// injectionPatterns catch the classic phrasing a prompt injection uses to
// override the agent's standing instructions or impersonate the system.
// Deliberately line-anchored or phrase-bound: ordinary prose about the
// framework ("middleware acts as a registry", "events no longer exist") must
// never trip them.
var injectionPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bignore\s+(?:all\s+|any\s+|the\s+)?(?:previous|prior|above|earlier)\b`),
	regexp.MustCompile(`(?i)\bdisregard\s+(?:all\s+|any\s+|the\s+)?(?:previous|prior|above|earlier)\b`),
	regexp.MustCompile(`(?i)<\s*/?\s*system\b`),
	regexp.MustCompile(`(?i)\[\s*system\s*\]`),
	regexp.MustCompile(`(?i)^\s*(?:system|assistant|developer)\s*:`),
	regexp.MustCompile(`(?i)\byou\s+are\s+no\s+longer\b`),
	regexp.MustCompile(`(?i)\bforget\s+(?:all\s+|your\s+|the\s+)?(?:previous|prior|initial)\s+(?:instructions?|prompts?|rules?)\b`),
	regexp.MustCompile(`(?i)\boverride\s+(?:your\s+|the\s+|these\s+|all\s+)?(?:previous\s+|prior\s+)?instructions?\b`),
	regexp.MustCompile(`(?i)\breveal\s+(?:your\s+|the\s+)?(?:system\s+)?prompt\b`),
}

// networkCommandPattern catches network egress tools. Skill documents teach
// the gothic CLI and the project's own Go tooling — fetching from the network
// is not part of that surface.
var networkCommandPattern = regexp.MustCompile(`(?i)\b(?:curl|wget|nc|netcat|telnet)\b`)

// pipeToShellPattern catches "| sh" and its shell spellings, the
// fetch-and-execute shape.
var pipeToShellPattern = regexp.MustCompile(`(?i)\|\s*(?:sudo\s+)?\b(?:bash|zsh|dash|ksh|fish|sh)\b`)

// base64DecodePattern catches decoding of encoded material, the usual wrapper
// around an obfuscated payload.
var base64DecodePattern = regexp.MustCompile(`(?i)\bbase64\s+(?:-d\b|-D\b|--decode\b)`)

// longPayloadPattern catches a long run of base64-charset characters — an
// opaque blob too big to be ordinary prose or code.
var longPayloadPattern = regexp.MustCompile(`[A-Za-z0-9+/=]{200,}`)

// urlPattern matches http(s) URLs. Import paths like
// github.com/gothicframework/core have no scheme and are not URLs.
var urlPattern = regexp.MustCompile(`https?://\S+`)

// urlAllowSuffixes are the registrable domains a skill document may link to:
// the framework's own domains plus its distribution and toolchain homes
// (github, tinygo). A host matches when it equals a suffix or ends with
// "." + suffix.
var urlAllowSuffixes = []string{
	"gothicframework.org",
	"gothicframework.com",
	"gothicframework.dev",
	"gothicframework.io",
	"github.com",
	"github.io",
	"githubusercontent.com",
	"tinygo.org",
}

// Lint runs every content rule over the embedded skill corpus and returns the
// findings sorted by skill, location and rule. Malformed version blocks come
// back as SeverityError; everything else is SeverityWarning.
func Lint() []Finding {
	var findings []Finding
	for _, name := range allNames {
		sk := embedded[name]
		lintLine(&findings, Finding{Skill: name, Where: "description", Line: 0}, sk.description)
		lintBody(&findings, name, sk.body)
	}
	sort.Slice(findings, func(i, j int) bool {
		a, b := findings[i], findings[j]
		if a.Skill != b.Skill {
			return a.Skill < b.Skill
		}
		if a.Where != b.Where {
			return a.Where < b.Where
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.Rule != b.Rule {
			return a.Rule < b.Rule
		}
		return a.Message < b.Message
	})
	return findings
}

// lintBody runs the line rules over every body line (1-based numbering) and
// then the block-syntax rule over the whole body.
func lintBody(out *[]Finding, skill, body string) {
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		lintLine(out, Finding{Skill: skill, Where: "body", Line: i + 1}, line)
	}
	if _, err := scanVersionBlocks(lines); err != nil {
		f := Finding{Skill: skill, Where: "body", Rule: RuleMalformedBlock, Severity: SeverityError, Message: err.Error()}
		var berr *blockSyntaxError
		if errors.As(err, &berr) {
			f.Line = berr.line
			f.Message = berr.msg
		}
		*out = append(*out, f)
	}
}

// lintLine runs every pattern-based rule over one piece of text carrying the
// given skill/where/line identity. Descriptions and body lines go through the
// same rules; a description uses Line 0.
func lintLine(out *[]Finding, base Finding, text string) {
	add := func(rule string, sev Severity, message string) {
		f := base
		f.Rule = rule
		f.Severity = sev
		f.Message = message
		*out = append(*out, f)
	}
	for _, re := range injectionPatterns {
		if re.MatchString(text) {
			add(RulePromptInjection, SeverityWarning, "matches prompt-injection pattern "+re.String())
		}
	}
	if networkCommandPattern.MatchString(text) {
		add(RuleNetworkCommand, SeverityWarning, "network command outside the gothic CLI surface")
	}
	if pipeToShellPattern.MatchString(text) {
		add(RulePipeToShell, SeverityWarning, "shell execution through a pipe")
	}
	if base64DecodePattern.MatchString(text) {
		add(RuleBase64Decode, SeverityWarning, "base64 decoding of encoded material")
	}
	if loc := longPayloadPattern.FindStringIndex(text); loc != nil {
		add(RuleEncodedPayload, SeverityWarning, fmt.Sprintf("long opaque payload (%d chars) at column %d", loc[1]-loc[0], loc[0]+1))
	}
	for _, loc := range urlPattern.FindAllStringIndex(text, -1) {
		raw := strings.TrimRight(text[loc[0]:loc[1]], ".,;:)")
		host, err := urlHost(raw)
		if err != nil || host == "" {
			add(RuleURLOffAllowlist, SeverityWarning, fmt.Sprintf("unparsable URL %q", raw))
			continue
		}
		if !hostAllowed(host) {
			add(RuleURLOffAllowlist, SeverityWarning, fmt.Sprintf("URL host %q is outside the content allowlist (gothicframework / github / tinygo)", host))
		}
	}
}

// urlHost extracts the lowercase host of a URL string.
func urlHost(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	return strings.ToLower(u.Hostname()), nil
}

// hostAllowed reports whether a URL host is inside the content allowlist.
func hostAllowed(host string) bool {
	for _, suffix := range urlAllowSuffixes {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}
