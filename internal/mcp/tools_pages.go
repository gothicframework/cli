package mcp

// tools_pages.go — the page-session management tools: pages lists the open
// isolated pages and close_page frees one without disturbing the rest.

import (
	"context"
	"fmt"

	"github.com/gothicframework/cli/v4/internal/browser"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ── pages ──────────────────────────────────────────────────────────────────

type pagesIn struct{}

type pageEntry struct {
	Name      string `json:"name"`
	URL       string `json:"url,omitempty"`
	Recording bool   `json:"recording,omitempty"`
	Current   bool   `json:"current,omitempty" jsonschema:"true for the page this MCP connection uses when page is omitted"`
}

type pagesOut struct {
	OK      bool        `json:"ok"`
	Current string      `json:"current"`
	Pages   []pageEntry `json:"pages"`
	Note    string      `json:"note,omitempty"`
}

func (s *surface) pagesTool(_ context.Context, req *mcp.CallToolRequest, _ pagesIn) (*mcp.CallToolResult, pagesOut, error) {
	c, err := s.currentCap()
	if err != nil {
		return nil, pagesOut{}, err
	}
	pool, err := c.needBrowserPool()
	if err != nil {
		return nil, pagesOut{}, err
	}
	current := pageName(req, "")
	if norm, nerr := browser.NormalizePageName(current); nerr == nil {
		current = norm
	}
	infos, err := pool.Pages()
	if err != nil {
		return nil, pagesOut{}, fmt.Errorf("list pages: %w", err)
	}
	out := pagesOut{
		OK:      true,
		Current: current,
		Pages:   make([]pageEntry, 0, len(infos)),
		Note:    "Pass any page name (listed or new) as the `page` argument to the browser tools to work in an isolated page; omit it to use `current`. close_page frees one.",
	}
	for _, info := range infos {
		out.Pages = append(out.Pages, pageEntry{
			Name:      info.Name,
			URL:       info.URL,
			Recording: info.Recording,
			Current:   info.Name == current,
		})
	}
	return nil, out, nil
}

// ── close_page ─────────────────────────────────────────────────────────────

type closePageIn struct {
	Page string `json:"page,omitempty" jsonschema:"page label to close (omit = this MCP connection's own page)"`
}

type closePageOut struct {
	OK     bool   `json:"ok"`
	Page   string `json:"page"`
	Closed bool   `json:"closed"`
	Note   string `json:"note,omitempty"`
}

func (s *surface) closePageTool(_ context.Context, req *mcp.CallToolRequest, in closePageIn) (*mcp.CallToolResult, closePageOut, error) {
	c, err := s.currentCap()
	if err != nil {
		return nil, closePageOut{}, err
	}
	pool, err := c.needBrowserPool()
	if err != nil {
		return nil, closePageOut{}, err
	}
	name, err := browser.NormalizePageName(pageName(req, in.Page))
	if err != nil {
		return nil, closePageOut{}, err
	}
	infos, err := pool.Pages()
	if err != nil {
		return nil, closePageOut{}, fmt.Errorf("list pages: %w", err)
	}
	exists := false
	for _, info := range infos {
		if info.Name == name {
			exists = true
			break
		}
	}
	if !exists {
		s.forgetPage(name)
		return nil, closePageOut{OK: true, Page: name, Closed: false, Note: "no open page with that name; nothing to close"}, nil
	}
	if err := pool.ClosePage(name); err != nil {
		return nil, closePageOut{}, fmt.Errorf("close page %q: %w", name, err)
	}
	s.forgetPage(name)
	return nil, closePageOut{OK: true, Page: name, Closed: true}, nil
}
