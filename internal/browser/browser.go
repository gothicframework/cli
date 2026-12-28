// Package browser wraps the go-rod automation library into the small surface
// the CLI dev session needs: one managed browser process, one isolated page
// per named session, an origin allowlist, and a small set of scripted action
// primitives.
//
// The browser is launched through rod's leakless wrapper (github.com/ysmood/
// leakless): a watcher process babysits the child, so when the CLI dies
// without running its cleanup, leakless reaps the browser anyway — no Chrome
// process is ever left behind. Each named page session gets its own tab inside
// its own incognito browser context (cookies, storage, viewport and console
// isolated from the other sessions), while the browser process itself is
// shared. The browser closes after an idle period and relaunches transparently
// on the next use; session pages are recreated lazily on their next call.
//
// An origin allowlist guards every navigation: only loopback hosts on the
// configured dev-server ports may be opened; anything else is refused before
// the browser is even touched.
//
// This package produces no user-facing output by design; callers report
// failures to their own channels.
package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
)

// Defaults for the options a caller may override.
const (
	// DefaultIdleAfter is how long the browser stays up with no activity
	// before it is closed. The next call relaunches it.
	DefaultIdleAfter = 5 * time.Minute

	// DefaultStepTimeout bounds each individual scripted action step.
	DefaultStepTimeout = 15 * time.Second

	// DefaultUserDataDir keeps cookies and localStorage across relaunches so
	// session state survives a headless toggle or an idle shutdown. It is
	// relative to the CLI's working directory, which is the user's project
	// root in a dev session.
	DefaultUserDataDir = ".gothicCli/mcp/state/browser-profile"

	// SettleQuiet is the quiet window WaitStable requires before a navigation
	// counts as settled.
	SettleQuiet = 200 * time.Millisecond
)

// DefaultSession is the session name the Manager's compatibility methods and
// the visible dev browser page use. Named agent pages use their own labels.
const DefaultSession = "main"

// PageInfo describes one live named page session for the pages tool.
type PageInfo struct {
	Name      string `json:"name"`
	URL       string `json:"url,omitempty"`
	Recording bool   `json:"recording,omitempty"`
}

// NormalizePageName validates a page/session label. An empty label selects
// the Manager's default session. Labels are short and URL-safe so they can
// also name the per-session artifact directory.
func NormalizePageName(name string) (string, error) {
	n := strings.TrimSpace(name)
	if n == "" {
		return DefaultSession, nil
	}
	if len(n) > 64 {
		return "", fmt.Errorf("invalid page label %q: at most 64 characters", n)
	}
	for _, r := range n {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' || r == ':' {
			continue
		}
		return "", fmt.Errorf("invalid page label %q: use letters, digits, '-', '_', '.', ':'", n)
	}
	if n == "." || n == ".." {
		return "", fmt.Errorf("invalid page label %q", n)
	}
	return n, nil
}

// Options configures a Manager. Callers use NewOptions to get the
// production defaults (headless on, download off).
type Options struct {
	// Headless runs the browser without a window. Toggling it relaunches the
	// profile in the other mode; see SetHeadless.
	Headless bool

	// AllowDownload lets the manager download rod's pinned-revision Chromium
	// when launcher.LookPath finds no installed browser. The download lands
	// under the CLI cache dir (see browserDownloadDir). Tests leave this
	// false so a machine without a browser skips instead of downloading.
	AllowDownload bool

	// UserDataDir for the browser profile, keeping cookies across relaunches.
	// Empty takes DefaultUserDataDir (relative to the process working
	// directory, which for the CLI is the user's project root).
	UserDataDir string

	// IdleAfter overrides DefaultIdleAfter when positive.
	IdleAfter time.Duration

	// StepTimeout overrides DefaultStepTimeout when positive.
	StepTimeout time.Duration

	// PinResizePoll overrides the pinned-viewport user-resize watch interval
	// when positive. Tests shorten it; production leaves it zero and takes
	// the package default.
	PinResizePoll time.Duration

	// BinPath forces a specific browser executable, bypassing
	// launcher.LookPath and downloads. A test seam; production leaves it
	// empty.
	BinPath string
}

// NewOptions returns the production defaults: headless on.
func NewOptions() Options {
	return Options{Headless: true}
}

// Manager owns the managed browser lifecycle: one browser process shared by
// independently locked named page sessions, the idle close, and shutdown.
// Operations on different sessions run in parallel; operations on the same
// session serialize on that session's mutex.
type Manager struct {
	opts Options
	// sessionCtx is the dev session context: cancelling it marks in-flight
	// page operations cancelled.
	sessionCtx context.Context

	allowMu sync.Mutex
	allowed map[string]bool

	mu         sync.Mutex
	browser    *rod.Browser
	uiLauncher *launcher.Launcher
	launchOpts Options
	sessions   map[string]*pageSession
	idleTimer  *time.Timer
	closed     bool
	generation uint64
	homeURL    string
}

