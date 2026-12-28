package mcp

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gothicframework/cli/v4/internal/browser"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestMCPPagesAndClosePage covers the page-management tools: listing the
// isolated pages (with the connection's own page marked current) and closing
// one without disturbing the others.
func TestMCPPagesAndClosePage(t *testing.T) {
	r := newRig(t)
	defaultName := r.client.ID()
	if defaultName == "" {
		defaultName = browser.DefaultSession
	}

	callTool(t, r.client, toolNavigate, map[string]any{"page": "agent-a", "url": testPageURL + "a"})
	callTool(t, r.client, toolNavigate, map[string]any{"page": "agent-b", "url": testPageURL + "b"})
	callTool(t, r.client, toolNavigate, map[string]any{"url": testPageURL + "main"})

	out := asserting[pagesOut](t, callTool(t, r.client, toolPages, map[string]any{}))
	if !out.OK || out.Current != defaultName {
		t.Fatalf("pagesOut current = %+v, want current %q", out, defaultName)
	}
	byName := map[string]pageEntry{}
	for _, p := range out.Pages {
		byName[p.Name] = p
	}
	for _, name := range []string{defaultName, "agent-a", "agent-b"} {
		if _, ok := byName[name]; !ok {
			t.Errorf("pages list missing %q: %+v", name, out.Pages)
		}
	}
	if !byName[defaultName].Current {
		t.Errorf("default page entry not marked current: %+v", byName[defaultName])
	}
	if byName["agent-a"].Current || byName["agent-a"].URL != testPageURL+"a" {
		t.Errorf("agent-a entry = %+v", byName["agent-a"])
	}

	closed := asserting[closePageOut](t, callTool(t, r.client, toolClosePage, map[string]any{"page": "agent-a"}))
	if !closed.OK || !closed.Closed || closed.Page != "agent-a" {
		t.Fatalf("close_page agent-a = %+v", closed)
	}
	again := asserting[closePageOut](t, callTool(t, r.client, toolClosePage, map[string]any{"page": "agent-a"}))
	if !again.OK || again.Closed {
		t.Errorf("closing an already closed page = %+v, want OK closed=false", again)
	}
	after := asserting[pagesOut](t, callTool(t, r.client, toolPages, map[string]any{}))
	remaining := map[string]bool{}
	for _, p := range after.Pages {
		remaining[p.Name] = true
	}
	if remaining["agent-a"] {
		t.Errorf("closed page still listed: %+v", after.Pages)
	}
	if !remaining["agent-b"] {
		t.Errorf("closing agent-a removed agent-b: %+v", after.Pages)
	}

	// Closing the connection's default page is fine; its next page call
	// reopens it fresh.
	defaultClosed := asserting[closePageOut](t, callTool(t, r.client, toolClosePage, map[string]any{}))
	if !defaultClosed.OK || !defaultClosed.Closed || defaultClosed.Page != defaultName {
		t.Errorf("close default page = %+v", defaultClosed)
	}
	nav := asserting[navigateOut](t, callTool(t, r.client, toolNavigate, map[string]any{"url": testPageURL + "again"}))
	if !nav.OK || nav.Page != defaultName {
		t.Errorf("navigate after closing default = %+v", nav)
	}

	// An invalid page label is a clean error result.
	res, err := r.client.CallTool(context.Background(), &mcp.CallToolParams{
		Name: toolNavigate, Arguments: map[string]any{"page": "bad label!", "url": testPageURL},
	})
	if err != nil {
		t.Fatalf("invalid page call: %v", err)
	}
	if !res.IsError {
		t.Errorf("invalid page label must be an error result, got %v", res.StructuredContent)
	}
}

