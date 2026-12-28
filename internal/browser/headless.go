package browser

// SetHeadless switches the managed browser between headless and headful.
//
// Chrome cannot change this at runtime: the flag belongs to the process, so
// toggling restarts the browser. The browser mode is shared by every page
// session: all open pages close, and their sessions recreate a fresh page on
// the next call (their labels and console rings survive; page DOM and
// incognito-context storage do not). The profile directory (UserDataDir) is
// reused, so the default context's cookies and localStorage survive the
// toggle. Only the running processes are torn down and relaunched; the
// allowlist and options are kept.
//
// If the browser is not currently running, the toggle just updates the
// options the next launch will use.
func (m *Manager) SetHeadless(headless bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.browser == nil {
		// Nothing running: record the mode for the next launch.
		m.opts.Headless = headless
		return nil
	}
	if m.launchOpts.Headless == headless {
		// Already in the requested mode; keep the idle timer as-is.
		return nil
	}

	// Tear down and relaunch with the same profile but the new mode. Session
	// pages turn stale via the generation bump and are recreated lazily.
	m.closeBrowserLocked()
	m.opts.Headless = headless
	if err := m.ensureBrowserLocked(); err != nil {
		return err
	}
	m.armIdleLocked()
	return nil
}