// pageSession is one named agent page: its own isolated tab/context plus the
// state that belongs to that page (viewport pin, console ring, active take).
type pageSession struct {
	m         *Manager
	key       string
	isDefault bool

	mu         sync.Mutex
	page       *rod.Page
	context    *rod.Browser // incognito context owner for non-default sessions
	generation uint64       // browser generation the page belongs to
	lastURL    string

	// pinned is the device-metrics override SetViewport armed on the page
	// (nil = the browser's own window size). It outlives navigations and is
	// re-applied on every relaunch; ClearViewport lifts it; a manual window
	// resize by the maintainer lifts it too on the default session (see
	// pinWatch). frameOverhead is the launch-time window-frame cost (outer
	// minus content), measured while no override is armed, so a pin can size
	// the outer window exactly.
	pinned         *proto.EmulationSetDeviceMetricsOverride
	pinnedEmulates bool
	pinWatchStop   chan struct{}
	frameOverhead  frameOverhead

	// console is the retained page-console ring (see console.go); consoleMu
	// guards it.
	consoleMu sync.Mutex
	console   []ConsoleEntry
}

// Session is a handle to one named page session. Its methods are safe for
// concurrent use; calls on the same Session serialize, calls on different
// Sessions run in parallel.
type Session struct {
	ps *pageSession
}

// Name returns the session's page label.
func (s *Session) Name() string { return s.ps.key }

// New creates a Manager hung off sessionCtx. Nothing is launched here; the
// first Open, Act, or EnsureStarted call launches.
func New(sessionCtx context.Context, opts Options) *Manager {
	return &Manager{
		opts:       opts,
		sessionCtx: sessionCtx,
		allowed:    map[string]bool{},
		sessions:   map[string]*pageSession{},
	}
}

// SetAllowedHostPorts replaces the origin allowlist with host:port pairs such
// as "localhost:3000". Ports not on the list are refused; non-local hosts are
// always refused regardless of the list.
func (m *Manager) SetAllowedHostPorts(hostPorts []string) {
	m.allowMu.Lock()
	defer m.allowMu.Unlock()
	m.allowed = make(map[string]bool, len(hostPorts))
	for _, hp := range hostPorts {
		m.allowed[hp] = true
	}
}

// AllowHostPort adds one host:port pair to the origin allowlist.
func (m *Manager) AllowHostPort(hostPort string) {
	m.allowMu.Lock()
	defer m.allowMu.Unlock()
	if m.allowed == nil {
		m.allowed = map[string]bool{}
	}
	m.allowed[hostPort] = true
}

// checkURL validates a navigation target against the allowlist: only http(s)
// URLs on a loopback host whose host:port is on the list are allowed. With an
// empty list, any loopback port is allowed; the production session always
// installs its explicit dev-port list.
func (m *Manager) checkURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid URL %q: %w", rawURL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("refusing to navigate to %q: the managed browser only opens http/https dev origins", rawURL)
	}
	host := u.Hostname()
	if host != "localhost" && host != "127.0.0.1" {
		return fmt.Errorf("refusing to navigate to %q: the managed browser only opens the local dev origin", rawURL)
	}
	m.allowMu.Lock()
	defer m.allowMu.Unlock()
	if len(m.allowed) > 0 && !m.allowed[u.Host] {
		return fmt.Errorf("refusing to navigate to %q: the dev server is not on the managed-browser allowlist", rawURL)
	}
	return nil
}

// Page returns the named session handle, creating its state lazily. The
// label is validated; an empty label selects DefaultSession.
func (m *Manager) Page(name string) (*Session, error) {
	key, err := NormalizePageName(name)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions == nil {
		m.sessions = map[string]*pageSession{}
	}
	ps := m.sessions[key]
	if ps == nil {
		ps = &pageSession{m: m, key: key, isDefault: key == DefaultSession}
		m.sessions[key] = ps
	}
	return &Session{ps: ps}, nil
}

// defaultPage returns the Manager's default session handle.
func (m *Manager) defaultPage() *Session {
	s, _ := m.Page(DefaultSession)
	return s
}

// Pages lists the named sessions that currently have an open page.
func (m *Manager) Pages() []PageInfo {
	m.mu.Lock()
	all := make([]*pageSession, 0, len(m.sessions))
	for _, ps := range m.sessions {
		all = append(all, ps)
	}
	m.mu.Unlock()
	sort.Slice(all, func(i, j int) bool { return all[i].key < all[j].key })
	out := make([]PageInfo, 0, len(all))
	for _, ps := range all {
		ps.mu.Lock()
		if ps.page == nil || ps.generation != ps.m.currentGeneration() {
			ps.mu.Unlock()
			continue
		}
		info := PageInfo{Name: ps.key, URL: ps.lastURL}
		ps.mu.Unlock()
		info.Recording = activeTakeFor(ps) != nil
		out = append(out, info)
	}
	return out
}

