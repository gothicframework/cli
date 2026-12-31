---
name: gothic-dev-mcp
description: "How to drive the dev-session MCP: navigate and act on the managed browser, probe page state, view/zoom/diff/compare renders, record video takes, run isolated parallel pages per agent, read the server trace and the dev bus, run the bounded audit, inspect CSS Modules links and warnings, and use the build tools, a task → tool recipe for each. Also the canonical home of the dev-session protocol: the hot-reload session, its default-on MCP, the visible managed browser, and the one-session-per-machine rule. Use when verifying or inspecting work in the managed browser, or following a request or a value end to end."
applies_to:
---

# Gothic dev MCP: the practical guide

You are connected to the dev session's MCP (`/_gothicframework/mcp`). It
drives the session's managed browser and reads the **server trace** and the
**dev bus**, the two instruments for verifying your work end to end. The
session's ground rules (what `gothic hot-reload` does, the
one-session-per-machine rule, and when a (re)start is legitimate) are the
next section.

## The dev session

`gothic hot-reload` is the dev session: it builds and serves the app on the
internal port (`:60714`) behind the dev proxy at **`127.0.0.1:3000`**, sets
`GOTHIC_MODE=dev` for you, watches sources (templ/Tailwind/WASM) and reloads.
**It opens the managed browser VISIBLE on start**, pointed at the app, so the
maintainer watches the app while working; agents can flip it to headless
per session with `browser_mode`.

:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
Saves under `src/css/**` also trigger the CSS modules stage synchronously before
the app restarts and the browser reloads; `public/styles.css` stays owned by the
Tailwind watcher.
:::

- **The Developer MCP is part of this session**: it serves
  `/_gothicframework/mcp` on the proxy, **default-on**, with an opt-out
  `--no-mcp`. The session owns a managed browser (headless or headful) that
  the MCP drives; **the managed window opens VISIBLE at session start** so
  the developer sees the app while working (`browser_mode` flips headless
  per session).
- **If you are reading this through the MCP, the session is already running:
  never start a second `gothic hot-reload` as part of normal work.** A second
  instance builds first, then dies at bind with `failed to start proxy
  server: ... address already in use`; if it started while the first was
  rebuild-halted, two watchers race the same `.gothicCli/` caches and the
  served artifacts become undefined. The ports are fixed (`:3000` proxy /
  `:60714` app) and machine-shared. There is no `--port` override in this
  version, so **one dev session per machine** regardless of directory.

**When CAN a (re)start happen?**

- **Nothing answers on `127.0.0.1:3000`** (a quick GET fails to connect):
  no session holds the ports: starting one is the normal path.
- **The developer explicitly asks for a restart**: stop the old session
  first (its own shutdown or the pid file the starter saved), confirm `:3000`
  is free, then start the new one. Never start-before-stop.

**When a restart shows up as legitimate but is still mine to refuse:**

- Procedural restarts, cursor-style re-invocations, "let me run it to be
  sure": an agent inside an MCP session got here THROUGH the live session;
  starting another one is always a mistake with a painful cleanup.
- `GOTHIC_MODE=dev` effects (also active under any other dev run): local-dev
  cache backend, cache flush at startup, unconditional disk serving of
  `/public/*`, `no-store` headers, conditional-request headers stripped.

> Note: the public docs page for the dev command does not document the MCP
> or the managed browser; this skill is the source of truth for the
> session's behavior.

## Golden rules

- **See, don't guess**: after any change, look at the page (`view`/`zoom`)
  before declaring victory.
- **PNGs first**: `view` returns screenshots; read them if your client sees
  images. `include_text` text-maps are the text-only client's fallback.
- **Video is for motion**: `record_*` only when animation/transition matters.
- **`probe` reads, `act` changes**: a probe is read-style by contract; any
  change goes through `act`.

## Parallel agents and isolated pages

Multiple agents can use the dev MCP at the same time without clobbering each
other. Every page tool accepts an optional **`page`** label:

- **Omit `page`** and the tool uses this MCP connection's own page (keyed by
  the MCP session ID). Different MCP clients therefore get different pages by
  default.
- **Pass `page: "agent-a"`** (any short label: letters, digits, `-`, `_`, `.`,
  `:`) when several agents share one MCP connection (for example subagents in
  one OpenCode instance) or when one agent wants separate pages for separate
  flows. Each label gets its own isolated tab inside its own browser context:
  DOM, cookies, localStorage, viewport pin, diff baseline, console ring and
  recording are per page.
