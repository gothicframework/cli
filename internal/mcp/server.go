// Package mcp hosts the Gothic dev session's MCP surface over Streamable HTTP.
//
// The dev proxy process serves it at /_gothicframework/mcp (default-on; the
// hot-reload command mounts it and --no-mcp opts out). The surface is the
// machine port of the framework's own tooling: the managed browser (view,
// act, record), the build pipeline (build_*, sync, build_status), the request
// trace and the dev bus (trace, logs), and the bundled skill documents
// (skillsearch/skillinfo/skill, also reachable as gothic-skill:// resources).
//
// Results stay small: heavy content (skill document bodies, page-view grids,
// take frame lists) is returned only on an explicit named request.
//
// Concurrency: browser tools are page-scoped. Each MCP connection's page
// tools default to its own isolated page (keyed by the MCP session ID), and
// agents sharing one MCP connection can name separate pages with the optional
// "page" argument. The browser Manager gives each page its own incognito
// context, lock, viewport pin, console ring and active take, so page
// operations on different pages run in parallel. Diff baselines and last
// takes live per page too. The build controller remains one shared lock.
package mcp

import (
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/gothicframework/cli/v4/internal/browser"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MCPEndpointPath is where the dev proxy mux serves the MCP endpoint.
const MCPEndpointPath = "/_gothicframework/mcp"

// The contract surface's tool names. Tests assert on this exact set.
const (
	toolNavigate     = "navigate"
	toolAct          = "act"
	toolView         = "view"
	toolZoom         = "zoom"
	toolDiff         = "diff"
	toolCompare      = "compare"
	toolRecordStart  = "record_start"
	toolRecordStop   = "record_stop"
	toolRecordMark   = "record_mark"
	toolRecordFrames = "record_frames"
	toolProbe        = "probe"
	toolTrace        = "trace"
	toolLogs         = "logs"
	toolAudit        = "audit"
	toolBuildTempl   = "build_templ"
	toolBuildCSS     = "build_css"
	toolBuildWasm    = "build_wasm"
	toolBuildGo      = "build_go"
	toolSync         = "sync"
	toolBuildStatus  = "build_status"
	toolSkillSearch  = "skillsearch"
	toolSkillInfo    = "skillinfo"
	toolSkill        = "skill"
	toolBrowserMode  = "browser_mode"
	toolSetViewport  = "set_viewport"
	toolPages        = "pages"
	toolClosePage    = "close_page"
)

// Capability is the machinery one dev session exposes to MCP clients. The
// hot-reload command builds it once over its real subsystems; tests build
// fakes. Nil members make the matching tools fail with a clean tool error
// instead of a panic.
type Capability struct {
	// Browser is the managed browser pool (nil when the session has none).
	Browser BrowserPool

	// Build is the build controller (nil when the session has none).
	Build BuildPort

	// Timeline reads the observation timeline (server trace + dev bus).
	Timeline TimelinePort

	// Skills serves the bundled skill documents.
	Skills SkillsPort

	// SkillBaseline is the CLI's own framework module pin matrix — the
	// versions this binary's embedded skills target. The skill tools compare
	// the project's pins (Skills.Pins()) against it and surface a one-line
	// advisory per module whose pin diverges; nil or empty silences the
	// advisory entirely.
	SkillBaseline map[string]string

	// MarkSink injects a named mark into the dev bus (nil disables record_mark).
	MarkSink MarkSink

	// Marks pulls the act marks out of the dev bus ring (newest first) — the
	// closure the recording takes run on. Production binds it to
	// browser.MarksFromRecords over the proxy's ring; nil falls back to the
	// Timeline port's Bus read.
	Marks func() []browser.TakeMark

	// Engine is the managed browser's engine label reported in page-view
	// payloads (e.g. "chromium 131"); empty when unknown.
	Engine string

	// Version is the CLI version reported as the MCP server's version
	// (passed in — the cmd package owns the constant).
	Version string
}

// pageState is the small per-page state the diff/record tools keep. One is
// stored per named browser page; callers hold surface.mu while reading or
// writing it.
type pageState struct {
	baseline     *baselineState
	lastTake     TakePort
	lastManifest *browser.TakeManifest
}

// surface is one MCP server instance: the capability factory plus the small
// per-page state the diff/record tools keep.
type surface struct {
	factory func() *Capability

	mu    sync.Mutex
	pages map[string]*pageState
}

// buildServer constructs the MCP server instance (tools + resources). The
// HTTP handler and the in-memory test transports both build through it.
func buildServer(factory func() *Capability) *mcp.Server {
	s := &surface{factory: factory, pages: map[string]*pageState{}}
	srv := mcp.NewServer(
		&mcp.Implementation{Name: "gothic-dev", Version: factory().Version},
		&mcp.ServerOptions{
			Instructions: "Gothic Framework dev session. act/navigate = drive the page; " +
				"view = PNG stills of the page (+zoom for one region); record_* = screencast " +
				"takes for motion; build_* = the build pipeline; skillsearch/skillinfo/skill = " +
				"bundled framework docs; trace/logs = the observation timeline. " +
				"Parallel agents: every page tool accepts an optional `page` label. Omit it " +
				"and the tool uses this MCP connection's own isolated page; agents sharing one " +
				"MCP connection (such as subagents) pass a distinct `page` label each (for " +
				"example page:\"agent-a\") to get separate isolated tabs/contexts with their own " +
				"DOM, cookies, storage, viewport, diff baseline, console and recording. One " +
				"browser process is shared, so extra pages are light; `pages` lists the open " +
				"pages and `close_page` frees one when done. browser_mode is browser-wide and " +
				"relaunches the browser (all pages reopen fresh at home). " +
				"The bundled skills are the framework's documentation for agents: load " +
				"gothic-philosophy via skill before any work on the project — discovery " +
				"is version-gated by the project's framework module pins. " +
				"Pick the lightest medium you can actually consume: read view's PNGs when " +
				"you can see images (record_* only for animation) — the view/zoom text maps " +
				"are the fallback for clients that cannot see images; a vision-capable " +
				"client reading them burns tokens for a worse result.",
		},
	)
	s.registerTools(srv)
	s.registerResources(srv)
	return srv
}

// Handler builds the whole MCP surface as an http.Handler: one server, every
// contract tool, the skill resources, and Streamable HTTP with plain-JSON
// responses (the dev server's own traffic pattern: one request, one answer).
func Handler(factory func() *Capability) http.Handler {
	srv := buildServer(factory)
	// StreamableHTTPHandler applies origin verification only behind an env
	// opt-in, so the standard CrossOriginProtection protector is installed
	// explicitly. It blocks ordinary cross-origin browser CSRF (mismatched
	// Origin/Referer) while allowing same-origin and non-browser clients, the
	// endpoint's legitimate callers. It does not stop DNS rebinding, where the
	// rebound page is same-origin and Host matches Origin; the dev proxy's
	// loopback Host allowlist rejects those requests before they reach here.
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return srv
	}, &mcp.StreamableHTTPOptions{
		JSONResponse:          true,
		CrossOriginProtection: http.NewCrossOriginProtection(),
	})
}