// ClosePage closes one named session's page/context and forgets it. Other
// pages stay alive. A missing page is an error.
func (m *Manager) ClosePage(name string) error {
	key, err := NormalizePageName(name)
	if err != nil {
		return err
	}
	m.mu.Lock()
	ps := m.sessions[key]
	m.mu.Unlock()
	if ps == nil {
		return fmt.Errorf("no such page %q", key)
	}
	ps.mu.Lock()
	if take := activeTakeFor(ps); take != nil {
		take.shutdown(stopRequest{reason: endReasonStopped}, 5*time.Second)
	}
	ps.stopPinWatcherLocked()
	ps.closePageLocked()
	ps.mu.Unlock()
	m.mu.Lock()
	if m.sessions[key] == ps {
		delete(m.sessions, key)
	}
	m.mu.Unlock()
	return nil
}

// currentGeneration reads the browser generation under the manager lock.
func (m *Manager) currentGeneration() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.generation
}

// isClosed reports whether the manager is closed.
func (m *Manager) isClosed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

// isHeadless reports the current browser mode under the manager lock.
func (m *Manager) isHeadless() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.opts.Headless
}

// ensureBrowserLocked launches the shared browser process if it is not up.
// Callers hold m.mu.
func (m *Manager) ensureBrowserLocked() error {
	if m.closed {
		return fmt.Errorf("browser manager is closed")
	}
	if m.browser != nil {
		return nil
	}
	bin, err := m.resolveBin()
	if err != nil {
		return err
	}

	userDataDir := m.opts.UserDataDir
	if userDataDir == "" {
		userDataDir = DefaultUserDataDir
	}
	// Ensure the profile dir exists before Chrome maps it: Chrome fails to
	// start when its profile directory is inside a missing parent.
	if err := os.MkdirAll(userDataDir, 0o755); err != nil {
		return fmt.Errorf("create browser profile dir %s: %w", userDataDir, err)
	}

	l := launcher.New().
		Bin(bin).
		Headless(m.opts.Headless).
		UserDataDir(userDataDir).
		Context(m.sessionCtx)

	controlURL, err := l.Launch()
	if err != nil {
		return fmt.Errorf("launch managed browser: %w", err)
	}

	b := rod.New().ControlURL(controlURL).Context(m.sessionCtx)
	if err := b.Connect(); err != nil {
		l.Kill()
		return fmt.Errorf("connect to managed browser: %w", err)
	}

	m.browser = b
	m.uiLauncher = l
	m.launchOpts = m.opts
	m.generation++
	return nil
}

// resolveBin finds a browser executable: an explicit BinPath override, then
// launcher.LookPath over the OS-installed browsers, then — only when
// downloads are allowed — rod's pinned-revision Chromium placed under the CLI
// cache dir.
func (m *Manager) resolveBin() (string, error) {
	if m.opts.BinPath != "" {
		return m.opts.BinPath, nil
	}
	if bin, ok := launcher.LookPath(); ok {
		return bin, nil
	}
	if !m.opts.AllowDownload {
		return "", errors.New("no browser binary found (launcher.LookPath); install Chrome, Chromium, or Edge, or enable the pinned-browser download")
	}
	b := launcher.NewBrowser()
	b.RootDir = browserDownloadDir()
	b.Logger = nil // download progress goes nowhere; only the error surfaces
	bin, err := b.Get()
	if err != nil {
		return "", fmt.Errorf("download pinned browser into %s: %w", b.RootDir, err)
	}
	return bin, nil
}

// browserDownloadDir mirrors the CLI's other binary caches: GOTHIC_CLI_CACHE_DIR
// when set, else the OS user cache dir, always under a gothic-cli/browser
// subtree so the pinned-revision Chromium lives beside the Tailwind/TinyGo
// tool binaries. Rod's Browser.RootDir accepts any writable directory.
func browserDownloadDir() string {
	if dir := os.Getenv("GOTHIC_CLI_CACHE_DIR"); dir != "" {
		return filepath.Join(dir, "gothic-cli", "browser")
	}
	if base, err := os.UserCacheDir(); err == nil {
		return filepath.Join(base, "gothic-cli", "browser")
	}
	// No cache dir available; fall back to rod's own default location.
	return launcher.DefaultBrowserDir
}