- **`pages`** lists the open pages (with URL, recording state and which page is
  this connection's current one). **`close_page`** closes one page and frees
  its memory without touching the others; a closed page (or a page that never
  existed yet) is recreated fresh on its next use. Close pages you no longer
  need.
- The pages share **one browser process**, so extra pages are light (a tab +
  renderer, not a whole browser). Page operations on different labels run in
  parallel; calls on the same page serialize.
- A new page starts at the dev app's home URL; call `navigate` to go anywhere
  else. All page tools honor `page`: `navigate`, `act`, `probe`, `view`,
  `zoom`, `diff`, `compare`, `audit`, `record_start`/`record_stop`/
  `record_frames`, `set_viewport`, and `logs` (for that page's console).
- **`browser_mode` is browser-wide** (headless/headful belongs to the
  process): toggling it relaunches the browser and closes all open pages.
  Each page reopens fresh at home on its next call; its label, console ring
  and viewport pin survive, but the page DOM and isolated context storage do
  not. `build_*`, `trace`, `logs`' bus records and `skill*` are shared session
  surfaces.
- Recordings are per page, but act marks ride the shared dev bus, so two
  simultaneous takes see the same mark stream.

## The recipe: task → tools

| You want to… | Do this |
|---|---|
| Check how a page renders | `navigate` → `view` (PNG at one or more widths); `zoom` for one region by CSS selector at full resolution (pass `page: "agent-a"` to work in a parallel isolated page) |
:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
| Verify CSS Modules | `probe` the page's `link[data-gothic-css-module]` list (one per module, hashed `?v=` href) and `getComputedStyle`; `build_css`/`sync` → read `warnings` (`css-class-collision`); the same warnings are in `.gothicCli/css-warnings.json` |
:::
| Fill a form and submit | `act`: ordered actions (`fill`, `click`, `hover`, `scroll`, `key`, `select`, `goto`) by CSS selector, then `view`/`zoom` the result |
| Read a value from the page | `probe`: one read-style JS expression (default: a page-state probe) → JSON; example: `({ready: window.__gothicCoreReady})` |
| Test a mobile layout | `set_viewport` (pin e.g. a 375px width; holds across navigations) → `view`; `compare` captures two widths side by side, cell by cell |
| Catch a visual regression | `diff`: the first call stores the baseline, later calls report changed cells |
| Watch an animation/transition | `record_start` → (`record_mark` before the trigger) → `act` → `record_stop` → `record_frames` (frames, deltas, keyframes, marks) |
| Follow a request server-side | `trace`: per-request stages, redacted, newest first |
| Follow data in the browser | `logs`: the dev bus (topic traffic, durable state, control-plane events, act marks) |
| Quality-gate a page | `audit`: web-vitals (FCP/LCP/CLS/TBT/INP) + DOM/SEO checks + axe accessibility rules, findings only |
| Rebuild after edits | `hot-reload` already rebuilds on save; force stages with `build_templ`/`build_css`/`build_wasm`/`build_go`, `sync` for everything in pipeline order, `build_status` to check freshness |
| Work headless (or back to visible) | `browser_mode`: flips headless/headful browser-wide (relaunches the browser and closes all pages; labels, console rings and viewport pins survive, pages reopen fresh at home) |
| Run agents in parallel | let each MCP connection use its own page, or pass a distinct `page` label per agent (e.g. `page: "agent-a"`); `pages` lists them, `close_page` frees one |
| Find framework guidance | `skillsearch` → `skillinfo` → `skill` (see `gothic-philosophy`) |

## Worked example: verifying a login form

```text
navigate    → the login page on the dev origin
act         → fill #email "user@example.com"; fill #password "wrong"; click button[type=submit]
trace       → the POST stage: middleware ran, the handler returned 422
view/zoom   → the same form re-rendered, the error message inline under the input
```

The server stayed the source of truth (the 422 carried the re-rendered form;
see `gothic-philosophy`); the MCP proved it, stage by stage and pixel by pixel.

:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
### CSS Modules workflow in the dev session

- `hot-reload` watches `src/css/**`: a module save rebuilds synchronously and reloads;
  the page only loads the modules its layout/pages/components ask for with
  `@gothicComponents.CSSModule("path")`.
- **Verify dedupe and scope with `probe`**:
  - `probe` `() => Array.from(document.querySelectorAll('link[data-gothic-css-module]')).map(l => l.dataset.gothicCssModule)` → one entry per module even when a component renders several times.
  - `probe` `() => getComputedStyle(document.querySelector('#my-el')).color` → proves the module's rule applied (or use `view`/`zoom`).
- **Read collision warnings**: `build_css` (or `sync`) returns `warnings: [{kind:"css-class-collision", file, class, modules, message, fix}]`. A warning means two plain modules loaded together define the same class (last stylesheet wins); fix by renaming the class or moving it to `*.module.css` + `CSSClass`. Warnings never fail the build — do not ignore them.
- **Do / Don't**: do check `warnings` after adding/editing CSS modules; do confirm only the current page's modules are linked; don't edit `public/css/**` or `css_modules_gen.go` (regenerated); don't put `@tailwind` in a module — `build_css` fails with `file:line`.
:::

## Video recipe (only when motion matters)


```text
record_start   → returns the take id
record_mark    → "before-submit" (timestamped into the take's timeline)
act            → the transition you want to capture
record_stop    → the take's timeline manifest summary
record_frames  → frames, deltas, keyframes, marks (frame file paths only on request)
```

## How data flows, and where to watch it

A request becomes a page in stages: `trace` shows the server side (request →
middleware → `Middleware` props → templ render → response). After the response,
`logs` shows the browser side: the mount, topic traffic (`gothic:*` events),
durable state, and the marks you injected with `record_mark`. Between the two
you can follow a value from the HTTP request through props into the rendered
page and into whatever the client did with it.

The app's own per-request logger: the scaffold wires
`middlewares.Logger()` and dev mode keeps it quiet unless
`gothic hot-reload --verbose` (or `GOTHIC_VERBOSE=true`) is set. `trace`
is the CLI's redacted per-request view; the verbose logger is the
unredacted stream (JSON on AWS, pretty on a TTY, key=value when
redirected).

## What the agent CAN do

- Drive the managed browser (`navigate`, `act`, `browser_mode`,
  `set_viewport`) and inspect it (`probe`, `view`, `zoom`, `diff`,
  `compare`) — in this connection's page or in isolated parallel pages via
  the `page` argument (`pages` lists them, `close_page` frees one).
- Record and read takes (`record_start`/`stop`/`mark`/`frames`) when motion
  matters, marking the timeline deliberately.
- Read the server `trace` and the dev bus (`logs`) to follow data end to end.
- Run the bounded `audit` (web-vitals, SEO, axe) and use the build tools
  (`build_templ`/`build_css`/`build_wasm`/`build_go`/`sync`/`build_status`).
- Flip the browser headless/headful browser-wide with `browser_mode`; the
  profile survives and pages reopen fresh on their next call.
:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
- Verify CSS Modules through the MCP: `probe` the `link[data-gothic-css-module]`
  list/computed styles, and read `warnings` from `build_css`/`sync` (or
  `.gothicCli/css-warnings.json`) to fix class collisions.
:::

## What the agent CANNOT do

- Change the page through `probe`: it is read-style by contract; changes go
  through `act`.
- Navigate outside the allowlist-gated dev origin.
- Spend video where a still answers: `record_*` takes are for motion; layout
  and style checks use `view`/`zoom` PNGs.
- Read `include_text` maps when your client sees images: they cost more
  tokens for a worse result and are the text-only client's fallback.
- Run stages that `hot-reload` already runs on save without checking
  `build_status` first: redundant builds queue behind the watcher.
- Start a second dev session for a "fresh" MCP: one session per machine;
  restarts go through the developer (see *The dev session*).
- Expect labeled pages to share cookies or DOM: each `page` is an isolated
  context. Share state through the app/server, not through another page.
:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
- Declare a CSS module collision warning "fixed" without re-running `build_css`/`sync`
  or `build_status`: the warning is cleared only by the next successful CSS stage.
:::

## Pitfalls

| Symptom | Cause | Fix |
|---|---|---|
| `navigate` refuses the URL | Off the allowlist-gated dev origin | Use the dev origin's URL |
| `probe` had no effect | It is read-only by contract | Move the change into `act` |
| Take too heavy / full of still moments | Recording when motion doesn't matter | `view`/`zoom` PNGs; record only the transition window |
| Stale render after an edit | Artifacts mid-rebuild | `build_status`, then `sync` or the specific stage |
| Diff reports nothing after a change | The first `diff` stored the NEW state as baseline | Re-baseline deliberately after a known-good render |
| Viewport resets unexpectedly | `set_viewport` was called for a different `page` label, or the page was recreated | Re-pin with `set_viewport` on the same `page` |
| Two agents overwrite each other's page | They share one MCP connection and both omit `page` | Give each agent a distinct `page` label (or separate MCP connections) |
| Behavior unchanged right after editing `ClientSideState` | The WASM stage is still running: paint-first means markup/server paint on the first reload, binaries land on the second | Wait for the second reload; `build_status` tells you when stages are fresh |
| WASM unchanged after a toolchain or CLI update, no error | The WASM cache key is a source fingerprint: toolchain/CLI-only changes do not invalidate it | `gothic wasm clean`, then `build_wasm` (or `sync`) |
:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
| CSS module missing/404 in the page | Module not loaded or manifest stale | Add `@gothicComponents.CSSModule("path")`; `build_css` (or `sync`) regenerates `public/css/**` + manifest |
| Repeated component, repeated CSS only once | Expected: per-request dedupe renders a single `<link>` | Verify with `probe`; no action |
| `build_css` returns `warnings` with `css-class-collision` | Two plain modules loaded together define the same class | Rename the class in one module or use `*.module.css` + `CSSClass` |
| `build_css` fails with `@tailwind directives belong only in the global stylesheet` | `@tailwind` inside a module | Move directives to `src/css/app.css`; use `@apply` in the module |
:::
