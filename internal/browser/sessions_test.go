package browser

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNormalizePageName(t *testing.T) {
	valid := map[string]string{
		"":             DefaultSession,
		"   ":          DefaultSession,
		"agent-a":      "agent-a",
		"  agent_b.2 ": "agent_b.2",
		"agent:west":   "agent:west",
		"ABC123":       "ABC123",
	}
	for in, want := range valid {
		got, err := NormalizePageName(in)
		if err != nil || got != want {
			t.Errorf("NormalizePageName(%q) = %q, %v; want %q, nil", in, got, err, want)
		}
	}
	for _, in := range []string{
		"has space",
		"slash/path",
		"../escape",
		"..",
		"tab\tname",
		strings.Repeat("a", 65),
	} {
		if got, err := NormalizePageName(in); err == nil {
			t.Errorf("NormalizePageName(%q) = %q, want an error", in, got)
		}
	}
}

// TestParallelSessionsIsolated drives two named sessions against a real
// browser: separate tabs inside separate incognito contexts, so path,
// localStorage and cookies stay isolated and closing one leaves the other.
func TestParallelSessionsIsolated(t *testing.T) {
	skipUnlessLaunchable(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		label := strings.TrimPrefix(r.URL.Path, "/")
		if label == "" {
			label = "home"
		}
		_, _ = fmt.Fprintf(w, `<html><body><div id="id">%s</div>
<script>
localStorage.setItem("who", %q);
document.cookie = "who=%s; path=/";
</script></body></html>`, label, label, label)
	}))
	t.Cleanup(srv.Close)

	m := testManager(t, NewOptions())
	t.Cleanup(m.Close)
	m.SetAllowedHostPorts([]string{strings.TrimPrefix(srv.URL, "http://")})

	a, err := m.Page("agent-a")
	if err != nil {
		t.Fatalf("Page(agent-a): %v", err)
	}
	b, err := m.Page("agent-b")
	if err != nil {
		t.Fatalf("Page(agent-b): %v", err)
	}
	if err := a.Open(srv.URL + "/alpha"); err != nil {
		t.Fatalf("agent-a Open: %v", err)
	}
	if err := b.Open(srv.URL + "/beta"); err != nil {
		t.Fatalf("agent-b Open: %v", err)
	}

	read := func(s *Session) map[string]any {
		t.Helper()
		val, err := s.Eval(`() => JSON.stringify({
			path: location.pathname,
			id: document.getElementById("id").textContent,
			who: localStorage.getItem("who"),
			cookie: document.cookie
		})`)
		if err != nil {
			t.Fatalf("Eval(%s): %v", s.Name(), err)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(val), &out); err != nil {
			t.Fatalf("decode Eval(%s): %v (%s)", s.Name(), err, val)
		}
		return out
	}

	av := read(a)
	if av["path"] != "/alpha" || av["id"] != "alpha" || av["who"] != "alpha" || !strings.Contains(fmt.Sprint(av["cookie"]), "who=alpha") {
		t.Errorf("agent-a isolated state = %v", av)
	}
	bv := read(b)
	if bv["path"] != "/beta" || bv["id"] != "beta" || bv["who"] != "beta" || !strings.Contains(fmt.Sprint(bv["cookie"]), "who=beta") {
		t.Errorf("agent-b isolated state = %v", bv)
	}

	infos := m.Pages()
	if len(infos) != 2 || infos[0].Name != "agent-a" || infos[1].Name != "agent-b" {
		t.Fatalf("Pages() = %+v, want agent-a and agent-b", infos)
	}
	if infos[0].URL != srv.URL+"/alpha" || infos[1].URL != srv.URL+"/beta" {
		t.Errorf("Pages() URLs = %+v", infos)
	}

	if err := m.ClosePage("agent-b"); err != nil {
		t.Fatalf("ClosePage(agent-b): %v", err)
	}
	if got := m.Pages(); len(got) != 1 || got[0].Name != "agent-a" {
		t.Fatalf("Pages() after closing agent-b = %+v, want only agent-a", got)
	}
	if err := m.ClosePage("agent-b"); err == nil {
		t.Fatal("ClosePage(agent-b) twice must error")
	}
	// The surviving page still works and keeps its isolated state.
	if av := read(a); av["path"] != "/alpha" || av["who"] != "alpha" {
		t.Errorf("agent-a state changed after closing agent-b: %v", av)
	}
}