// ensurePageLocked returns this session's live page, relaunching the browser
// or recreating the page when its generation is stale. Callers hold ps.mu.
func (ps *pageSession) ensurePageLocked(navigateHome bool) (*rod.Page, error) {
	m := ps.m
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, fmt.Errorf("browser manager is closed")
	}
	if ps.page != nil && ps.generation == m.generation && m.browser != nil {
		page := ps.page
		m.mu.Unlock()
		return page, nil
	}
	// A relaunch invalidated the old page/context; forget the dead handles.
	ps.stopPinWatcherLocked()
	ps.page = nil
	ps.context = nil
	if err := m.ensureBrowserLocked(); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	var page *rod.Page
	var ctxBrowser *rod.Browser
	var err error
	if ps.isDefault {
		page, err = m.browser.Page(proto.TargetCreateTarget{})
	} else {
		ctxBrowser, err = m.browser.Incognito()
		if err == nil {
			page, err = ctxBrowser.Page(proto.TargetCreateTarget{})
			if err != nil {
				_ = ctxBrowser.Close()
				ctxBrowser = nil
			}
		}
	}
	if err != nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("open page %q: %w", ps.key, err)
	}
	ps.page = page
	ps.context = ctxBrowser
	ps.generation = m.generation
	home := m.homeURL
	headless := m.opts.Headless
	m.mu.Unlock()

	// A pinned viewport survives relaunches: re-apply the override to the
	// fresh target. Window sizing is only used by the default session; agent
	// pages always use a per-page device-metrics override so their geometry
	// never moves the shared window.
	if ps.pinned != nil {
		if ps.pinnedEmulates || !ps.isDefault {
			_ = ps.pinned.Call(page)
		} else if !headless {
			_ = pinWindowTo(page, ps.pinned.Width, ps.pinned.Height)
		}
		if !headless && ps.isDefault && !ps.pinnedEmulates {
			ps.startPinWatchLocked()
		}
	} else if ps.isDefault {
		// Measure the frame overhead on a clean, unpinned default page; the
		// default session's headful window is the maintainer's canvas and is
		// maximized so the first paint fills the screen.
		ps.frameOverhead = measureFrameOverhead(page)
		if !headless {
			if info, err := (proto.BrowserGetWindowForTarget{}).Call(page); err == nil {
				_ = (proto.BrowserSetWindowBounds{
					WindowID: info.WindowID,
					Bounds:   &proto.BrowserBounds{WindowState: proto.BrowserWindowStateMaximized},
				}).Call(page)
				// The renderer can lag a fresh maximize (a Linux-Chrome
				// native-window/layout desync); the page is still blank here,
				// so the relayout kick and its reload cost nothing and the
				// first paint already fills the screen.
				time.Sleep(150 * time.Millisecond)
				_ = forceRelayout(page)
			}
		}
	}

	// Retain the page's console errors/warnings for the audit and logs tools.
	ps.subscribeConsole(page)
	ps.lastURL = ""

	if navigateHome && home != "" && ps.lastURL == "" {
		if err := ps.gotoLocked(page, home); err != nil {
			return nil, err
		}
	}
	return page, nil
}

// closePageLocked tears down this session's page/context only. Callers hold
// ps.mu.
func (ps *pageSession) closePageLocked() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if ps.page != nil {
		_ = ps.page.Context(ctx).Close()
	}
	if ps.context != nil {
		_ = ps.context.Context(ctx).Close()
	}
	ps.page = nil
	ps.context = nil
	ps.lastURL = ""
	ps.pinned = nil
	ps.pinnedEmulates = false
}

// Open navigates the named page to rawURL, launching the browser first if
// needed. The allowlist gates the URL before anything is launched.
func (s *Session) Open(rawURL string) error {
	ps := s.ps
	if err := ps.m.checkURL(rawURL); err != nil {
		return err
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	page, err := ps.ensurePageLocked(false)
	if err != nil {
		return err
	}
	if err := ps.gotoLocked(page, rawURL); err != nil {
		return err
	}
	ps.noteHome(rawURL)
	ps.m.armIdle()
	return nil
}

// noteHome records the dev app's home URL for sessions created later. The
// default session always tracks its latest open; a first Open anywhere seeds
// an empty home.
func (ps *pageSession) noteHome(rawURL string) {
	m := ps.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if ps.isDefault || m.homeURL == "" {
		m.homeURL = rawURL
	}
}

// gotoLocked navigates and waits for the page to settle, bounded by the
// step-timeout context so a page that never settles cannot hang a caller.
// Callers hold ps.mu.
func (ps *pageSession) gotoLocked(page *rod.Page, rawURL string) error {
	m := ps.m
	budget := m.stepTimeout()
	ctx, cancel := context.WithTimeout(m.sessionCtx, budget)
	defer cancel()
	p := page.Context(ctx)
	if err := p.Navigate(rawURL); err != nil {
		return fmt.Errorf("navigate to %s: %w", rawURL, err)
	}
	// WaitStable waits for load plus a quiet window; the context above is the
	// hard bound if the page never settles.
	if err := p.WaitStable(SettleQuiet); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("navigate to %s timed out after %s", rawURL, budget)
		}
		return fmt.Errorf("wait for %s to settle: %w", rawURL, err)
	}
	ps.lastURL = rawURL
	return nil
}

// Open navigates the default session to rawURL.
func (m *Manager) Open(rawURL string) error {
	return m.defaultPage().Open(rawURL)
}

