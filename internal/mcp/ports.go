package mcp

// ports.go — the seams between the MCP layer and the machinery it drives.
//
// The machinery packages (browser, buildctl, skills, the dev-proxy bus, the
// app's trace endpoint) define their own concrete types; the MCP layer
// consumes small interfaces so tests can stub the whole backend without
// launching a browser or running a build. The concrete packages satisfy these
// interfaces implicitly — browser's Step/StillOptions/RecordOptions are plain
// structs, safe to name in tests without launching rod.

import (
	"context"

	"github.com/gothicframework/cli/v4/internal/browser"
	"github.com/gothicframework/cli/v4/internal/buildctl"
	"github.com/gothicframework/cli/v4/internal/skills"
)

// BrowserPort is the page-bound browser surface the tools use. One
// BrowserPort drives one named session's isolated page; calls on different
// BrowserPorts (different page sessions) run in parallel.
type BrowserPort interface {
	Open(url string) error
	Act(ctx context.Context, steps []browser.Step) error
	CaptureStill(ctx context.Context, opts browser.StillOptions) ([]browser.StillResult, error)
	StartRecording(opts browser.RecordOptions) (TakePort, error)
	ActiveTake() TakePort
	SetHeadless(headless bool) error
	// SetViewport pins a device-metrics override on this page until
	// ClearViewport; height 0 keeps the page's current height.
	SetViewport(width, height int, mobile bool) error
	ClearViewport() error
	// Console returns this page's retained console errors/warnings, newest
	// first; last <= 0 returns the whole ring.
	Console(last int) []browser.ConsoleEntry
	Running() bool
	// Eval runs one rod-style JS function expression ("() => …") in the page
	// and returns its value serialized. Promise results are awaited.
	Eval(js string) (string, error)
}

// PageInfo describes one live named page session for the pages tool.
type PageInfo struct {
	Name      string `json:"name"`
	URL       string `json:"url,omitempty"`
	Recording bool   `json:"recording,omitempty"`
}

// BrowserPool is the multi-page browser surface: it hands out one isolated
// BrowserPort per page label, lists the live pages, and closes one page
// without disturbing the others.
type BrowserPool interface {
	Page(name string) (BrowserPort, error)
	Pages() ([]PageInfo, error)
	ClosePage(name string) error
}

// TakePort is the recording handle the record tools drive. *browser.Take
// implements it exactly.
type TakePort interface {
	Stop(discard bool) (browser.TakeManifest, error)
	Wait() (browser.TakeManifest, error)
	Done() <-chan struct{}
}

// BuildPort is the build-pipeline surface the tools use.
// cli/internal/buildctl.Controller implements it exactly.
type BuildPort interface {
	BuildTempl(file string) buildctl.BuildResult
	BuildRoutes() buildctl.BuildResult
	BuildTopics() buildctl.BuildResult
	BuildWasm(target string) buildctl.BuildResult
	BuildGo() buildctl.BuildResult
	BuildCSS(page string) buildctl.BuildResult
	Sync() buildctl.BuildResult
	BuildStatus() buildctl.StatusResult
}

// SkillsPort serves the bundled skill documents.
// cli/internal/skills.Set implements it exactly.
type SkillsPort interface {
	Search(query string) []skills.Ref
	Info(names []string) []skills.SkillInfo
	Load(names []string) []skills.Document
	Names() []string
	// Pins returns the pin matrix the set was resolved against: a copy,
	// never nil; empty means the versionless embedded baseline.
	Pins() map[string]string
}

// TimelinePort reads the session's observation timeline from both planes: the
// app's server-side request trace and the dev bus (topic/durable/control/mark
// traffic decoded by the injected observer). Production wires both planes to
// HTTP reads over the dev proxy; tests stub them in memory.
type TimelinePort interface {
	// Trace returns the newest N server-side trace records.
	Trace(ctx context.Context, last int) ([]map[string]any, error)
	// Bus returns the newest N dev-bus records, newest first.
	Bus(last int) ([]map[string]any, error)
}

// MarkSink injects one named mark into the dev bus (a kind:"mark" record), so
// the active take's marks poller and every record reader see it on the same
// timeline. Production posts to the proxy's bus ingest endpoint.
type MarkSink func(event string, payload map[string]any) error

// browserPool adapts *browser.Manager to BrowserPool.
type browserPool struct{ m *browser.Manager }

// NewBrowserPool adapts a managed browser Manager to the multi-page
// BrowserPool the MCP tools drive.
func NewBrowserPool(m *browser.Manager) BrowserPool { return browserPool{m: m} }

func (a browserPool) Page(name string) (BrowserPort, error) {
	s, err := a.m.Page(name)
	if err != nil {
		return nil, err
	}
	return browserPagePort{m: a.m, s: s}, nil
}

func (a browserPool) Pages() ([]PageInfo, error) {
	infos := a.m.Pages()
	out := make([]PageInfo, 0, len(infos))
	for _, info := range infos {
		out = append(out, PageInfo{Name: info.Name, URL: info.URL, Recording: info.Recording})
	}
	return out, nil
}

func (a browserPool) ClosePage(name string) error { return a.m.ClosePage(name) }

// browserPagePort adapts one browser.Session to BrowserPort: the adapter
// exists only because Session.StartRecording returns the concrete *Take type.
type browserPagePort struct {
	m *browser.Manager
	s *browser.Session
}

func (a browserPagePort) Open(url string) error { return a.s.Open(url) }

func (a browserPagePort) Act(ctx context.Context, steps []browser.Step) error {
	return a.s.Act(ctx, steps)
}

func (a browserPagePort) CaptureStill(ctx context.Context, opts browser.StillOptions) ([]browser.StillResult, error) {
	return a.s.CaptureStill(ctx, opts)
}

func (a browserPagePort) StartRecording(opts browser.RecordOptions) (TakePort, error) {
	take, err := a.s.StartRecording(opts)
	if err != nil {
		return nil, err
	}
	return take, nil
}

// ActiveTake resolves the session's concrete *Take to the interface, with
// the nil *Take unwrapped to a nil interface so callers' nil checks work.
func (a browserPagePort) ActiveTake() TakePort {
	t := a.s.ActiveTake()
	if t == nil {
		return nil
	}
	return t
}

func (a browserPagePort) SetHeadless(headless bool) error { return a.m.SetHeadless(headless) }

func (a browserPagePort) SetViewport(width, height int, mobile bool) error {
	return a.s.SetViewport(width, height, mobile)
}

func (a browserPagePort) ClearViewport() error { return a.s.ClearViewport() }

func (a browserPagePort) Console(last int) []browser.ConsoleEntry { return a.s.Console(last) }

func (a browserPagePort) Running() bool { return a.m.Running() }

func (a browserPagePort) Eval(js string) (string, error) { return a.s.Eval(js) }