// currentCap resolves the session's machinery for one request. A nil factory
// result is a clean error; nil members are checked per tool.
func (s *surface) currentCap() (*Capability, error) {
	if s.factory == nil {
		return nil, fmt.Errorf("the dev session's MCP capability is not available")
	}
	c := s.factory()
	if c == nil {
		return nil, fmt.Errorf("the dev session's MCP capability is not available")
	}
	return c, nil
}

// needBrowserPool unwraps the managed browser pool with the matching tool
// error.
func (c *Capability) needBrowserPool() (BrowserPool, error) {
	if c.Browser == nil {
		return nil, fmt.Errorf("the managed browser is not available in this session")
	}
	return c.Browser, nil
}

// pageName resolves the page label for one tool call: an explicit `page`
// argument wins; otherwise the MCP connection's own session ID isolates one
// agent per connection. A connection with no SDK session ID falls back to the
// default page.
func pageName(req *mcp.CallToolRequest, explicit string) string {
	if name := strings.TrimSpace(explicit); name != "" {
		return name
	}
	if req != nil && req.Session != nil {
		if id := strings.TrimSpace(req.Session.ID()); id != "" {
			return id
		}
	}
	return browser.DefaultSession
}

// pageBrowser resolves and validates the page label, then returns the
// page-bound BrowserPort for it.
func pageBrowser(c *Capability, req *mcp.CallToolRequest, explicit string) (BrowserPort, string, error) {
	pool, err := c.needBrowserPool()
	if err != nil {
		return nil, "", err
	}
	name, err := browser.NormalizePageName(pageName(req, explicit))
	if err != nil {
		return nil, "", err
	}
	b, err := pool.Page(name)
	if err != nil {
		return nil, "", err
	}
	return b, name, nil
}