// TestParallelSessionsNavigateConcurrently proves different sessions do not
// serialize behind one manager lock: the server holds each request until both
// arrive, so a global lock would deadlock/time out instead of completing.
func TestParallelSessionsNavigateConcurrently(t *testing.T) {
	skipUnlessLaunchable(t)

	var (
		once    sync.Once
		arrived = make(chan struct{})
		release = make(chan struct{})
		mu      sync.Mutex
		count   int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		count++
		if count == 2 {
			once.Do(func() { close(arrived) })
		}
		mu.Unlock()
		select {
		case <-arrived:
			once.Do(func() { close(release) })
		case <-time.After(5 * time.Second):
		}
		_, _ = fmt.Fprintf(w, `<html><body>%s</body></html>`, r.URL.RawQuery)
	}))
	t.Cleanup(srv.Close)

	m := testManager(t, Options{Headless: true, IdleAfter: 10 * time.Second})
	t.Cleanup(m.Close)
	m.SetAllowedHostPorts([]string{strings.TrimPrefix(srv.URL, "http://")})

	a, err := m.Page("parallel-a")
	if err != nil {
		t.Fatalf("Page(parallel-a): %v", err)
	}
	b, err := m.Page("parallel-b")
	if err != nil {
		t.Fatalf("Page(parallel-b): %v", err)
	}

	errs := make(chan error, 2)
	go func() { errs <- a.Open(srv.URL + "/barrier?id=a") }()
	go func() { errs <- b.Open(srv.URL + "/barrier?id=b") }()

	timeout := time.After(15 * time.Second)
	for i := 0; i < 2; i++ {
		select {
		case err := <-errs:
			if err != nil {
				t.Fatalf("concurrent Open: %v", err)
			}
		case <-timeout:
			t.Fatal("concurrent navigations did not complete; sessions are serializing or blocked")
		}
	}

	// Both pages have their own final path.
	for _, tc := range []struct {
		s    *Session
		want string
	}{
		{a, "/barrier?id=a"},
		{b, "/barrier?id=b"},
	} {
		val, err := tc.s.Eval(`() => location.pathname + location.search`)
		if err != nil {
			t.Fatalf("Eval(%s): %v", tc.s.Name(), err)
		}
		if val != tc.want {
			t.Errorf("%s URL = %q, want %q", tc.s.Name(), val, tc.want)
		}
	}
}

// TestNewSessionStartsAtHome verifies a new agent page opens the dev app's
// home URL captured from the default session instead of a blank tab.
func TestNewSessionStartsAtHome(t *testing.T) {
	skipUnlessLaunchable(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><body><div id="home">HOME</div></body></html>`))
	}))
	t.Cleanup(srv.Close)

	m := testManager(t, Options{Headless: true, IdleAfter: 10 * time.Second})
	t.Cleanup(m.Close)
	m.SetAllowedHostPorts([]string{strings.TrimPrefix(srv.URL, "http://")})

	if err := m.Open(srv.URL + "/"); err != nil {
		t.Fatalf("default Open: %v", err)
	}
	s, err := m.Page("fresh-agent")
	if err != nil {
		t.Fatalf("Page(fresh-agent): %v", err)
	}
	val, err := s.Eval(`() => document.getElementById("home") ? document.getElementById("home").textContent : "missing"`)
	if err != nil {
		t.Fatalf("fresh agent Eval: %v", err)
	}
	if val != "HOME" {
		t.Errorf("new session did not open home: got %q", val)
	}
}
