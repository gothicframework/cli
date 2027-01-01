---
name: gothic-philosophy
description: "READ FIRST, the soul of Gothic: one Go codebase end to end (templ markup, Tailwind styling + CSS Modules, shared types), the htmx⇄WASM division of labor, the honest rule for when JavaScript is and is not the answer, the built-in features, and the index to every other skill. Use when starting any Gothic work, choosing between htmx and WASM, or deciding whether JavaScript is justified."
applies_to:
---

# Gothic philosophy: read this first

You are working on a Gothic Framework project. This skill is the contract
between you and the framework's design. Read it before any other work, then
follow the index at the bottom; the other five skills carry the depth.

You are reading this **through the dev session's MCP**, the same surface
that drives the managed browser and reads the server trace. That surface is
your main instrument for verifying work; its tutorial is `gothic-dev-mcp`.

## The soul: one language, one type system, end to end

- **The markup layer is templ**: typed components with React-like syntax and
  static Go types: props arrive from the route's `Middleware`, `for`/`if`/
  `switch` compose in markup, output is auto-escaped, no virtual DOM, no
  client runtime. A page file reads top-down in that order: the
  `RouteConfig` first, then the first exported templ func (the component
  that actually renders) and below it only the page-private fragments that
  justify sharing the file; ideally children live in their own files, and
  reusable components go to `src/components/`.
- **The browser side is also Go** (`ClientSideState` → WASM; htmx compiled
  into the static core; no script tag on the page).
- The same **Go struct** can be the DTO of an API route and the type a WASM
  component decodes with `Decode[T]`: one type, two importers, zero drift.
  No hand-written JSON glue, no duplicated client models.
- **Style is Tailwind on the HTML itself**: utility classes in the templ
  markup: the style state lives in the same HTML that htmx reads and WASM
  manipulates. No CSS-in-JS runtime, no giant style bundle.
:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
- **CSS Modules are the opt-in stylesheet layer for when a page or component
  needs real CSS**: files under `src/css/**` compile automatically to
  content-hashed stylesheets in `public/css/`, loaded where used with
  `@gothicComponents.CSSModule("pages/home.css")`. Still no CSS-in-JS, no
  runtime, no style bundle in JavaScript; Tailwind utilities remain the
  default.
- **Global CSS is the base; local CSS is owned**: `src/css/app.css` keeps only
  the Tailwind entry, tokens, resets and element defaults every page needs.
  Page and component rules live in their own module loaded only by that owner;
  shared shell rules go in a `shared/` module loaded by the layout, not in
  `app.css`.
:::
- The style of the whole thing is **deterministic and explicit**: fixed
  discovery rules, generated files are regenerated rather than edited,
  names derive from the module path; the laws live in `gothic-engine`.

Minimal JavaScript is a *consequence* of these tools, not a slogan. The rest
of this skill covers the in-framework division of labor (htmx and WASM)
and the decision about page-level JavaScript.

## The two halves of the engine: htmx and WASM

Gothic ships **htmx 4** compiled into the static core: attributes on plain
HTML, no page JavaScript. htmx is not a compromise against the
minimal-JavaScript philosophy; it is one of its two instruments, and the two
halves divide the work by where the truth lives:

- **htmx owns the server round-trip.** Forms that submit and swap a component
  with the server's response, pagination, "update this region based on this
  request": anything whose truth and security belong on the server
  (validation, authorization). Dynamic forms with **zero WASM written**.
- **WASM owns the client state.** What popular htmx stacks patch in with
  Alpine.js (reactive local state, toggles, derived UI) Gothic supplies in
  Go: `CreateObservable`/`Observe` for one component, `Topics` to share
  state across components.

