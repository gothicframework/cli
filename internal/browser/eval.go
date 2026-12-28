// eval.go — the JS-read seam the dev session's MCP surface needs: audit and
// probe run read-style expressions inside a session's kept-alive page. This
// is the only place outside this package that reaches the page's JS context;
// the expression contract ("() => …" returning a serializable value) keeps
// the surface read-shaped.
package browser

// Eval runs one rod-style JS function expression ("() => …") in this
// session's page and returns its value serialized to a string. Promise
// results are awaited by rod's Eval shortcut. Like every other entry point,
// it launches the browser first if needed and re-arms the idle timer.
func (s *Session) Eval(js string) (string, error) {
	ps := s.ps
	ps.mu.Lock()
	defer ps.mu.Unlock()
	page, err := ps.ensurePageLocked(true)
	if err != nil {
		return "", err
	}
	ps.m.armIdle()
	res, err := page.Eval(js)
	if err != nil {
		return "", err
	}
	return res.Value.Str(), nil
}

// Eval runs one expression in the default session's page.
func (m *Manager) Eval(js string) (string, error) {
	return m.defaultPage().Eval(js)
}