// TestMCPParallelPagesIsolated drives two labeled pages through the full MCP
// surface: browser actions, viewport pins, diff baselines, recordings and
// console reads stay per page.
func TestMCPParallelPagesIsolated(t *testing.T) {
	r := newRig(t)
	pa := r.pool.ensure("agent-a")
	pb := r.pool.ensure("agent-b")

	if out := asserting[navigateOut](t, callTool(t, r.client, toolNavigate, map[string]any{
		"page": "agent-a", "url": testPageURL + "a",
	})); !out.OK || out.Page != "agent-a" || out.URL != testPageURL+"a" {
		t.Fatalf("navigate agent-a = %+v", out)
	}
	if out := asserting[navigateOut](t, callTool(t, r.client, toolNavigate, map[string]any{
		"page": "agent-b", "url": testPageURL + "b",
	})); !out.OK || out.Page != "agent-b" || out.URL != testPageURL+"b" {
		t.Fatalf("navigate agent-b = %+v", out)
	}
	if got := strings.Join(pa.calls, ","); got != "open:"+testPageURL+"a" {
		t.Errorf("agent-a calls = %v", pa.calls)
	}
	if got := strings.Join(pb.calls, ","); got != "open:"+testPageURL+"b" {
		t.Errorf("agent-b calls = %v", pb.calls)
	}
	if len(r.browser.calls) != 0 {
		t.Errorf("default page was touched by labeled pages: %v", r.browser.calls)
	}

	// Viewport pin is per page.
	callTool(t, r.client, toolSetViewport, map[string]any{"page": "agent-a", "width": 375, "height": 667, "mobile": true})
	callTool(t, r.client, toolSetViewport, map[string]any{"page": "agent-b", "width": 900, "height": 600})
	if pa.vpW != 375 || pa.vpH != 667 || !pa.mobile {
		t.Errorf("agent-a viewport = %dx%d mobile=%v", pa.vpW, pa.vpH, pa.mobile)
	}
	if pb.vpW != 900 || pb.vpH != 600 || pb.mobile {
		t.Errorf("agent-b viewport = %dx%d mobile=%v", pb.vpW, pb.vpH, pb.mobile)
	}
	if r.browser.vpW != 0 {
		t.Errorf("default viewport changed: %d", r.browser.vpW)
	}

	// Diff baseline is per page: both first calls store a baseline.
	da1 := asserting[diffOut](t, callTool(t, r.client, toolDiff, map[string]any{"page": "agent-a"}))
	da2 := asserting[diffOut](t, callTool(t, r.client, toolDiff, map[string]any{"page": "agent-a"}))
	db1 := asserting[diffOut](t, callTool(t, r.client, toolDiff, map[string]any{"page": "agent-b"}))
	db2 := asserting[diffOut](t, callTool(t, r.client, toolDiff, map[string]any{"page": "agent-b"}))
	if !da1.BaselineSet || !db1.BaselineSet {
		t.Fatalf("baselines not independent: a1=%+v b1=%+v", da1, db1)
	}
	if da2.Changed == 0 || db2.Changed == 0 {
		t.Errorf("diff did not compare each page's own baseline: a2=%+v b2=%+v", da2, db2)
	}

	// Recordings are per page: both pages can hold their own active take.
	startA := asserting[recordStartOut](t, callTool(t, r.client, toolRecordStart, map[string]any{"page": "agent-a"}))
	startB := asserting[recordStartOut](t, callTool(t, r.client, toolRecordStart, map[string]any{"page": "agent-b"}))
	if !startA.OK || !startB.OK {
		t.Fatalf("record starts: a=%+v b=%+v", startA, startB)
	}
	if pa.active == nil || pa.active.stopped || pb.active == nil || pb.active.stopped {
		t.Fatalf("expected both pages recording: a=%+v b=%+v", pa.active, pb.active)
	}
	stopA := asserting[recordStopOut](t, callTool(t, r.client, toolRecordStop, map[string]any{"page": "agent-a"}))
	if !stopA.OK || !stopA.Stopped {
		t.Errorf("stop agent-a = %+v", stopA)
	}
	if pb.active == nil || pb.active.stopped {
		t.Errorf("stopping agent-a stopped agent-b's take")
	}
	framesB := asserting[recordFramesOut](t, callTool(t, r.client, toolRecordFrames, map[string]any{"page": "agent-b"}))
	if !framesB.OK || !framesB.Active {
		t.Errorf("agent-b take should still be active: %+v", framesB)
	}
	stopB := asserting[recordStopOut](t, callTool(t, r.client, toolRecordStop, map[string]any{"page": "agent-b"}))
	if !stopB.OK || !stopB.Stopped {
		t.Errorf("stop agent-b = %+v", stopB)
	}

	// Console retention is per page.
	pa.console = []browser.ConsoleEntry{{Type: "error", Text: "agent-a boom", TimestampMs: 100}}
	pb.console = []browser.ConsoleEntry{}
	logsA := asserting[logsOut](t, callTool(t, r.client, toolLogs, map[string]any{"page": "agent-a"}))
	if len(logsA.Console) != 1 || logsA.Console[0].Text != "agent-a boom" {
		t.Errorf("agent-a console = %+v", logsA.Console)
	}
	logsB := asserting[logsOut](t, callTool(t, r.client, toolLogs, map[string]any{"page": "agent-b"}))
	if len(logsB.Console) != 0 {
		t.Errorf("agent-b console leaked agent-a entries: %+v", logsB.Console)
	}

	// Closing agent-a leaves agent-b usable.
	closed := asserting[closePageOut](t, callTool(t, r.client, toolClosePage, map[string]any{"page": "agent-a"}))
	if !closed.Closed {
		t.Fatalf("close agent-a = %+v", closed)
	}
	if out := asserting[navigateOut](t, callTool(t, r.client, toolNavigate, map[string]any{
		"page": "agent-b", "url": testPageURL + "still",
	})); !out.OK {
		t.Errorf("agent-b after closing agent-a = %+v", out)
	}
}