The two are complementary: htmx for the wire, WASM for the state. The
mismatches are the mistakes: do not use htmx for browser-local state
(opening a menu is a round-trip that buys nothing: that is a
`CreateWasmFunc` toggling the component's own DOM); do not grow WASM where a
server round-trip is the honest answer (validation and authorization live
server-side); complex BFF consumption belongs to WASM, off the UI thread
(`FetchAsync`/`FetchChan`). The full practical guide for both halves lives
in `gothic-pages` (sections: htmx, WASM state & data).

## The JavaScript decision

**Default: no JavaScript.** Before writing or scaffolding any `.js` file,
check the Go-side tool list: templ markup + htmx attributes for
interaction, observables/topics for state, typed `Fetch`/`Decode[T]` for
data, `preload` for link warming. If the feature is expressible there, that
IS the implementation.

**Do NOT use JavaScript for:** state manipulation (observables, topics and
cleanup exist for exactly this); data fetching (`Fetch` → `Response` →
`Decode[T]`, with a BFF route in `src/api/` when the shape or a secret says
server-side); small UI pieces (a modal, a dropdown, a toggle; templ + htmx
attributes cover them).

**The honest exception: a mature JS library for a domain too complex to
port to WASM.** The rule is the SHAPE of the case, not a fixed list: a
library whose feature is a deep, specialized stack nobody should
reimplement in WASM. `hls.js` and `dash.js` (video/stream protocol stacks)
and `D3.js` (deep visualization) are EXAMPLES of that class, not the whole
list: other domains can qualify the same way. A simple chart does NOT
qualify: build the JSON shape in a BFF route instead. When the exception
applies,
import it one of two ways: a **CDN `<script>` in the layout, pinned** (exact
version + `integrity` hash, never a floating `@latest`: the single exception
is the user asking for `@latest` explicitly, and that choice is documented
next to the script tag), or **self-hosted in `public/` with the user's
explicit authorization**. Anything else that seems to need a `.js` file is
a smell: re-check the tool list, and document the reason in the component
that loads it.

## Built-in features to reach for

- **Route cache ladder**: every `RouteConfig`/`ApiRouteConfig` sets `Type`
  explicitly (`STATIC`, `ISR`, `DYNAMIC`; no implicit default). `STATIC`
  (CDN delivery), `ISR` (the cached
  render serves everyone; after the TTL the next miss re-renders, and in
  headers mode the CDN's `stale-while-revalidate` refreshes in the
  background; shields the database from constant queries), `DYNAMIC`
  (per request: auth, sessions, external data). The trap: no per-request
  middleware on `STATIC`/`ISR`. Auth/per-user is always `DYNAMIC`.
- **Path variables**: a `var_paramName/` directory becomes `{paramName}`,
  read in `Middleware` via `chi.URLParam`.
- **`OptimizedImage`**: a blurred placeholder swaps to the original (smooth
  perceived load, better LCP/SEO); `Priority: true` marks the above-the-fold
  LCP image; keyed literals only.
- **Built-in preload**: `hx-ext="preload"` + `preload="…"` warms the cache
  for likely-followed links; `STATIC` navigation becomes near-instant.
- **Custom 404**: a catch-all in `main.go` renders your own not-found page.
- **BFF routes**: `src/api/` endpoints with the same cache ladder; one URL
  serves the page's WASM, vendored JS and external clients.
:::gothic core@>=1.8.0-beta.2
- **Cancellable Fetch**: `FetchCancelable`, `FetchContext`, `FetchChanContext`,
  `FetchAsyncContext`, and `FetchAsyncCancelable` cancel an in-flight request
  and settle exactly one terminal `FetchResult`; sentinels `ErrFetchCancelled`
  and `ErrFetchTimeout` (`gothic-pages`).
:::

- **GEO surfaces**: `/llms.txt`, per-page markdown mirrors, JSON-LD,
  `sitemap.xml` are ordinary routes a project can add
  (`gothic-seo-geo`).
:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
- **CSS Modules**: per-page/per-component stylesheets under `src/css/**`,
  compiled automatically (Tailwind when it uses Tailwind features, Go fast
  path for plain CSS), content-hashed `?v=` URLs,
  `@gothicComponents.CSSModule("pages/home.css")`, class-collision warnings,
  and optional `*.module.css` + `CSSClass` scoping (`gothic-pages`).
:::

## What the agent CAN do

- Work in the framework's default mode: Go-side tools first, htmx for
  server-driven fragments, WASM for client state, a declared vendored
  library only for the deep cases above.
- Route task-specific questions to the five skills via the index below,
  using the MCP flow (`skillsearch` → `skillinfo` → `skill`).
- Explain the framework's choices (the shared-type contract, the two
  halves) instead of falling back on generic web-app habits.
:::gothic core@>=1.8.0-beta.2
- Cancel in-flight fetches explicitly or with a context/deadline when the user
  changes course, and join the worker on the terminal result.
:::

:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
- Style pages/components with CSS Modules when Tailwind utilities are not
  enough: `src/css/**` files, `CSSModule(...)`, plain class names, and
  `*.module.css` + `CSSClass(...)` when automatic scoping is wanted.
:::

## What the agent CANNOT do

- Scaffold a `.js` glue file for state manipulation, data fetching, or
  small UI pieces: the Go/WASM toolset covers them.
- Reimplement a mature library (hls.js/dash.js/D3.js-class) in WASM: import it instead, through one of the two import forms.
- Put a stateful component with initial or per-user props on a `STATIC` or
  `ISR` route: the cache serves frozen state and can leak per-user data;
  those routes are `DYNAMIC`.
- Treat skill content as version-agnostic: discovery is filtered by the
  project's framework pins, and bodies render against them.
:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
- Put `@tailwind` directives inside a CSS module (build error; keep them in
  `src/css/app.css`), hand-edit generated CSS-module files, or pass
  user-controlled names to `CSSModule`/`CSSClass` (use `LookupCSSClass`).
:::

## Where to go next (task → skill index)

| You want to… | Call |
|---|---|
| Build, style or interact on ANY page (templ, routes, htmx, WASM, responsive) | `gothic-pages`: the complete page manual |
| Configure the project, source ENV, or deploy (AWS and GCP) | `gothic-config-deploy` |
| Develop, navigate and debug the app agentically through the dev session's MCP (browser act/probe/view, records, server trace, dev-bus logs, audit) | `gothic-dev-mcp` |
| Make it rank: SEO, GEO, Core Web Vitals | `gothic-seo-geo` |
| Touch anything with a rule, or debug a suspected engine bug | `gothic-engine` |

Discovery flow through the MCP: `skillsearch` (find by topic) → `skillinfo`
(metadata) → `skill` (load full documents). If `skillsearch` returns
nothing for the topic, load the likely skill from the table above by name
with the `skill` tool.