// stateFor returns the small per-page diff/record state, creating it lazily.
func (s *surface) stateFor(page string) *pageState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pages == nil {
		s.pages = map[string]*pageState{}
	}
	st := s.pages[page]
	if st == nil {
		st = &pageState{}
		s.pages[page] = st
	}
	return st
}

// forgetPage drops the per-page state when its page is closed.
func (s *surface) forgetPage(page string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pages, page)
}

func (c *Capability) needBuild() (BuildPort, error) {
	if c.Build == nil {
		return nil, fmt.Errorf("the build controller is not available in this session")
	}
	return c.Build, nil
}

func (c *Capability) needSkills() (SkillsPort, error) {
	if c.Skills == nil {
		return nil, fmt.Errorf("the skill index is not available in this session")
	}
	return c.Skills, nil
}

func (c *Capability) needTimeline() (TimelinePort, error) {
	if c.Timeline == nil {
		return nil, fmt.Errorf("the observation timeline is not available in this session")
	}
	return c.Timeline, nil
}

// registerTools registers every contract tool with its annotations.
func (s *surface) registerTools(srv *mcp.Server) {
	// ── browser interaction (drive the page) ────────────────────────────
	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolNavigate,
		Description: "Navigate a page to a URL on the dev origin (allowlist-gated). Optional `page` selects an isolated parallel page; omit it for this MCP connection's own page.",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: false, DestructiveHint: boolPtr(false)},
	}, s.navigateTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolAct,
		Description: "Run scripted actions on the page — click/fill/hover/scroll/key/select/goto, in order, by CSS selector. Optional `page` selects an isolated parallel page (default: this connection's own).",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: false, DestructiveHint: boolPtr(false)},
	}, s.actTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolProbe,
		Description: "Run one read-style JS expression in the page (default: a page-state probe) and return the JSON result. Only read-style expressions belong here; act/record_* exist for changes. Optional `page` selects an isolated parallel page.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.probeTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolBrowserMode,
		Description: "Switch the managed browser between headless and headful (browser-wide: relaunches it and closes all open pages, which reopen fresh on their next call; the profile survives).",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true, DestructiveHint: boolPtr(false)},
	}, s.browserModeTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolSetViewport,
		Description: "Pin this page's viewport (e.g. a 375px mobile width) for subsequent probe/act/view on it, or clear the pin. Holds across navigations; isolated per page (optional `page` selects an isolated parallel page).",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true, DestructiveHint: boolPtr(false)},
	}, s.setViewportTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolPages,
		Description: "List the open isolated pages (name, URL, recording state) and which one this MCP connection uses by default. Pass any listed name (or any new label) as `page` to the page tools to work in a parallel page without clobbering other agents.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.pagesTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolClosePage,
		Description: "Close one isolated page (its tab/context) and free its memory without disturbing other pages. Defaults to this connection's own page; closing it is fine — it reopens fresh on the next page call.",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true, DestructiveHint: boolPtr(false)},
	}, s.closePageTool)

	// ── page observation (read-only) ────────────────────────────────────
	mcp.AddTool(srv, &mcp.Tool{
		Name: toolView,
		Description: "Screenshot the page at one or more viewport widths (PNG stills + DOM manifests on disk). Optional `page` selects an isolated parallel page (default: this connection's own). " +
			"Set include_text ONLY when you cannot read images: the text map is the text-only client's fallback — " +
			"a vision-capable client should read the PNG instead (more precise, fewer tokens).",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.viewTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolZoom,
		Description: "Zoom into one region of the page by CSS selector: the crop rastered at full resolution as a page-view payload. Optional `page` selects an isolated parallel page.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.zoomTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolDiff,
		Description: "Diff the current render against this page's last stored baseline. The first call stores the baseline; later calls report the changed cells. Optional `page` selects an isolated parallel page.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, s.diffTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolCompare,
		Description: "Capture the page at two viewport widths and compare them cell by cell. The comparison runs on the text grids regardless, but read the two PNGs when you can see images (the grids are the text-only fallback). Optional `page` selects an isolated parallel page.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.compareTool)

	// ── recording ───────────────────────────────────────────────────────
	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolRecordStart,
		Description: "Start a screencast take over this page (auto-stops on settle or after the budget). Returns the take id. Optional `page` selects an isolated parallel page with its own take. Use takes only when motion/animation matters and your client can consume video; for layout/style, view's PNG stills are lighter.",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: false, DestructiveHint: boolPtr(false)},
	}, s.recordStartTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolRecordStop,
		Description: "Stop this page's active take and return its timeline manifest summary. Optional `page` selects the page whose take to stop.",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: false, DestructiveHint: boolPtr(false)},
	}, s.recordStopTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolRecordMark,
		Description: "Inject a named mark into the dev bus, timestamped into the active take's timeline.",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: false, DestructiveHint: boolPtr(false)},
	}, s.recordMarkTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolRecordFrames,
		Description: "Read this page's last take timeline: frames, deltas, keyframes, marks. Frame file paths only on request (the heavy form). Optional `page` selects the page.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.recordFramesTool)

	// ── observation timeline (read-only) ────────────────────────────────
	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolTrace,
		Description: "Read the framework's server-side request trace (per-request stages, redacted), newest first.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.traceTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolLogs,
		Description: "Read the dev bus — topic traffic, durable state, control-plane events, act marks — newest first, plus this page's retained console errors/warnings. Optional `page` selects which page's console to read.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.logsTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolAudit,
		Description: "Run the bounded audit on a page: web-vitals metrics (FCP/LCP/CLS/TBT/INP), DOM/SEO checks, and axe accessibility rules. Findings only. Optional `page` selects an isolated parallel page.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.auditTool)

	// ── build pipeline ──────────────────────────────────────────────────
	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolBuildTempl,
		Description: "Run the templ generate stage (all dirty files, or one named file).",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true, DestructiveHint: boolPtr(false)},
	}, s.buildTemplTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolBuildCSS,
		Description: "Run the Tailwind CSS build.",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true, DestructiveHint: boolPtr(false)},
	}, s.buildCSSTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolBuildWasm,
		Description: "Run the WASM stage (all dirty units; an optional target scopes the report).",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true, DestructiveHint: boolPtr(false)},
	}, s.buildWasmTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolBuildGo,
		Description: "Compile the app server binary.",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true, DestructiveHint: boolPtr(false)},
	}, s.buildGoTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolSync,
		Description: "Bring every generated artifact up to date in pipeline order (no app build).",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true, DestructiveHint: boolPtr(false)},
	}, s.syncTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolBuildStatus,
		Description: "Report fresh/stale/mid-rebuild per build artifact.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.buildStatusTool)

	// ── skills (read-only; heavy content only on skill) ─────────────────
	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolSkillSearch,
		Description: "Search the bundled Gothic skill documents by name/description substring.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.skillSearchTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolSkillInfo,
		Description: "Front matter (name, description, applies_to version contract) of the named skills.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.skillInfoTool)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolSkill,
		Description: "Load full skill documents by name. Without names: only the name list. This is the one heavy-content skill request.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.skillTool)
}

// boolPtr is a helper for the pointer-typed MCP hints.
func boolPtr(b bool) *bool { return &b }

// summary is the small envelope every tool result uses: ok, plus a machine
// and a human summary. Tools embed it as their first fields.
type summary struct {
	OK      bool   `json:"ok"`
	Summary string `json:"summary,omitempty"`
}