// stepTimeout returns the configured per-step budget.
func (m *Manager) stepTimeout() time.Duration {
	if m.opts.StepTimeout > 0 {
		return m.opts.StepTimeout
	}
	return DefaultStepTimeout
}

// idleAfter returns the configured idle budget.
func (m *Manager) idleAfter() time.Duration {
	if m.opts.IdleAfter > 0 {
		return m.opts.IdleAfter
	}
	return DefaultIdleAfter
}

// armIdle pushes the browser-wide idle close forward.
func (m *Manager) armIdle() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.armIdleLocked()
}

// armIdleLocked schedules the idle close. Callers hold m.mu.
func (m *Manager) armIdleLocked() {
	if m.idleTimer != nil {
		m.idleTimer.Stop()
	}
	m.idleTimer = time.AfterFunc(m.idleAfter(), m.idleClose)
}

// idleClose runs from the timer goroutine: it tears the browser down and
// marks every session stale so the next call relaunches.
func (m *Manager) idleClose() {
	m.mu.Lock()
	defer m.mu.Unlock()
	// A Close (shutdown) or a fresh call in between wins over this stale fire.
	if m.closed || m.browser == nil {
		return
	}
	m.closeBrowserLocked()
}

// closeBrowserLocked tears down the browser process. Rod is leakless, so even
// if a teardown step errors nothing is left running. Callers hold m.mu. The
// browser and launcher fields become nil; session page handles turn stale via
// the bumped generation and are recreated lazily.
func (m *Manager) closeBrowserLocked() {
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	// Teardown uses a fresh short context: the session context may already be
	// cancelling when Close runs on the shutdown path.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if m.browser != nil {
		if err := m.browser.Context(ctx).Close(); err != nil {
			// The CDP connection may already be gone; make sure the process
			// itself is gone before giving up.
			if m.uiLauncher != nil {
				m.uiLauncher.Kill()
			}
		}
	}
	m.browser = nil
	m.uiLauncher = nil
	m.generation++
}

// Close tears the browser down and marks the manager unusable. Safe to call
// more than once; concurrent calls serialize on the manager mutex.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.closed = true
	m.closeBrowserLocked()
}

// EnsureStarted launches the browser and default page without navigating.
// The dev command calls it at session start so the first tool call never
// pays the launch latency.
func (m *Manager) EnsureStarted() error {
	s := m.defaultPage()
	s.ps.mu.Lock()
	defer s.ps.mu.Unlock()
	_, err := s.ps.ensurePageLocked(false)
	if err != nil {
		return err
	}
	m.armIdle()
	return nil
}

// Running reports whether the browser process is currently up.
func (m *Manager) Running() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.browser != nil
}