// TestTwoMCPConnectionsGetSeparatePages verifies the default isolation over
// real Streamable HTTP: two MCP clients connected to the same server without
// any page argument work on their own pages (keyed by Mcp-Session-Id)
// instead of sharing one tab.
func TestTwoMCPConnectionsGetSeparatePages(t *testing.T) {
	dir := t.TempDir()
	template := &fakeBrowser{projDir: dir, running: true}
	pool := newFakePool(template)
	httpSrv := httptest.NewServer(Handler(func() *Capability {
		return &Capability{Browser: pool, Version: "v3-test"}
	}))
	t.Cleanup(httpSrv.Close)
	connect := func() *mcp.ClientSession {
		t.Helper()
		cl := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
		cs, err := cl.Connect(context.Background(), &mcp.StreamableClientTransport{
			Endpoint:             httpSrv.URL,
			DisableStandaloneSSE: true,
		}, nil)
		if err != nil {
			t.Fatalf("client connect: %v", err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		return cs
	}
	c1 := connect()
	c2 := connect()
	if c1.ID() == "" || c2.ID() == "" {
		t.Fatalf("Streamable HTTP sessions have empty IDs: c1=%q c2=%q", c1.ID(), c2.ID())
	}
	if c1.ID() == c2.ID() {
		t.Fatalf("two MCP connections share session ID %q", c1.ID())
	}

	callTool(t, c1, toolNavigate, map[string]any{"url": testPageURL + "one"})
	callTool(t, c2, toolNavigate, map[string]any{"url": testPageURL + "two"})

	p1 := pool.ensure(c1.ID())
	p2 := pool.ensure(c2.ID())
	if got := strings.Join(p1.calls, ","); got != "open:"+testPageURL+"one" {
		t.Errorf("client 1 page calls = %v", p1.calls)
	}
	if got := strings.Join(p2.calls, ","); got != "open:"+testPageURL+"two" {
		t.Errorf("client 2 page calls = %v", p2.calls)
	}
}