// SetViewport pins the session's viewport configuration until ClearViewport
// or, on the default headful session, the maintainer's own window resize:
//
//   - default headful desktop: the REAL WINDOW is resized until its real
//     content area equals the requested pair — the window IS the page and
//     dead space is impossible.
//   - headless, mobile, or any non-default agent session: CDP's
//     device-metrics override emulates the pair. Agent pages never resize the
//     shared window, so one page's viewport cannot move another page.
//
// A non-positive height keeps the current pair; CDP emulation resets both
// dimensions at once, so the pin resolves an explicit height.
func (s *Session) SetViewport(width, height int, mobile bool) error {
	ps := s.ps
	if width <= 0 {
		return errors.New("set viewport: width must be a positive pixel count")
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	page, err := ps.ensurePageLocked(false)
	if err != nil {
		return err
	}
	headless := ps.m.isHeadless()
	windowPin := !headless && ps.isDefault && !mobile

	// Default headful desktop pin: the ONLY mechanism is a real window resize.
	if windowPin {
		if height <= 0 {
			inner, err := realDims(page)
			if err != nil {
				return err
			}
			height = int(inner[1])
		}
		ps.pinned = &proto.EmulationSetDeviceMetricsOverride{Width: width, Height: height}
		ps.pinnedEmulates = false
		if err := pinWindowTo(page, width, height); err != nil {
			ps.pinned = nil
			return err
		}
		ps.stopPinWatcherLocked()
		ps.startPinWatchLocked()
		ps.m.armIdle()
		return nil
	}

	// Emulated pin (headless, any agent session, or default headful mobile):
	// CDP device-metrics override.
	if height <= 0 {
		dims, err := viewportDims(page)
		if err != nil {
			return err
		}
		height = int(dims[1])
	}
	ovr := proto.EmulationSetDeviceMetricsOverride{
		Width:             width,
		Height:            height,
		DeviceScaleFactor: 1,
		Mobile:            mobile,
	}
	// Default headful mobile: resize the REAL window FIRST, with no
	// emulation armed — the feedback loop reads the honest content area and
	// lands the window as close to (width, height) as the window manager
	// allows; then arm the override and blend the leftover strip.
	if !headless && ps.isDefault {
		ps.frameOverhead = measureFrameOverhead(page)
		if err := pinWindowTo(page, width, height); err != nil {
			return err
		}
	}
	if err := ovr.Call(page); err != nil {
		return fmt.Errorf("pin viewport %dx%d: %w", width, height, err)
	}
	ps.pinned = &ovr
	ps.pinnedEmulates = true
	if !headless && ps.isDefault {
		matchWebviewBackground(page)
		ps.stopPinWatcherLocked()
		ps.startPinWatchLocked()
	}
	ps.m.armIdle()
	return nil
}

// SetViewport pins the default session's viewport.
func (m *Manager) SetViewport(width, height int, mobile bool) error {
	return m.defaultPage().SetViewport(width, height, mobile)
}

// ClearViewport lifts a pinned override. On the default headful session the
// real window returns to maximized; on other sessions only that page's
// emulation is cleared.
func (s *Session) ClearViewport() error {
	ps := s.ps
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.stopPinWatcherLocked()
	if ps.page != nil && ps.generation == ps.m.currentGeneration() {
		// SetViewport(nil) issues Emulation.clearDeviceMetricsOverride.
		if err := ps.page.SetViewport(nil); err != nil {
			return fmt.Errorf("clear viewport: %w", err)
		}
		// Headful default: the window goes back to maximized (its own real
		// viewport), so manual resizing by the maintainer is live again.
		if !ps.m.isHeadless() && ps.isDefault {
			if info, err := (proto.BrowserGetWindowForTarget{}).Call(ps.page); err == nil {
				_ = (proto.BrowserSetWindowBounds{
					WindowID: info.WindowID,
					Bounds:   &proto.BrowserBounds{WindowState: proto.BrowserWindowStateMaximized},
				}).Call(ps.page)
			}
		}
		ps.m.armIdle()
	}
	ps.pinned = nil
	ps.pinnedEmulates = false
	return nil
}

// ClearViewport lifts the default session's viewport pin.
func (m *Manager) ClearViewport() error {
	return m.defaultPage().ClearViewport()
}

// pinResizePollInterval is how often the pinned-viewport watcher reads the
// window's outer size to detect a maintainer's manual resize. Package-level
// so tests can shorten it.
var pinResizePollInterval = 400 * time.Millisecond

// pinResizePoll returns the watcher tick, honoring the test override. Callers
// hold ps.mu.
func (ps *pageSession) pinResizePoll() time.Duration {
	if ps.m.opts.PinResizePoll > 0 {
		return ps.m.opts.PinResizePoll
	}
	return pinResizePollInterval
}

// startPinWatchLocked, called after the default session's headful pin is
// armed, starts the watcher that keeps the MAINTAINER in control: whenever
// the real window is resized by hand (drag handle, snap, restore, maximize),
// the emulation is lifted so the page mirrors the window again. The window's
// own size is never touched by the watcher — the maintainer's geometry
// stands. The watcher also clears an UNTRACKED override (a capture error path
// or a foreign tool can leave one armed while ps.pinned is nil): clearing an
// override that isn't armed is a harmless no-op. Callers hold ps.mu. When the
// pin is armed and nothing changed, the watcher exits silently at pin clear,
// teardown, or manager close.
func (ps *pageSession) startPinWatchLocked() {
	if ps.m.isHeadless() || ps.pinWatchStop != nil || ps.page == nil {
		return
	}
	stop := make(chan struct{})
	ps.pinWatchStop = stop
	page := ps.page
	gen := ps.generation
	poll := ps.pinResizePoll()
	go func() {
		// Settle first: after a programmatic unmaximize the WM (e.g. GNOME
		// restore-tiling, snap decisions) keeps adjusting the frame for a few
		// hundred ms. A baseline taken during that dance would read as the
		// maintainer's hands and lift the pin spuriously — adopt the baseline
		// only once the outer size is stable across the settle tick, bounded
		// by the budget.
		// settle tick AND budget scale with the poll interval so tests
		// (60ms poll) settle quickly while production (400ms) waits out the
		// window-manager's restore-tiling dance.
		settle := time.NewTicker(poll)
		defer settle.Stop()
		budget := time.Now().Add(8 * poll)
		last, ok := ps.watcherOuterDims(page, gen)
		if !ok {
			return
		}
		for time.Now().Before(budget) {
			select {
			case <-stop:
				return
			case <-settle.C:
			}
			cur, ok := ps.watcherOuterDims(page, gen)
			if !ok {
				return
			}
			if cur[0] == last[0] && cur[1] == last[1] {
				break
			}
			last = cur
		}
		ticker := time.NewTicker(poll)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
			ps.mu.Lock()
			select {
			case <-stop:
				ps.mu.Unlock()
				return
			default:
			}
			if ps.pinned == nil || ps.page != page || ps.generation != gen || ps.m.isClosed() {
				ps.mu.Unlock()
				return
			}
			dims, err := outerDims(page)
			if err == nil && (dims[0] != last[0] || dims[1] != last[1]) {
				// The maintainer moved the window: lift the emulation —
				// even the untracked-armed case, since clearing a clear is
				// a no-op. The window keeps its new geometry. A fresh
				// measurement of the frame overhead is honest from here:
				// the override for our pin is now (or just) gone.
				last = dims
				_ = page.SetViewport(nil)
				ps.pinned = nil
				ps.frameOverhead = measureFrameOverhead(page)
				ps.stopPinWatcherLocked()
				ps.mu.Unlock()
				return
			}
			ps.mu.Unlock()
		}
	}()
}

// watcherOuterDims reads the window's outer size for the watcher. ok=false
// ends the watcher contract (bad read, different page, pin gone, closed).
func (ps *pageSession) watcherOuterDims(page *rod.Page, gen uint64) ([2]int, bool) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.pinned == nil || ps.page != page || ps.generation != gen || ps.m.isClosed() {
		return [2]int{}, false
	}
	dims, err := outerDims(page)
	if err != nil {
		return [2]int{}, false
	}
	return dims, true
}

// stopPinWatcherLocked stops the user-resize watcher. Callers hold ps.mu.
func (ps *pageSession) stopPinWatcherLocked() {
	if ps.pinWatchStop != nil {
		close(ps.pinWatchStop)
		ps.pinWatchStop = nil
	}
}

// outerDims reads the window's REAL outer size — width and height only, so a
// window move without a resize does not count as maintainer action.
func outerDims(page *rod.Page) ([2]int, error) {
	res, err := page.Eval(`() => JSON.stringify({ow: outerWidth, oh: outerHeight})`)
	if err != nil {
		return [2]int{}, fmt.Errorf("read outer dims: %w", err)
	}
	var raw struct{ OW, OH float64 }
	if json.Unmarshal([]byte(res.Value.Str()), &raw) != nil {
		return [2]int{}, fmt.Errorf("parse outer dims")
	}
	return [2]int{int(raw.OW), int(raw.OH)}, nil
}

func absInt(a int) int {
	if a < 0 {
		return -a
	}
	return a
}

// realDims reads the page's real innerWidth/innerHeight — honest only while
// no CDP device-metrics override is armed.
func realDims(page *rod.Page) ([2]float64, error) {
	res, err := page.Eval(`() => JSON.stringify({w: innerWidth, h: innerHeight})`)
	if err != nil {
		return [2]float64{}, fmt.Errorf("read real viewport: %w", err)
	}
	var raw struct{ W, H float64 }
	if json.Unmarshal([]byte(res.Value.Str()), &raw) != nil {
		return [2]float64{}, fmt.Errorf("parse real viewport")
	}
	return [2]float64{raw.W, raw.H}, nil
}

// pinWindowTo sizes the real window to the requested content pair.
func pinWindowTo(page *rod.Page, width, height int) error {
	ok := pinWindowFeedback(page, width, height)
	if ok {
		return nil
	}
	// The renderer sometimes desyncs from the native window on Linux WMs: the
	// window reports the requested bounds while the page layout (innerWidth/
	// innerHeight) stays frozen at an older size, which reads as "huge window,
	// tiny canvas". A forced relayout — a brief emulation cycle plus a reload
	// (the page re-inits at the current window) — resyncs it; then converge.
	_ = forceRelayout(page)
	_ = pinWindowFeedback(page, width, height)
	return nil
}

// pinWindowFeedback resizes the real window until its real content area equals
// (width, height) a pixel. A converging feedback loop, deliberately NOT
// arithmetic on measured frames: report units differ between displays
// (physical px outside, CSS px inside), scale factors differ, and window
// managers choreograph; each pass reads the POST-set state and corrects the
// remaining error, so any fixed gap (scale factor, frame units, WM margins)
// cancels algebraically. At most pinWindowMaxPasses passes; reported false
// when the passes end with the pair still off (the caller then relayouts).
// The window ends normal: maximize and an exact size contradict.
func pinWindowFeedback(page *rod.Page, width, height int) bool {
	const maxPasses = 3
	for pass := 0; pass < maxPasses; pass++ {
		// Give the window manager a beat before each read so the POST-set
		// state is what this pass measures (the source of convergence).
		if pass > 0 {
			time.Sleep(150 * time.Millisecond)
		}
		inner, err := realDims(page)
		if err != nil {
			return false
		}
		dw := width - int(inner[0])
		dh := height - int(inner[1])
		if pass > 0 && absInt(dw) <= 2 && absInt(dh) <= 2 {
			// Converged — or the WM refuses a finer step; stand pat.
			return true
		}
		info, err := (proto.BrowserGetWindowForTarget{}).Call(page)
		if err != nil {
			return false
		}
		newW := width
		newH := height
		if info.Bounds.Width != nil {
			newW = *info.Bounds.Width + dw
		}
		if info.Bounds.Height != nil {
			newH = *info.Bounds.Height + dh
		}
		// A negative correction (inner reads larger than the window bounds —
		// a report-unit mismatch mid-transition) degrades to the absolute
		// request; the next pass's feedback pass converges from there.
		if newW <= 0 {
			newW = width
		}
		if newH <= 0 {
			newH = height
		}
		// Restore from maximized first: a combined restore+size call is
		// ignored by some Chrome builds; the plain state set is not.
		if info.Bounds.WindowState != proto.BrowserWindowStateNormal {
			_ = (proto.BrowserSetWindowBounds{
				WindowID: info.WindowID,
				Bounds:   &proto.BrowserBounds{WindowState: proto.BrowserWindowStateNormal},
			}).Call(page)
			time.Sleep(150 * time.Millisecond)
		}
		bounds := &proto.BrowserBounds{Width: &newW, Height: &newH, WindowState: proto.BrowserWindowStateNormal}
		if err := (proto.BrowserSetWindowBounds{WindowID: info.WindowID, Bounds: bounds}).Call(page); err != nil {
			return false
		}
	}
	inner, err := realDims(page)
	if err != nil {
		return false
	}
	return absInt(width-int(inner[0])) <= 2 && absInt(height-int(inner[1])) <= 2
}

// matchWebviewBackground paints the webview's leftover area with the page's
// own body background colour: a mobile-emulation canvas narrower than the
// window's enforced minimum reads its remainder as Chrome's default gray —
// with the app's own colour there the strip disappears into the layout.
// Best effort: any failure just leaves Chrome's default.
func matchWebviewBackground(page *rod.Page) {
	res, err := page.Eval(`() => getComputedStyle(document.body).backgroundColor`)
	if err != nil {
		return
	}
	var css [4]float64
	if _, err := fmt.Sscanf(res.Value.Str(), "rgb(%f, %f, %f)", &css[0], &css[1], &css[2]); err != nil {
		if _, err := fmt.Sscanf(res.Value.Str(), "rgba(%f, %f, %f, %f)", &css[0], &css[1], &css[2], &css[3]); err != nil {
			return
		}
	}
	a := 255.0
	color := &proto.DOMRGBA{
		R: int(css[0]), G: int(css[1]), B: int(css[2]), A: &a,
	}
	_ = (proto.EmulationSetDefaultBackgroundColorOverride{Color: color}).Call(page)
}

// forceRelayout kicks the renderer into re-laying out at the window's current
// native size: a brief device-metrics cycle plus a reload — both cheap, and
// the reload re-initializes the page at the CURRENT window (a Linux-Chrome
// desync leaves the layout frozen at an older window otherwise; see
// pinWindowTo's rationale).
func forceRelayout(page *rod.Page) error {
	ovr := proto.EmulationSetDeviceMetricsOverride{DeviceScaleFactor: 1}
	if err := ovr.Call(page); err != nil {
		return err
	}
	_ = page.SetViewport(nil)
	return page.Reload()
}

// frameOverhead is the window chrome cost measured at launch (or right before
// a pin): title/URL/tab bars measured in CSS px, plus the window's
// devicePixelRatio so the pin math can land DEVICE-px outer bounds (Chrome
// reports outerWidth in physical px and innerWidth in CSS px on scaled
// displays — the mismatch that made unscaled math fail on 2× setups). DPR 0
// means the measurement failed.
type frameOverhead struct {
	W, H int
	DPR  float64
}

func (f frameOverhead) valid() bool { return f.DPR > 0 && (f.W > 0 || f.H > 0) }

// measureFrameOverhead reads the live window's frame cost (outer minus
// content) in CSS px and the window's devicePixelRatio — honest numbers only
// while no device-metrics override is armed (inner dims then report the real
// content area). Zero frameOverhead when any read fails or the numbers are
// implausible; the caller then falls back to the rough estimator.
func measureFrameOverhead(page *rod.Page) frameOverhead {
	res, err := page.Eval(`() => JSON.stringify({ow: outerWidth, iw: innerWidth, oh: outerHeight, ih: innerHeight, dpr: window.devicePixelRatio})`)
	if err != nil {
		return frameOverhead{}
	}
	var raw struct{ OW, IW, OH, IH, DPR float64 }
	if json.Unmarshal([]byte(res.Value.Str()), &raw) != nil {
		return frameOverhead{}
	}
	if raw.DPR <= 0 {
		raw.DPR = 1
	}
	// Normalize the outer (physical) dims to CSS px for the frame math.
	ow := int(raw.OW / raw.DPR)
	oh := int(raw.OH / raw.DPR)
	iw, ih := int(raw.IW), int(raw.IH)
	if ow <= iw || oh <= ih || iw <= 0 || ih <= 0 {
		return frameOverhead{}
	}
	return frameOverhead{W: ow - iw, H: oh - ih, DPR: raw.DPR}
}
