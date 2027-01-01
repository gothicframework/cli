---
name: gothic-pages
description: "The complete page manual: templ markup and the integration contract, routes with the STATIC/ISR/DYNAMIC cache ladder and BFF endpoints, htmx 4 server round-trips, WASM client state (observables, topics, typed fetch), responsive Tailwind styling, CSS Modules (per-page/component stylesheets, CSSModule, scoped *.module.css + CSSClass, collision warnings), and the built-in optimization kit. Use when building or editing any page, route, htmx form, WASM component, responsive layout, or CSS module."
applies_to: "core@>=1.0.0,<2.0.0 components@>=1.0.0 middlewares@>=1.3.0"
---

# Gothic pages: the complete page manual

This is the complete manual for building a Gothic page: the markup layer
(templ), routes and the cache ladder, the htmx server round-trip, client
state in WASM, responsive styling, and the built-in optimization kit. The
concepts and rationale (one language end to end, the server as the source
of truth, the JS decision) live in `gothic-philosophy`; this skill is the
practice: what to write, in which file, with which API. Read the sections in
order for a new page; each topic carries one canonical explanation and its
example.

**Section map:** the markup language (templ) → routes and caching → htmx:
the server round-trip → WASM: client state and data → responsive styling →
the native features at a glance → CAN/CANNOT → pitfalls.

## The markup language: templ

`.templ` files hold ordinary Go plus **templ components**: markup and code
that `templ generate` compiles into Go functions returning
`templ.Component`. The syntax will feel like JSX to anyone who has written
React or Vue, but the types are **static Go**, the output is plain
server-rendered HTML, and there is no virtual DOM, no client runtime, no
hydration diff: the HTML is the truth (concepts: `gothic-philosophy`). In
Gothic, `hot-reload`/`gothic build` run `templ generate` for you; never
hand-edit the generated `_templ.go`. The VS Code extension formats `.templ`
files and hides the generated ones.

### The Gothic integration contract

- Per `.templ` file, the **first** `var X = routes.RouteConfig[T]{...}` is
  the route config and the **first exported func returning
  `templ.Component`** is the route renderer: helper/fragment funcs go
  **below** it. If the file needs more templ funcs (fragment helpers,
  sub-components), declare them below that first function; anything
  declared above it displaces the route handler. Prefer one
  page/component per file; multiple funcs are legal only in the
  first-below order.
- No `RouteConfig` var → the route falls back to `routes.DefaultConfig`
  (STATIC, GET), silently.
- Props are **typed**: the `T` in `RouteConfig[T]` is the templ function's
  first argument, filled by the route's `Middleware` per request. Every
  templ func takes a props argument, even when `interface{}` + `nil` (the
  custom 404).
- `src/pages/` own routes; `src/components/` hold reusable components and
  return **fragments only**; document tags (`<html>/<head>/<body>`) belong
  to `src/layouts/`.

### Components and composition

```templ
templ Page() {
    @headerTemplate("Hello")        // call a component with @
    <div>Label: @icon() Home</div>  // inline composition
}

// Page-private helpers live BELOW the route func (the integration contract
// above): anything declared above it displaces the route handler.
templ headerTemplate(name string) {
    <header><h1>{ name }</h1></header>
}
```

- **Children**: `@wrapChildren() { <div>...</div> }` wraps content the
  component renders with `{ children... }` (passed via the Go context;
  `templ.WithChildren` / `templ.GetChildren` / `templ.ClearChildren` for
  code components).
- **Components as parameters**: pass `templ.Component` values around and
  render them with `@contents`: this is how layouts take page content.

### Expressions `{ expr }`

Interpolate Go values into content: literals, variables, struct fields, and
functions, including ones returning `(string, error)` (the error surfaces
with its source location on `Render`). Interpolation is supported for
strings, numbers and booleans (+ aliases of those), and is **context-aware
auto-escaped**: `</div><script>...` renders escaped, XSS-safe by default.

### Elements and attributes

- All tags must be closed; templ knows void elements and renders
  `<img ...>` without the closing slash. Output is minified.
- Constant attributes in double quotes; dynamic ones as expressions:
  `data-testid={ testID }` (auto attribute-encoded).
- **Boolean attributes**: `noshade` or `disabled?={ bool }` (present only
  when true).
- **Conditional attributes** (an `if` inside the element tag):
  `<hr style="..." if show { class="active" } />`.
- **Dynamic keys**: `{ "data-" + name }={ value }`, sanitized at render
  time (structural names become `data-templ-failed-sanitization`; URL
  attributes are sanitized as URLs; event-handler values must be a
  `templ.ComponentScript`).
- Attribute-string functions may return `(string, error)`.

### Branching and loops

`if`/`else`, `switch` and `for` are plain Go inside the markup: list rows,
empty states and fallbacks read like code, not like a template dialect.

### CSS and style

- Static `class`/`style` strings in the markup; **dynamic style values**
  via `style={ ... }`, which accepts a `string`, `templ.SafeCSS`, a
  `map[string]string`, conditional entries with
  `templ.KV("border-color: #ff3860", hasError)` (applied only when true),
  and functions (including `(string, error)`); multiple values merge.
- templ also has typed CSS class templates; in Gothic, prefer **Tailwind
  utilities in the markup** ("Responsive styling" below) and reserve
  templ's style machinery for genuinely computed values.

### Fragments (the htmx optimization)

`@templ.Fragment("name") { ... }` names a subsection of a template; the
upstream HTTP layer can render ONLY that fragment (`templ.WithFragments`);
the templ docs themselves call this the htmx partial-update
optimization. In Gothic, htmx fragments are usually **their own templ funcs
below the route func** (the router serves them as routes); reach for
`templ.Fragment` when one template legitimately carries a subsection worth
slicing.

### OptimizedImage: two-phase loading with LCP priority

`OptimizedImage` renders a **blurred, tiny placeholder first and swaps to
the original when it arrives**: the page paints instantly instead of
popping an empty box, and the transition is smooth by design. Perceived
speed and a better LCP, which is an SEO input.

- **`Priority: true` on the above-the-fold image only**: it becomes
  `fetchpriority=high` (and is NOT lazy). Everything below the fold stays
  lazy.
- **Keyed field literals only**. `Priority` sits after `Alt`, so
  positional literals are source-breaking in practice:

```go
OptimizedImageProps{IsFirstLoad: true, ImgName: "hero", ImgExtension: "webp", Alt: "...", Priority: true}
```

- **The image workflow, end to end**:

  1. Drop the source image into `./optimize/` at the project root
     (the folder exists in every scaffold; `.png`, `.jpg`, `.jpeg`,
     `.webp` are accepted; WebP recommended, sized close to its
     display size).
  2. Run `make optimize-images` (the scaffold target) or
     `gothic optimize-images` directly (`-q <n>` overrides the encode
     quality for the run); rerun it after editing a source, the
     variants are regenerated.
  3. Every `optimize/<name>.<ext>` becomes `public/<name>/` holding
     `original.<ext>` + `blurred.<ext>`, one folder per image named
     after it. The original re-encodes lossy at the configured quality
     (JPEG and WebP; PNG stays lossless); the blurred placeholder keeps
     the source's extension, resized to `LowResolutionRate`% of both
     dimensions and encoded at a fixed low quality.
  4. Reference it with the keyed `OptimizedImageProps` literal above:
     `ImgExtension` is the source's extension without the dot and
     drives both the blurred and the original URL.
  5. Tune the knobs in gothic.config.go (`OptimizeImages.Quality`,
     default 80; `OptimizeImages.LowResolutionRate`, default 20): the
     config table lives in `gothic-config-deploy`.

### SEO: the server-rendered truth

templ renders full HTML at the server; crawlers need no JS execution. Keep
key content in the templ body, pick CRAWLER-visible route types (STATIC/ISR
for public pages; "Routes and caching" below), and keep the layout
`<head>` schema (`@gothicComponents.Styles()` +
`@gothicComponents.RuntimeScripts()`). The full SEO/GEO play:
`gothic-seo-geo`.

## Routes and caching

**Import**: `routes "github.com/gothicframework/core/router"`, always
aliased `routes` (the package itself is `package helpers`; generated code
and user code both alias it `routes`).

The CLI scans `src/pages/` and `src/components/` (`.templ`) plus `src/api/`
(`.go`) and regenerates `src/routes/routes_gen.go` on every `gothic build`.
`main.go` mounts the whole runtime as one chi middleware and registers the
generated routes:

```go
router := chi.NewMux()
router.Use(middlewares.Middleware(Config.Runtime)) // caching, /public/*, /optimizedImage/*, /_gothic/*
routes.RegisterFileBasedRoutes(router)             // pages, components, and src/api/ routes
```

### The three kinds of routes

| Kind | Lives in | Config | Returns | Use when |
|---|---|---|---|---|
| Page | `src/pages/` | `routes.RouteConfig[T]` | a full document, wrapped by a layout | the browser navigates to it |
| Component | `src/components/` | `routes.RouteConfig[T]` (optional) | a fragment only (no document tags) | reusable UI that is ALSO URL-addressable: htmx swap targets, WASM component mounts, previews |
| API | `src/api/` (`.go`) | `routes.ApiRouteConfig` | any non-templ response (JSON, bytes) | the consumer is not a templ page: BFF shapes, mobile apps, third parties, webhooks |

All three share the same discovery shape (first config var, first handler
func), the same `var_` param convention and the same cache ladder; only
`src/api/` skips the auth middleware (registered manually in `main.go`).
The sections below carry each kind's detail.

### RouteConfig (pages and components)

(Discovery (which var is the config, which func is the renderer) is the
templ integration contract above.)

```go
type LoginPageProps = interface{} // single Props struct; use interface{} when there are none

var LoginConfig = routes.RouteConfig[LoginPageProps]{
    Type:       routes.DYNAMIC,        // required: STATIC, DYNAMIC or ISR
    HttpMethod: routes.GET,
    Middleware: func(w http.ResponseWriter, r *http.Request) LoginPageProps {
        return LoginPageProps{} // load data; chi.URLParam(r, "name") for URL params
    },
}

templ Login(props LoginPageProps) { ... }
```

`Type` must be set explicitly on every `RouteConfig` and `ApiRouteConfig`:
the zero value is `UNSET`, and registering a route without a type panics.
`ISR` also requires `RevalidateInSec > 0`; setting `RevalidateInSec` on
`STATIC` or `DYNAMIC` is rejected. Pages/components with no `RouteConfig` var
still use `routes.DefaultConfig` (`STATIC`, `GET`), and API files with no
config use `DefaultApiConfig` (`DYNAMIC`, `GET`).

### The cache ladder (STATIC / ISR / DYNAMIC)

| Type | Middleware runs | What the user gets | Use when |
|---|---|---|---|
| `STATIC` | on the first request (the cache miss) | the rendered page is cached in a route-level store (or handed to the CDN via cache headers); every later request is served from that cache, the CDN's best friend | public, non-personal pages |
| `ISR` | on cache miss | the cached page serves every request; after the TTL the NEXT request re-renders (store mode), and in headers mode the CDN's `stale-while-revalidate` refreshes in the background | public data that changes slowly: a ranking, a catalog, anything keyed by a route variable |
| `DYNAMIC` | every request | fresh render, `no-store` (never cached) | anything auth/session/per-user, or pages needing external data before they render |

What ISR buys concretely: a public ranking serves the cached render to
every visitor, and the origin re-renders at most once per TTL window
(store mode: the next request after expiry; headers mode: the CDN's
stale-while-revalidate refresh on its own schedule). The database sees one
query per interval, not one per visitor. The headers emitted on ISR
(`Cache-Control: max-age=N, stale-while-revalidate=N, stale-if-error=N`)
are honored by the CDN in front of the app (`gothic-config-deploy`). In
`CACHE_CONTROL_HEADERS` mode the framework stamps that default only on 2xx
responses and only when neither the middleware nor the handler set its own
`Cache-Control`; errors and redirects get no default cache header.

### The cache trap (before any auth or per-user page)

On `STATIC` and `ISR` the middleware does NOT run per request: the cached
render is what everyone sees. A `STATIC` route runs its `Middleware` on
the first request (the cache miss); from then on every request (every
user, every session) is served from the cached render. An auth check, a role check, a per-user
field or a `var_` param read on such a route runs once (or goes stale): it
does not protect anything and can serve one user's data to another,
authenticated or not. Personalized, session-, role-, auth-, or
locale-dependent pages are `DYNAMIC`. This is the single most frequent
route-type mistake.

The mistake, as a pair:

```go
// WRONG: an auth check on a STATIC route runs once (the first request,
// the cache miss); from then on the cached render serves every request,
// user or not.
var AccountConfig = routes.RouteConfig[AccountProps]{
    Type: routes.STATIC,
    Middleware: func(w http.ResponseWriter, r *http.Request) AccountProps {
        // user := requireSession(r) // runs once, protects nothing after
        return AccountProps{}
    },
}

// RIGHT: per-user, session or role pages are DYNAMIC: the middleware runs
// on every request.
var AccountConfig = routes.RouteConfig[AccountProps]{
    Type: routes.DYNAMIC,
    // Middleware loads the session per request here
}
```

### Middleware as the guard (redirects and rejections)

A `Middleware` that writes its own response ends the request: a status
>= 300 (a redirect, a 401, a 403) means the route handler never runs and
nothing is cached: the middleware's response IS the response. That is the
auth-guard contract on a `DYNAMIC` route:

```go
Middleware: func(w http.ResponseWriter, r *http.Request) AdminProps {
    if !sessionOK(r) {
        http.Redirect(w, r, "/login", http.StatusSeeOther) // ends the request
        return AdminProps{} // unreachable when the response was written
    }
    return AdminProps{User: userFrom(r)}
},
```

On `STATIC`/`ISR` a rejection >= 400 cannot guard per request (the cache
trap above) and prints a one-time stderr warning instead: another reason
guard pages are `DYNAMIC`.

### Other RouteConfig fields

`RevalidateInSec` (ISR TTL, required and `> 0` on `ISR`; rejected on
`STATIC`/`DYNAMIC`), `WasmCompiler` / `WasmCompression` (with
`ClientSideState`, the WASM section below), `Multiplexed bool` (one shared
WASM instance across N placements of the same component type, details in
the WASM section). `Path` is auto-populated by `RegisterRoute`: leave it
unset and read it instead.

### URL params and directory mapping

`var_paramName/` directories become `{paramName}` chi params:

```
src/pages/blog/var_slug/index.templ → GET /blog/{slug}
src/pages/index.templ               → GET /
src/components/counter/counter.templ → GET /components/counter
```

Read the param in the route's `Middleware` with `chi.URLParam(r, "slug")`
and turn it into props. ISR + a `var_` param is the classic public-catalog
pattern: one cached render per slug, refreshed per TTL.

### Where code belongs

- **`main.go`**, global concerns: the chi middleware chain
  (`router.Use(...)`), auth/session middleware GROUPS (including every
  endpoint from `src/api/` that needs a login), the custom 404 catch-all
  (`router.Get("/*", ...)`), and any cross-cutting wiring that must wrap
  ALL routes.
- **The per-route `Middleware` func**, per-route data: load this route's
  props, read URL params, per-route validation. It is NOT the place for a
  global concern (and on STATIC/ISR it runs at most once; the cache
  trap).
- **Layouts (`src/layouts/`)**, the document: `<html>/<head>` with
  `@gothicComponents.Styles()` / `@gothicComponents.RuntimeScripts()` in
  the layout `<head>`. Pages use layouts; components return fragments.
- Rule of thumb: if two routes need it, it is a middleware or a helper
  package, not two copies of the same code in two `Middleware` funcs.

### API routes (`src/api/`)

Plain `.go` files, auto-registered, with full-HTTP-response caching (status
+ headers + body) and the same route-type ladder:

```go
var ProductsConfig = routes.ApiRouteConfig{HttpMethod: routes.GET, Type: routes.ISR, RevalidateInSec: 60}

func Products(w http.ResponseWriter, r *http.Request) { /* plain handler */ }
```

- Discovery: first `var X = routes.ApiRouteConfig{...}` → config; first
  top-level func with no return values → handler. Fallback:
  `DefaultApiConfig` (GET, DYNAMIC). Set `Type` explicitly on the config;
  `ISR` needs `RevalidateInSec > 0`, and `STATIC`/`DYNAMIC` reject it.
- URL params use the same `var_paramName/` convention; read with
  `chi.URLParam`.
- `src/api/` routes are registered WITHOUT auth middleware.
  Auth-protected or HTML-fragment (HTMX) endpoints are registered manually
  in `main.go` middleware groups.
- Cache keys include the HTTP method and full request URI (query string), so
  methods and query variants do not share entries.
- Cached API responses preserve shareable response headers; `Set-Cookie`,
  hop-by-hop headers, `Date` and `Content-Length` are never stored or
  replayed. Legacy cached entries without headers still decode.
- Cache status rules: a 5xx response is NEVER cached (a flaky upstream
  cannot poison the store); a 4xx IS cached (a miss is deterministic); a
  handler that errors mid-render answers 500 and caches nothing.

### When `src/api/` routes are the answer (external clients and BFF)

API routes exist for **responses that are not a templ component**. Pick
this layer when one of these is true:

- **An external client consumes the API**: a mobile app, a native client,
  a third-party integration, a webhook target. That client uses no htmx
  and expects no HTML in the response: return the exact JSON (or any byte
  format) it consumes, and nothing else.
- **A JS library demands a precise JSON shape** (chart/date-map/
  component-tree packages). Build that shape on the server instead of
  fighting it from WASM: a BFF route collects from the DB/external APIs
  and returns the exact document the library wants (the typed
  `Fetch`→`Decode` flow consumes it client-side without extra JS; the
  WASM section below).
- **Aggregation / BFF**. The Next.js-style Backend-for-Frontend page
  composition: one route merges several upstream calls into a single
  response the page renders. The page (or another component) calls this
  route instead of making N fragile cross-origin calls from the browser.

Shape of a BFF route:

```go
// src/api/chart/var_series/chart.go: GET /chart/{series}
var ChartConfig = routes.ApiRouteConfig{HttpMethod: routes.GET, Type: routes.DYNAMIC}

func Chart(w http.ResponseWriter, r *http.Request) {
    series := chi.URLParam(r, "series")
    data := collectAndShape(series) // collect from the DB/external APIs; output = the exact wire shape
    w.Header().Set("Content-Type", "application/json")
    json.NewEncoder(w).Encode(data)
}
```

- The BFF route serves every consumer: the page's WASM code calls it via
  `Fetch`/`Decode`, vendored JS reads it with `fetch()`/the library's
  loader, and external clients get the same URL. One source of truth per
  JSON shape.
- Caching type choice applies here: ISR caches the aggregated response
  (TTL for shapes that change rarely); DYNAMIC for downstream/live shapes.
- Auth: same rule as any `src/api/` handler, manual registration in
  `main.go`.

### Custom 404 (not-found)

Register a catch-all in `main.go` AFTER `RegisterFileBasedRoutes`; it
renders your own not-found page, which takes props, `interface{}`, and
receives `nil` here:

```go
router.Get("/*", func(w http.ResponseWriter, r *http.Request) {
    pages.NotFound(nil).Render(r.Context(), w)
})
```

A RouteConfig is optional for pages/components, but every templ function
MUST take a props argument (the integration contract above): that is why
the 404 page receives `nil` here.

## htmx: the server round-trip

**Import**: nothing on the page. htmx ships compiled into the framework's
static core asset (`gothic-core.wasm`) and `window.htmx` is installed at
page boot. There is no htmx JS file to load, serve, or pin;
`window.htmx.version` reports the upstream string. This section covers the
**htmx-go v4 surface (htmx 4.0.2)**.

The Go side of a page (stateful WASM components) binds htmx events through
`core/wasm/wasm-runtime/runtime`: `HTMX.On(Evt…)` / `HTMX.OnGlobal(Evt…)`
with the `HtmxEvent` constants below, plus `HTMX.Ajax`, `HTMX.Swap`,
`HTMX.Trigger`, `HTMX.AddClass`, `HTMX.Find`, `HTMX.Values`.

### The status-driven round-trip

htmx 4's per-response behavior is why the server stays the source of truth
even for a dynamic UI: the same element can receive different responses,
and each status can carry exactly the fragment that status deserves. The
default handling swaps 2xx and 3xx and does NOT swap 4xx/5xx (they fire
`htmx:error` only; 204/304 never swap), so a per-status render on an
error status re-enables the swap with the `hx-status:<pattern>` attribute
(described in the next section).

**Example, invalid login (422):** the login form posts with htmx; on a bad
credential the server answers `422` with the login form itself re-rendered,
error message inline below the input. The swap replaces the form with
itself plus the error. No client code, no WASM, no error-rendering logic
in the browser:

```html
<form hx-action="/login" hx-method="post" hx-target="#auth-panel"
      hx-status:422="swap: innerHTML">
  <input name="email">
  <input name="password" type="password">
  <div id="login-error"></div>
</form>
```

(Server side: `200` → the logged-in panel fragment, swapped by the default
2xx handling; `422` → the form again, with the validation message rendered
under the input, swapped because `hx-status:422` re-enables the swap.)

**Example, not found (404):** a lookup route (`/users/{id}`) that misses
answers `404` with the not-found component fragment; the requesting
element carries `hx-status:404="swap: innerHTML"` (or the class form
`hx-status:4xx`), and the swap renders the exact 404 component in place:
the failure state is a component, not a redirect.

### hx-status:<pattern>: per-response HCON overrides

An element (or closest ancestor) may carry `hx-status:200`,
`hx-status:20x`, or `hx-status:2xx` attributes. On a response whose status
matches (exact string, two-digit+`x`, or one-digit+`xx`), the attribute
value is parsed as HCON and its `swap` key overrides the swap for that
response, so a 200 can force `{"swap":"none"}` (fetch without swapping)
or `{"swap":"textContent"}`. Patterns are tried exact → `NNx` → `Nxx`.
When one element must swap DIFFERENTLY per status, this is the tool: e.g.
`hx-status:200='{"swap": "none"}'` on a request whose success needs no
swap.

### The v4 verb surface

- `hx-action="<url>"` + `hx-method="<verb>"` is the unified verb form.
  Verbs: `get`, `post`, `put`, `delete`, `patch`, `query`. Without
  `hx-method` the verb defaults to `get`.
- `hx-method="query"` is its own method token: the request goes out as
  HTTP `QUERY`, not GET; the receiving route must accept it.
- The per-verb attributes `hx-get`, `hx-post`, `hx-put`, `hx-patch`,
  `hx-delete`, `hx-query` still work and behave the same.
- Target/swap/select semantics are unchanged from classic htmx
  (`hx-target`, `hx-swap`, `hx-select`, OOB swaps).

### hx-partial: one response, several targets

`<hx-partial>` is **response markup, not a page attribute**: the handler
returns it inside the body it already sends, and htmx treats each one as an
extra swap. The rest of the response still goes to the request's main
target, so one round-trip updates the main region plus every satellite the
interaction touches. It is the multi-region counterpart of an OOB swap:
there the element carrying the attribute is the payload, here the template's
content is, and `hx-target` names where it lands.

```templ
// src/components/cartAdd.templ: POST /components/cartAdd
// The form swaps #cart-lines (beforeend); the partials carry total and toast.
templ CartAdd(props CartAddProps) {
    <tr id={ "line-" + props.SKU }>
        <td>{ props.Name }</td>
        <td>{ props.Price }</td>
    </tr>
    <hx-partial hx-target="#cart-total">{ props.Total }</hx-partial>
    <hx-partial hx-target="#toast" hx-swap="beforeend">
        <p role="status">Added { props.Name }</p>
    </hx-partial>
}
```

- Every partial is removed from the fragment before the main swap: the
  main target receives what is left, and each partial swaps on its own
  target, in the same round.
- Each partial carries its own `hx-target` and `hx-swap` (the configured
  default when omitted); a partial with neither an `hx-target` nor an `id`
  is dropped. Targets accept the extended selectors, resolved from the
  element that made the request: `#id` as usual, `closest`/`find`/`next`
  to stay relative to it.
- A response made only of partials skips the main swap: the main target
  keeps its content. That is how a toast or a badge arrives without
  touching the page.
- `ignoreTitle` on the partial's `hx-swap` keeps the current
  `document.title` even when the response carries one; a response that
  swaps with `none` never applies the title.

**Use it when one action updates a region and its satellites**: a form
saves and the same component refreshes its total, count and toast; a row
delete re-renders the list and the badge. The satellites belong to the
interaction that rendered the main fragment, so rendering them in the same
response keeps them consistent.

**Do not use it**:

- for a single region: a plain `hx-swap` already does that, and the partial
  adds a hop without changing the result;
- to reach a region owned by ANOTHER component: let that component make its
  own request, or reach it through a topic (`hx-trigger="topic:<name>"`),
  instead of coupling its DOM to this handler;
- as page markup: outside a response, `<hx-partial>` is an unknown element
  that renders and never swaps.

```html
<!-- Don't: dead markup in a page. A partial only means something in a
     response body, where htmx turns it into a swap. -->
<hx-partial hx-target="#cart-total">$42.00</hx-partial>
```

### htmx-config meta (HCON)

`<meta name="htmx-config" content='{"extensions":"preload","defaultSwapStyle":"innerHTML"}'>`
is read at boot and merged into `window.htmx.config`. HCON accepts JSON
objects or `key: value` pairs. The `extensions` key is a comma-separated
allowlist: `htmx.defineExtension("name", ext)` (and the v4 alias
`htmx.registerExtension`) refuse any name not in the list, logging a
console error. Register extensions from Go after the core boots, e.g.
`preload.Register()`.

### Events

v4 names events with namespaces. The Go constants keep their historic
names but point at the 4.0 strings:

| Go constant | Event that fires |
|---|---|
| `EvtBeforeRequest` / `EvtAfterRequest` | `htmx:before:request` / `htmx:after:request` |
| `EvtFinallyRequest` | `htmx:finally:request`; fires on every request round: success, HTTP error, abort, timeout, and a vetoed `before:request` |
| `EvtBeforeSwap` / `EvtAfterSwap` | `htmx:before:swap` / `htmx:after:swap` |
| `EvtFinallySwap` | `htmx:finally:swap`; after every swap round, success or error |
| `EvtBeforeInit` / `EvtAfterInit` | `htmx:before:init` / `htmx:after:init` |
| `EvtBeforeProcess` / `EvtAfterProcess` | `htmx:before:process` / `htmx:after:process` |
| `EvtBeforeCleanup` / `EvtAfterCleanup` | `htmx:before:cleanup` / `htmx:after:cleanup` |
| `EvtBeforeHistoryRestore` | `htmx:before:history:restore` |
| `EvtError` | `htmx:error` |

**The 2.x event names (`htmx:afterSwap`, `htmx:beforeSend`, …) never
fire.** A `document.addEventListener("htmx:afterSwap", …)` handler is
silently dead: migrate to the namespaced names. Several 2.x events no
longer exist at all; their Go constants remain for compile compatibility
but match nothing (disabled `EvtLoad`, `EvtSendError`, `EvtSwapError`,
history-cache family, …). Custom or extension events stay reachable via a
string cast: `HtmxEvent("htmx:sse:message")`.

### Extensions

- **preload** (`htmx-go/ext/preload`): warm the browser HTTP cache for
  `[preload]` anchors inside an `hx-ext="preload"` subtree. `hx-ext="preload"`
  + `preload="…"` attributes on anchors (and datalist-built hover targets):
  the hover issues a warm GET, the click is a cache hit; the response is
  warmed before the click, so navigation to a `STATIC` page becomes
  near-instant. Use it on nav menus and pagination; skip it on
  rarely-followed or `DYNAMIC`-heavy targets. Registration is automatic:
  the core registers preload (and, on AWS, sigv4) itself at boot, so there
  is nothing to call. Preload is built into the runtime: no script tag, no
  npm.
- **sigv4** (`htmx-go/ext/sigv4`): AWS SigV4 signing for htmx requests,
  registered through the RequestTransformer API. **AWS-only by design**:
  the signer activates when the server rendered the `gothic-provider` meta
  marker, which `RuntimeScripts()` emits only on an AWS deploy
  (`GOTHIC_PROVIDER=AWS`). A self-hosted binary (the user runs it) or a
  GCP deploy carries no marker: `Register()` is a no-op and requests stay
  unsigned. On AWS there is nothing to wire: no `hx-ext`, no config, the
  requests sign automatically (`x-amz-content-sha256`). Same-origin
  `Fetch` calls get the same treatment: on AWS their POST/PUT/PATCH
  bodies are hashed automatically (third-party URLs are never signed).
- Standalone streaming extensions from upstream (`hx-sse`, `hx-ws`,
  `hx-multipart`, `hx-live`) are not part of the framework; they install
  and work against the shipped htmx-go engine. Load them from their own
  sources if a project needs them and add each name to the `htmx-config`
  `extensions` allowlist (the htmx-config section above): from then on
  they are usable like any built-in extension.

**Installing an upstream extension, end to end.** Three moving parts: the
extension's script, the allowlist, and `hx-ext`:

```html
<!-- 1. the extension's script, pinned/self-hosted (the JS decision),
       loaded so it runs AFTER the core boots: its htmx.defineExtension
       call needs window.htmx to exist -->
<script src="/public/ext/sse.js" defer></script>

<!-- 2. allowlist the name in the layout head (parsed once, at boot) -->
<meta name="htmx-config" content='{"extensions":"preload,sse"}'>

<!-- 3. attach it on the subtree that uses it -->
<div hx-ext="sse" sse-connect="/stream" sse-swap="tick">
    <!-- the extension's own attributes drive it from here down -->
</div>
```

`hx-ext` attaches any registered extension the same way, however it was
registered (from a script, or from Go). A name outside the allowlist is
refused by `defineExtension` with a console error. The built-ins need
nothing: the core registers preload (and sigv4 on AWS) itself at boot;
only extensions YOU load need registering.

### The Topic⇄htmx bridge

- `hx-trigger="topic:<name>"`: the element refetches when the topic
  publishes.
- Per-field triggers work too: `hx-trigger="topic:cart:qty"` fires on that
  field's broadcast.
- `hx-publish="topic:<name>"`: the element publishes (notify-style) after
  its swap. The topic side is the Topics subsection of the WASM section of
  this skill.

### Initial state on the mount request (hx-vals)

A component that starts WITH state: a mount request can carry initial
parameters (`StatefulComponentData`, marshalled through `hx-vals`) and
the route's `Middleware` turns them into the component's first props.
**The initial state is a JSON object**: `StatefulComponentData` is a
`map[string]any` that marshals to JSON and rides the mount request as
`hx-vals`; a nil or empty map emits no `hx-vals` at all.

```go
// Flat JSON: the map literal IS the object {"user": "42", "theme": "dark"}.
@gothicComponents.StatefulComponentOf(&DashboardConfig,
    gothicComponents.StatefulComponentData{"user": id, "theme": theme})
```

The typical flow: the PAGE's `Middleware` loads the data, the page passes
it down, and the stateful component boots with it (nested values nest the
JSON the same way):

```go
// src/pages/dashboard.templ: the page props carry the values; the
// component's initial state is the JSON built from them.
templ Dashboard(props DashboardProps) {
    @gothicComponents.StatefulComponentOf(&DashboardConfig,
        gothicComponents.StatefulComponentData{
            "user": map[string]any{
                "id":    props.UserID, // JSON: {"user": {"id": "42", ...}}
                "email": props.Email,
            },
            "theme": props.Theme,
        })
}

// The component's own Middleware receives the values on the mount
// request and returns the typed props its templ func renders with.
```

The component's WASM boots already showing its data. Children passed to
the component render as the initial placeholder until the swap completes.

**⚠ The cache trap with state:** a stateful component fed by initial state
or per-user props must sit on a **DYNAMIC** route. On `STATIC`/`ISR` the
middleware does not run again; the mount request is served from the
cache: the state is frozen or ignored, and a per-user render can LEAK to
anyone who opens the URL, authenticated or not.

### HTMX vs Fetch: the discriminator

- Put server/BFF-rendered **HTML** in the DOM (so nested components boot)
  → `HTMX.Swap` / `HTMX.Ajax`.
- **Compute** on structured data (branch, sum, build a body) → `Fetch` +
  `Decode[T]` / `MapAny` (the WASM section below).
- Third-party API needing a secret or lacking CORS → a server-side BFF
  route, then fetch your own route.

## WASM: client state and data

htmx covers the server round-trip (forms, component updates; the htmx
section above). When the interaction is **browser-local state** (a
toggle, a menu, derived UI, file handling, data that must compose in the
client), the tool is the page's WASM.

A page/component becomes stateful via `RouteConfig.ClientSideState
func()`. The CLI extracts the body, tree-shakes same-package helpers into
it, generates an entry point, and compiles a per-page TinyGo WASM binary
(`gothic wasm`). The component is lazy-loaded via
`@gothicComponents.StatefulComponentOf(&config)`: never inline it in SSR
HTML. The helpers arrive through a **dot import** inside
`ClientSideState`:

```go
import . "github.com/gothicframework/core/wasm"
```

Everything compiles as a no-op server-side and as the real browser
implementation in the WASM binary, no build tags.

### The complete surface (the dot-import inventory)

Everything below is exported by the dot-import package. The authoritative
surface is `core/wasm` (`stubs.go` + `wasm-runtime/runtime`, each browser
file paired with a `!js` no-op stub so the same code compiles
server-side). One line each; the reactive/topic parts get their deep dive
below.

- **Reactivity**: `CreateObservable[T]`, `NewObservableField[T]` (topic
  fields), `Observe`, `ObserveWithCleanup`, `DurableObserve` + `DurableKey`
  (placement-persistent state).
- **Callbacks & lifecycle**: `CreateWasmFunc` / `CreateWasmStringFunc` /
  `CreateWasmBoolFunc` / `CreateWasmFuncWithReturn` (wire
  `onclick`/`oninput`/`onchange`, and any attribute, to Go),
  `AddEventListener`, `AddEventListenerWithEvent`, `OnUnmount`,
  `CaptureScope` / `RunInScope`.
- **DOM helpers (scope-isolated writes)**: `SetText`, `SetHTML` (trusted
  content only), `SetAttr`, `SetStyle` (camelCase CSS names), `GetValue`,
  `SetValue`, `AddClass`, `RemoveClass`, `ToggleClass`, `ClickElement`,
  `CreateElement`, `AppendChild`, `RemoveElement` all stay inside the
  calling placement's `[data-gothic-scope]`. The read-side finders search
  the WHOLE document instead: `GetElementById`, `QuerySelector`,
  `QuerySelectorAll`, `JS`, `Window`, `Document`.
- **Navigation**: `Navigate`, `PushState`, `GoBack`, `Reload`.
- **Native browser APIs**: the `JS`/`JSValue` escape hatch, `ExecJS`,
  `ConsoleLog`, `CopyBytesToGo`/`CopyBytesToJS`, `WriteClipboard`,
  `TriggerDownload`, `GetFileBytes` (reads a file input), `Fetch` /
  `FetchAsync` / `FetchChan` (the `Response`: `Text`/`Bytes`/`OK`/
  `MapAny`), `LocalStorage*` / `SessionStorage*` / `Cookie*`.
:::gothic core@>=1.8.0-beta.2
- **Cancellable Fetch**: `FetchCancelable(url, cfg...) *FetchHandle`
  (`Cancel()`, `Result <-chan FetchResult`), `FetchChanContext(ctx, url, cfg...)`,
  `FetchContext(ctx, url, cfg...)`, `FetchAsyncContext(ctx, url, cfg, done)`,
  `FetchAsyncCancelable(url, cfg, done) *FetchHandle`; sentinels
  `ErrFetchCancelled` / `ErrFetchTimeout`; `FetchContextSignal` (any
  `context.Context` satisfies it).
:::

- **Typed JSON (no reflection)**: `Decode[T]` / `Encode[T]` are rewritten
  at build time into straight-line code; `NewEncoder`/`NewDecoder` are the
  raw little-endian binary codec the topic codegen drives.
- **Topics**: `CreateTopic` + `TopicConfig` (Name / Compression /
  Compiler / SubscriberFnName), `ObservableField`
  (`Get`/`Peek`/`Set`/`ApplyExternal`), key factories
  `BinaryKey`/`CustomKey`/`AutoKey`; the htmx bridge
  (`hx-trigger="topic:<name>"` / `hx-publish="topic:<name>"`).
- **The `HTMX` struct**, Go-side control of the htmx engine:
  `On`/`OnGlobal`/`Off`, `Ajax`, `Swap`, `Trigger`, `Values`,
  `AddClass`/`RemoveClass`/`ToggleClass`/`TakeClass`, `Find`/`FindAll`/
  `Closest`, `Process`, `Remove`. Event constants and v4 pitfalls: the
  htmx section of this skill. Semantics: `On` binds within the calling
  scope's subtree and auto-releases on teardown; `OnGlobal` binds
  `document.body`; `Off(event, h)` detaches EVERY registration for that
  event in the scope (`h` is accepted and ignored); `Ajax` takes
  `AjaxOpts{Target, Source, Swap, Values}` (zero fields omitted) and the
  `SwapStrategy` constants cover the hx-swap vocabulary, or cast a raw
  modifier string: `SwapStrategy("innerHTML show:top")`; `Swap`/`Ajax`
  swap trusted HTML only: the response may carry scripts.
- **Compiler options (per route)**: `WasmCompiler` (`GothicTinyGo`
  default, `LocalTinyGo`, `Golang` for full stdlib), `WasmCompression`
  (Brotli/Gzip), `Multiplexed`.

`JSValue` methods: `Get`, `Set`, `Call`, `New`, `String`, `Int`, `Float`,
`Bool`, `IsNull`, `IsUndefined`, `Truthy`, `Index`, `SetIndex`, `Length`.
Iterate a `QuerySelectorAll` result with `.Length()` + `.Index(i)`: Go
`range` does not work over it. `ExecJS(script)` evals JavaScript: the last
resort after the named helpers and `JSValue`; when you must use it,
document why no named helper covers the need.

### Shared logic and shared state

- **Shared logic, external package.** Logic used by more than one
  component or page lives in a plain leaf package (project-local import).
  Requirements for it to compile into the WASM cleanly:
  - TinyGo-clean: no `net/http`, `crypto/tls`, `os/exec`, transitively.
  - No package-level `var` or `init()` referenced from `ClientSideState`:
    **build error**. Use `const` and pure `func`.
  - Same-package `func`/`const`/`type` referenced by `ClientSideState` are
    inlined transitively, and the tree-shaker inlines what the body of an
    imported package reaches; a change in an imported package invalidates
    the WASM cache of every page that uses it.
- **Shared STATE (values, not logic)** across components or pages is a
  **Topic** in `src/topics/`, never a package global (they cannot be
  reached from `ClientSideState` at all).

### Observables in practice

```go
count := CreateObservable(0)

Observe(func() {
    SetText("count", strconv.Itoa(count.Get()))
}, count) // the deps list decides what re-runs the effect

CreateWasmFunc("increment", func() {
    count.Set(count.Get() + 1) // Get() here just reads, no subscription
})
```

- List **every** observable the effect reads in the deps list: `Get()`
  inside the body does not subscribe; a missing dep is the classic "the
  UI stopped updating" bug. Effects re-run only for observables listed in
  the deps list, once per `Set()`.
- Compute derived values **inside** the effect; do not store them in
  extra observables.
- Loading state: an observable `busy` toggled by the callback, and an
  `Observe` that flips `SetAttr("submit", "disabled", ...)` plus a spinner
  class.
- DOM writes go through the scope-isolated helpers (`SetText`, `SetHTML`,
  `AddClass`, `SetAttr`, `SetStyle`): they search the calling component's
  own `[data-gothic-scope]` subtree, so two placements of the same
  component never collide. CSS property names are camelCase
  (`backgroundColor`, not `background-color`). `SetHTML` is for trusted
  content only.
- Resources recreated on dep change (timers, connections) →
  `ObserveWithCleanup(fn, deps...)`; its cleanup runs before each re-run;
  with no deps the cleanup is discarded. Teardown of the placement runs
  `OnUnmount` cleanups automatically.
- `*Observable[T]` has `Get`/`Set` only. `Peek()` exists only on topic
  fields (`*ObservableField[T]`).

The classic bug, as a pair:

```go
// WRONG: price is read inside the effect but missing from the deps list:
// the total never re-renders when price changes (the frozen-UI bug).
Observe(func() {
    SetText("total", strconv.Itoa(count.Get()*price.Get()))
}, count)

// RIGHT: every observable the effect reads is in the deps list.
Observe(func() {
    SetText("total", strconv.Itoa(count.Get()*price.Get()))
}, count, price)
```

### Topics (cross-component shared state)

Use Topics when ≥2 independent WASM components share state;
`CreateObservable` for state local to one component.

```go
// src/topics/counter_topic.go: src/topics/ is a required folder; run `gothic wasm`
package gothicwasm

import . "github.com/gothicframework/core/wasm"

type Counter struct {
    Count int
    Theme string `gothic:"skip"` // skip: not broadcast (keeps payloads small)
}

var CounterTopic = CreateTopic(Counter{}, TopicConfig{Name: "counter", Compression: BROTLI})
```

`gothic wasm` generates `src/topics/topic_gen.go` with the typed accessor
(`func CounterTopic() *counterTopic`). **There is no mount step and no
manager component**: calling the accessor inside any component's
`ClientSideState` auto-registers the topic with the always-loaded static
core hub.

- Field methods: `Get()` (read + register dep, use in `Observe`
  closures), `Peek()` (read without dep, use in `CreateWasmFunc`
  callbacks), `Set()` (write + broadcast).
- `topic.Field.Set(v)` broadcasts only that field: prefer it over
  whole-struct `topic.Set(struct)` on hot paths (whole-struct makes the
  hub diff fields).
- Wire: little-endian binary codec, auto-generated; `gothic:"i32|u32|skip"`
  tags adjust it. Keep payloads under ~100 kB: WASM32 linear memory never
  shrinks.
- Every topic needs a unique `TopicConfig.Name`. Supported field types:
  primitives, aliases, slices, maps (≤2 nesting levels), pointers, nested
  structs, `time.Time`.
- The bus is last-write-wins and coalesces: two `Set()`s inside one tick
  can collapse into a single broadcast, so never build logic on every
  intermediate broadcast landing; the final value always converges.
- `ObservableField.Set()` updates the local value immediately and notifies
  subscribers when the core echoes the write back: an `Observe` may run a
  tick after the `Set()`, not synchronously.
- htmx bridge: `hx-trigger="topic:<name>"` refetches on publish;
  `hx-publish="topic:<name>"` publishes (notify-style) after a swap (the
  htmx section above).

### Durable state per placement (DurableObserve)

`DurableObserve` + a stable `data-gothic-durable-key` persist one
placement's reactive state across re-mounts. The contract:

- Signature: `DurableObserve[T](field string, obs *Observable[T], encode
  func(T) string, decode func(string) T)`: the encode/decode pair is
  yours (plain strings for simple values).
- Lifetime is the PAGE SESSION: the state survives a re-mount of the
  placement, but a full reload drops it and nothing is server-persisted
  (that is LocalStorage territory, or a Topic plus a server).
- No stable key = a silent no-op: `DurableObserve` behaves as a plain
  observable. The key is caller-declared: a page singleton uses the
  component name; a multiplexed row uses a stable row id (a random scope
  id cannot key a re-mount).
- The empty string is a real stored value: a cleared field replays the
  clear over the mount default.
- It is store-only and private to the placement: sharing between
  components needs a Topic.

### Client-side storage

Three same-shaped helper families pick lifetime per need:

- `LocalStorageSet(key, value)` / `LocalStorageGet(key)` /
  `LocalStorageRemove(key)`: per-origin, survives restarts (`Get` returns
  `""` when missing). Default-first choice for UI persistence (theme,
  drafts, prefs).
- `SessionStorageSet/Get/Remove(key…)` (per-tab session): survives
  reloads, dies with the tab.
- `CookieSet(key, value, opts ...CookieOptions)` / `CookieGet(key)` /
  `CookieDelete(key)`: the only one the server can read on the next
  request; pass `CookieOptions{…}` for path/expiry semantics. HttpOnly
  cookies set by the server are NOT readable here (browser policy).

### Scopes and teardown

Each placement gets a unique scope ID stamped as `data-gothic-scope`;
callbacks dispatch per-scope via a registry, so two instances never
collide. A page-level MutationObserver tears down instances removed from
the DOM: user `OnUnmount(fn)` cleanups run, listeners detach, JS refs
drop, then the instance halts, plus per-scope auto-cancel of in-flight
`Fetch`/htmx requests. Full-page hx-boost navigation tears down the
previous page scope automatically.

**The async rule:** a goroutine does not inherit the placement's scope.
Capture before spawning and re-establish inside for any DOM work, and
keep blocking calls outside the scope callback:

```go
scope := CaptureScope()
go func() {
    resp, err := Fetch("/api/slow") // blocking work, no scope around it
    RunInScope(scope, func() {
        if err == nil {
            SetText("result", resp.Text())
        }
    })
}()
```

`OnUnmount(fn)` returns a deregister func (idempotent) for a cleanup that
must unregister itself earlier than teardown.

`Multiplexed: true` shares ONE WASM instance across all placements of the
component type; each placement keeps its own isolated scope, and the
instance halts when the last placement unmounts. Topic managers are never
multiplexed, and `Multiplexed` never mixes with `CreateWasmFuncWithReturn`
(the bare-global callback collides across shared scopes).

### Files: download and upload

**Download needs no client code.** A plain anchor to a route that serves
the bytes does it:

```html
<a href="/files/report/{id}" download>Export</a>
```

Per-user files → the route must be `DYNAMIC` (the cache trap applies
verbatim to file routes).

**Upload** reads the file in Go and streams chunks:

```go
CreateWasmFunc("upload", func() {
    go func() {
        data := GetFileBytes("doc") // blocks until FileReader completes; nil on failure
        const chunk = 512 * 1024
        for start := 0; start < len(data); start += chunk {
            end := min(start+chunk, len(data))
            Fetch("/api/upload", FetchConfig{
                Method:    "POST",
                BodyBytes: data[start:end],
                Headers: map[string]string{
                    "Content-Range": fmt.Sprintf("bytes %d-%d/%d", start, end-1, len(data)),
                },
            })
        }
    }()
})
```

`GetFileBytes(id string) []byte` reads the first file of a
`<input type="file">` (blocks until FileReader completes; `nil` on any
failure). The receiving route (`src/api/`) reassembles the chunks;
validation stays server-side. There is no data-URL helper: a text file
preview is `string(data)`; image previews via data-URL would be an
upstream request (or serve the file from a route).

### Fetch: the discipline and the API

**Default: the non-blocking forms.** A blocking `Fetch` freezes the whole
component while it runs: every button, every handler, nothing answers
until it returns. It is for the rare case where the data must exist
**before anything else happens** in that flow (and even then, inside a
goroutine):

```go
// The default: fire N, collect N; the UI never blocked.
CreateWasmFunc("refresh", func() {
    go func() {
        stats := FetchChan("/api/stats")
        events := FetchChan("/api/events")
        a, b := <-stats, <-events // collect at your pace; composes with select
        _ = a
        _ = b
    }()
})

// One-shot callback form: done runs in the component's scope, no goroutine.
FetchAsync("/api/notifications", FetchConfig{}, func(resp Response, err error) {
    if err == nil && resp.OK() {
        SetText("badge", strconv.Itoa(len(resp.Bytes())))
    }
})
```

The blocking form: `Fetch(url string, cfg ...FetchConfig) (Response,
error)` runs the browser's fetch and blocks the component until complete
(asyncify). It must be called inside a goroutine or a `CreateWasmFunc`
handler, never at the top level of `ClientSideState`. `Fetch` is subject
to browser CORS.

```go
CreateWasmFunc("load", func() {
    go func() {
        resp, err := Fetch("/api/todos/1")
        if err != nil {
            SetText("error", "failed: "+err.Error())
            return
        }
        if !resp.OK() { // 200..299
            SetText("error", "http "+strconv.Itoa(resp.Status))
            return
        }
        SetHTML("result", resp.Text())
    }()
})
```

```go
type Response struct {
    Status  int               // HTTP status code
    Headers map[string]string // lower-cased keys, e.g. "content-type"
    Body    []byte            // raw body bytes
}

func (r Response) Text() string                    // string(Body)
func (r Response) Bytes() []byte                   // binary payloads, untouched
func (r Response) OK() bool                        // Status in 200..299
func (r Response) MapAny() (map[string]any, error) // untyped JSON, object roots only
```

`FetchConfig` fields: `Method` (default GET), `Headers`, `Body` (text),
`BodyBytes` (binary, used when `Body` is empty), `Query` (URL-encoded
automatically). Common header recipe: a CSRF token read from the meta
(`QuerySelector("meta[name=csrf-token]").Get("content")`) goes into
`FetchConfig.Headers`.

Async forms: `FetchAsync(url, cfg, done func(Response, error))`: `done`
runs in the calling component's scope, no goroutine needed.
`FetchChan(url, cfg...) <-chan FetchResult`: one result per call; fire
N, collect N (`Promise.allSettled`), composes with `select`. Every
`Fetch`/`FetchAsync`/`FetchChan` registers an `AbortController` on the
calling scope: **in-flight requests abort automatically on teardown**;
nothing to wire.

:::gothic core@>=1.8.0-beta.2
#### Cancellable Fetch: explicit Cancel, context, and one terminal result

Use the cancellable forms when the user can abandon a request (a route change,
a modal closed, a stalled asset) or when a worker must wait for the request to
actually abort before joining. Every cancellable request settles with
**exactly one** terminal `FetchResult` for success, transport failure, explicit
cancel, context cancel/deadline, component scope teardown (even while sibling
scopes keep the instance alive), and whole-instance halt.

```go
// Handle: Cancel() is idempotent, nil-safe and callable from any goroutine/callback.
h := FetchCancelable("/api/slow", FetchConfig{Method: "GET"})
h.Cancel()
res := <-h.Result
if errors.Is(res.Err, ErrFetchCancelled) {
    // local abort + cleanup acknowledged; safe to join the worker
}

// Context forms: any context.Context satisfies FetchContextSignal.
ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
defer cancel()
res := <-FetchChanContext(ctx, "/api/slow")   // channel
resp, err := FetchContext(ctx, "/api/slow")   // blocking

// Callback forms: done runs once in the calling scope.
FetchAsyncContext(ctx, "/api/slow", FetchConfig{}, func(resp Response, err error) {
    if errors.Is(err, ErrFetchTimeout) { /* deadline expired */ }
})
h2 := FetchAsyncCancelable("/api/slow", FetchConfig{}, func(resp Response, err error) {
    if errors.Is(err, ErrFetchCancelled) { /* explicit Cancel */ }
})
h2.Cancel()
```

`res.Err` is `ErrFetchCancelled` (explicit cut, cancelled context, scope
teardown, instance halt) or `ErrFetchTimeout` (context deadline), compared with
`errors.Is`; ordinary transport failure is neither. Cancellation is a **local**
acknowledgment: it aborts the request's real `AbortController`, releases pending
callbacks, and deregisters the scope hook. It is not proof the remote server
stopped processing or that the socket closed.

- **Do / Don't**:
  - Do use `FetchCancelable` when a separate control (button, route change)
    triggers cancellation; do call `h.Cancel()` directly instead of racing a
    timeout channel and abandoning the underlying transfer.
  - Do use `FetchAsyncCancelable` (or `FetchChanContext`) when a worker must
    observe cancellation after unmount; `FetchAsyncContext`'s `done` is
    intentionally suppressed on teardown, while `h.Result` still settles.
  - Do compare `res.Err` with `errors.Is(..., ErrFetchCancelled)` /
    `ErrFetchTimeout`; don't string-match browser abort messages.
  - Don't use blocking `Fetch`/`FetchContext` on the interaction path when the
    UI must stay responsive; use `FetchChanContext`/`FetchAsyncContext` or a
    goroutine.
  - Don't expect `Fetch`, `FetchAsync`, or `FetchChan` to accept a context or
    deliver a terminal result on teardown; they keep automatic abort-on-unmount
    only — use the cancellable forms when the caller must observe cancellation.
  - Don't treat a cancellation result as proof the server stopped processing;
    it acknowledges local abort and cleanup only.
:::


`resp.MapAny()` is the untyped read of a JSON body: object →
`map[string]any`, number → `float64`; never panics; requires a JSON
**object** root.

### Decode[T] / Encode[T]: typed JSON without reflection

WASM components run under TinyGo, whose `reflect`/`encoding/json` are
partial and discouraged. The CLI detects each `Decode[T]`/`Encode[T]` call
at build time and replaces it with generated straight-line code: neither
`reflect` nor `encoding/json` enters the binary.

```go
v, err := Decode[shared.EchoStruct](resp)   // explicit struct type arg, always
body := Encode[shared.EchoStruct](sent)     // typed marshal → request-body bytes
```

**Two non-negotiable rules:**

1. **The type argument is mandatory, explicit, and must be a struct.** The
   rewrite is a surgical byte-offset edit of the call site:
   `Decode(resp)` / `Encode(v)` / `Decode[int](resp)` all fail the build.
2. **The DTO package must be `net/http`-free.** A cross-package
   `Decode[T]`/`Encode[T]` compiles T's package into the WASM `main`;
   TinyGo cannot build `net/http`. Put shared DTOs in a leaf package
   (reference convention: `src/shared`): struct declarations only, no
   `net/http`/`reflect`/`encoding/json`, imported by BOTH the server
   handler and the WASM page (the own-BFF pattern: one struct, two
   importers, zero drift).

```go
// src/shared/echo.go: TinyGo-safe DTO
type EchoStruct struct {
    Message  string     `json:"message"`
    UserName string     `json:"user_name"` // json key ≠ Go field name is honored both ways
    Nested   EchoNested `json:"nested"`
}
```

Decode coercion: missing key / `null` → zero value; `json:"name"` tag
matched (falling back to field name); `json:"-"` skipped; nested
structs/slices/pointers/string-keyed maps supported; embedded fields
flattened; unknown keys ignored; **numbers decode through `float64`:
int64 above 2^53 loses precision (send as strings)**. Encode: fields in
struct order keyed by `json:` tag; `json:"-"` skipped; nil
slices/pointers/maps → `null`; **`,omitempty` is a no-op: the field is
always emitted**.

### Compiler choice

`WasmCompiler: routes.GothicTinyGo` (default) or `routes.LocalTinyGo`;
`routes.Golang` is only for code that transitively needs full stdlib
(check the DTO rule above before switching). `WasmCompression`: Brotli or
Gzip.

Per-page binaries live at `public/wasm/<hyphenated-path>.wasm`
(`/user/{id}` → `user-id.wasm`), pre-compressed (`.br`/`.gz`) and served
with the right encoding headers; the runtime core assets stay at
`/_gothic/*`. The cache key is a source fingerprint: if the toolchain or
the CLI changed but the code did not, force a rebuild with `gothic wasm
clean` + `gothic wasm`.

## Responsive styling

Style in Gothic is **Tailwind utility classes written directly in the
templ markup**. The project root carries a `tailwind.config.js`; the CSS
build compiles exactly the utilities the markup uses (no unused CSS),
`hot-reload` rebuilds it on save, and the MCP's `build_css`/`sync` force
it. Keep generated files OUT of `content` (the scaffold config already
carries `"!./src/**/*_templ.go"` and `"!./src/**/*_gen.go"`): scanning
them churns the watcher and can silently stop CSS rebuilds. There is no CSS-in-JS runtime and no style bundle living in
JavaScript: the style state sits in the same HTML that htmx reads and
WASM manipulates, which is the framework's whole stance
(`gothic-philosophy`).

:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
For CSS that does not belong inline (complex selectors, keyframes, per-page or
per-component rules), **CSS Modules** ship the file-per-module workflow in the
next subsection: still zero JavaScript, one content-hashed stylesheet per
module, loaded only where a page or component asks for it.
:::

### CSS Modules: per-page and per-component stylesheets

:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
Tailwind utilities are the default style layer. When a page or component needs
real CSS (complex selectors, animations, design tokens), put it in its own file
under `src/css/` and load it exactly where it is used:

```text
src/css/app.css                  → public/styles.css                     (global Tailwind entry, linked by Styles())
src/css/pages/home.css           → public/css/pages/home.css?v=<hash>     (plain module)
src/css/pages/scoped.module.css  → public/css/pages/scoped.module.css?v=<hash> (opt-in scoped module)
```

- Any `*.css` under `src/css/**` (any subfolder) is a module; `gothic css`,
  `gothic build`, `hot-reload`, and `deploy` compile it automatically. Output
  mirrors the path under `public/css/` with a content-hash query
  (`?v=<sha256(output)[:16]>`), so browsers and CDNs fetch fresh CSS after a
  deploy while unchanged modules stay cached.
- Load a module with `@gothicComponents.CSSModule("<path relative to src/css>")`
  in a layout, page, or component. It renders the stylesheet `<link>`; the same
  module is emitted once per response even when the component appears several
  times.
- Write classes normally in the markup — no binding or helper is needed. Plain
  CSS is minified in Go; `@apply`, `theme()`, `config()`, `@screen`,
  `@responsive`, `@variants`, `@import`, and `@layer base|components|utilities`
  route the file through Tailwind. `@tailwind` directives stay ONLY in
  `src/css/app.css`; putting them in a module fails the build with `file:line`.

```css
/* src/css/pages/home.css */
.home-title { font-size: clamp(2rem, 5vw, 3.25rem); font-weight: 800; }
.home-kicker { @apply font-mono text-[11px] uppercase tracking-[0.28em] text-pink-400; }
```

```templ
@gothicComponents.CSSModule("pages/home.css")
<h1 class="home-title">Welcome</h1>
<p class="home-kicker">News</p>
```

- **Collision warning**: plain modules share the class namespace. When two
  modules loaded together by the same template tree (directly, through the
  layout, or through referenced components) define the same class, the build
  prints an English warning (`warning [css-class-collision] ...`) and writes
  `.gothicCli/css-warnings.json`; the MCP `build_css`/`sync` result carries the
  same `warnings`. It warns, never fails — rename the class or use a scoped
  module.
- **Opt-in class scoping**: name the file `*.module.css` to hash local classes
  and `@keyframes`; `composes` (local, cross-module `from "./other.module.css"`,
  or `from global`) and `:global(...)` work. Read the generated class with
  `gothicComponents.CSSClass("pages/scoped.module.css", "title", "extra-class")`
  (returns a string, extra Tailwind classes allowed);
  `LookupCSSClass(module, class)` returns `(string, error)` for computed names.
  Literal `CSSModule(...)` / `CSSClass(...)` calls in `.templ` are validated at
  build time (`file:line` on typos); `@import` inside `*.module.css` is rejected.
- **Do / Don't**:
  - Do colocate each stylesheet with the page or component that owns it and load
    it with `CSSModule`; don't put page-specific CSS in `app.css`.
  - Do keep `@tailwind base/components/utilities` in `app.css`; don't repeat
    `@tailwind` or global resets inside a module.
  - Do rename the class when a collision warning fires (or move it to
    `*.module.css`); don't rely on which stylesheet happens to load last.
  - Do treat `CSSModule`/`CSSClass` names as static template wiring; don't pass
    user-controlled values to them (use `LookupCSSClass` for dynamic names).
  - Do let an htmx fragment repeat a module's `<link>` (same immutable `?v=`
    URL is fetched once); don't hand-duplicate the same stylesheet link.

#### Where CSS lives: app.css vs modules

`src/css/app.css` is loaded by every page through `Styles()`; treat it as the
small global base, not a shared bucket. Put each rule in the smallest owner
that needs it:

| Location | Put here | Loaded by |
|---|---|---|
| `src/css/app.css` | `@tailwind` directives, font faces/global imports, `:root` design tokens and base element styles used by every page | every page (`Styles()`) |
| `src/css/shared/*.css` | rules shared by a layout or a family of pages (header, footer, shell) | that layout with `CSSModule` |
| `src/css/pages/<page>.css` | page-only selectors, grids and animations | that page with `CSSModule` |
| `src/css/components/<name>.css` | styles owned by one reusable component | the component with `CSSModule` (deduped per response) |
| `src/css/**/*.module.css` | scoped local classes, `@keyframes` and `composes` | wherever `CSSModule` + `CSSClass` are used |

- **Keep `app.css` small**: before adding a rule there, ask whether every page
  needs it. Resets, tokens and element defaults belong there; a page, layout or
  component rule goes in its own module. Two pages sharing a rule is not a
  reason to load it on every page — put it in a `shared/` module loaded by the
  layout they share.
- **Split by owner, not by file size**: one module per page or component (plus
  `shared/` for the shell). Split a module when it holds unrelated features or
  when only one consumer needs part of it; avoid catch-all files like `misc.css`
  or `common.css`.
- **Let Tailwind carry layout**: spacing, sizing, colors and responsive
  breakpoints stay in templ classes; use a module for what utilities express
  poorly (complex selectors, `@keyframes`, multi-step `@apply` compositions).
- **No weight budget is enforced by the framework**: the CSS payload is
  `public/styles.css` plus the module files linked by the page. After adding a
  module, confirm the loaded set with the MCP `probe`
  (`document.querySelectorAll('link[data-gothic-css-module]')`); each module's
  `?v=` content hash changes only when its own source changes.
:::

### The two breakpoint ladders

**What the CSS keys off, Tailwind's defaults (mobile-first):** base
styles apply to the smallest screen; `sm:` (640), `md:` (768), `lg:`
(1024), `xl:` (1280), `2xl:` (1536) grow it. Design mobile-first: write
the mobile layout unprefixed, then add prefixes to expand; never
desktop-first shrinking.

**What you verify against, the Chrome DevTools responsive widths:**
`320` / `375` / `425` (mobile), `768` (tablet), `1024` / `1440` (laptop),
`2560` (4K). A page that holds the whole ladder holds the real-world
spread.

### The MCP responsive workflow

```text
1. set_viewport {width: 375}      → pin the mobile width (holds across navigations)
2. navigate → view                → read the mobile layout (PNGs)
3. set_viewport 768 → view        → climb the ladder: 1024, 1440, 2560
4. zoom <selector>                → the region that breaks, at full resolution
5. compare                        → two widths side by side, cell by cell
6. diff                           → per-size baselines; re-baseline after a known-good render
7. record_start                   → then, while the take runs:
     set_viewport 375 → act (open the menu) → record_mark "375"
     set_viewport 768 → act (close it)      → record_mark "768"
     ... climb the ladder with the real interactions ...
   record_stop → record_frames    → the behavior across sizes, on video
```

`view` returns PNG stills: read them; the text maps are the text-only
fallback. Record only the pass where behavior across sizes is the
question.

### Mobile best practices (checked at mobile width)

- **No hover-only affordances**. Touch has no hover: menus, tooltips and
  actions need a tap/click trigger. Test them with `act` at 375.
- **Thumb-reach and spacing**: primary actions low and large; tap targets
  well separated.
- **No horizontal scroll at 320 to 425**: avoid fixed widths; prefer
  wrapping (`flex-wrap`), bounded text (`truncate`/`max-w-*`).
- **Real content, not lorem**: test with the longest realistic strings:
  truncation and wrapping are breakpoint bugs too.
- **Images**: the LCP image gets `OptimizedImage` with keyed props +
  `Priority: true`, variants generated by `gothic optimize-images` (the
  templ section above).
- **Type and rhythm**: readable base size at 375 before adding larger
  breakpoint sizes.

Browser-local style state (an open menu, a toggle) goes through the scope
helpers: `AddClass`/`SetStyle` inside `ClientSideState` (the WASM section
above); server-driven state arrives as markup via htmx; the static look
stays in the utility classes. Three sources, one rule: style state lives
in the HTML/DOM, never in a stylesheet runtime.

## The native features at a glance

These ship with the framework: no npm, no script tag, no extra service.
Each one exists to buy something concrete: perceived speed, CDN delivery,
database relief, or SEO. The detail lives in the sections above.

| Feature | What it buys | Section of this skill |
|---|---|---|
| STATIC / ISR / DYNAMIC cache ladder | CDN delivery and database relief: cached renders, one background refresh per TTL, CDN-honored headers | Routes and caching |
| `var_` path variables | Per-param routes with typed props; ISR + `var_` is the public-catalog pattern | Routes and caching |
| `src/api/` BFF routes | One URL, every consumer: exact JSON shapes built server-side, aggregation without fragile cross-origin calls | Routes and caching |
| Custom 404 | A not-found component rendered in place, not a redirect | Routes and caching |
| `OptimizedImage` | Instant paint (blurred placeholder → original swap) and LCP priority, an SEO input | The markup language: templ |
:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
| CSS Modules | Per-page/component stylesheets under `src/css/**`, content-hashed `?v=` URLs, loaded with `CSSModule`; collision warnings | Responsive styling: CSS Modules |
:::
| Built-in preload | Nav clicks land on a warm cache: STATIC navigation becomes near-instant | htmx: the server round-trip |

## What the agent CAN do

- Author `.templ` components with typed props, composition, children,
  branching, loops, conditional/dynamic attributes and auto-escaped
  expressions; compose layouts via components-as-parameters and children.
- Add pages/components by creating `.templ` files with a `RouteConfig`
  var, then running `gothic build` and confirming the route in
  `routes_gen.go`; add fragment/sub-component templ funcs to the same file
  BELOW the route's first exported func (never above it).
- Slice template subsections with `templ.Fragment` where it beats separate
  fragment funcs.
- Style with Tailwind utilities directly in templ markup, mobile-first,
  plus templ's conditional style expressions (`templ.KV`) when a value is
  genuinely computed; configure the project's `tailwind.config.js`.
:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
- Add CSS Modules for per-page/component CSS: create `src/css/<path>.css`, load it
  with `@gothicComponents.CSSModule("<path>")` in a layout/page/component, and use
  plain class names; use `*.module.css` + `CSSClass("module", "class", extras...)`
  when classes need automatic scope.
- Read `.gothicCli/css-warnings.json` (or the MCP `build_css`/`sync` `warnings`)
  after CSS edits and resolve every `css-class-collision` before shipping.
:::
- Choose route types per page with the cache ladder's consequences in
  mind; set `Type` explicitly on every route and `RevalidateInSec` (positive)
  on ISR routes.
- Read URL params via `chi.URLParam` inside the `Middleware` func and
  return per-request props; convert `var_` directories into typed props.
- Embed stateful WASM components with
  `@gothicComponents.StatefulComponentOf(&config)` (it reads the
  auto-populated `config.Path`) and carry initial state with
  `StatefulComponentData` (it marshals through `hx-vals`).
- Register `Multiplexed: true` for a component placed many times on one
  page.
- Build BFF routes in `src/api/` and register HTMX data endpoints and
  auth-protected endpoints manually in `main.go` groups.
- Register a custom 404 by catching `/*` in `main.go` after the
  auto-routes.
- Write htmx markup on templ pages using `hx-action`/`hx-method` or the
  legacy per-verb attributes; fragments are ordinary Gothic routes
  returning HTML.
- Use `hx-status:<pattern>` attributes to tune the swap per response
  status.
- Set framework-wide htmx config through a `htmx-config` meta (layout
  head or page body, before boot) and allowlist extensions there.
- Bind Go handlers to the namespaced events via the `Evt*` constants. The
  built-in extensions need nothing: the core registers preload (and
  sigv4 on AWS) at boot; only extensions you load yourself need
  registering.
- Add built-in preload to likely-followed links (`hx-ext="preload"` +
  `preload` attributes): it needs no setup.
- Use `OptimizedImage` with keyed props and `Priority: true` on the LCP
  image only, generating the `blurred`/`original` variants with `gothic
  optimize-images`.
- Declare observables, effects and DOM updates entirely in Go inside
  `ClientSideState`, following the deps-list rule.
- Expose element callbacks via `CreateWasmFunc` / `CreateWasmStringFunc` /
  `CreateWasmBoolFunc` (wired by `onclick`/`oninput`/`onchange`).
- Use `OnUnmount` for cleanup; `ObserveWithCleanup` for resources
  recreated on dep change.
- Spawn goroutines from `ClientSideState` with the async rule: capture the
  scope (`CaptureScope()`) before `go func()`, re-establish it
  (`RunInScope`) for DOM writes, keep blocking calls outside the scope
  callback.
- Import local project packages into `ClientSideState` (TinyGo-clean
  leaf packages used by several components), tree-shaken in,
  cache-aware.
- Share state across components/pages with Topics: declare in
  `src/topics/`, run `gothic wasm`, call the accessor everywhere.
- Persist per-placement reactive state across re-mounts with
  `DurableObserve` + a stable `data-gothic-durable-key`; persist
  UI-level values client-side with the storage helpers: localStorage
  (survives restarts), sessionStorage (per tab), cookies (the only one
  the server can read).
- Fetch from WASM callbacks and inspect status/headers/body via the
  structured `Response`.
:::gothic core@>=1.8.0-beta.2
- Cancel a specific in-flight fetch explicitly or via a context/deadline and
  wait for its terminal result: use `FetchCancelable` (handle),
  `FetchChanContext`, `FetchContext`, `FetchAsyncContext`, or
  `FetchAsyncCancelable`; check `errors.Is(err, ErrFetchCancelled|ErrFetchTimeout)`.
:::

- Send JSON (via `Encode[T]` + `FetchConfig.BodyBytes`) and binary
  bodies; upload files (`GetFileBytes`, chunked with `Content-Range`);
  serve downloads with a plain anchor + route (no client code).
- Decode responses into a shared struct the server also marshals: the
  own-BFF, zero-drift pattern.
- Use `FetchAsync`/`FetchChan` for non-blocking/fan-out patterns with
  automatic per-scope cancellation; reach for blocking `Fetch` only when
  the flow genuinely waits on the data.
- Read untyped JSON via `resp.MapAny()` for quick, schema-free access.
- Verify responsiveness: step the ladder with `set_viewport` + `view`,
  compare two widths with `compare`, hold per-size baselines with
  `diff`, zoom into any broken region at full resolution (`zoom`), force
  the CSS build when needed (`build_css`/`sync` after checking
  `build_status`), and record a pass across the ladder with real
  interactions (`record_*` + `record_mark`) when behavior must be
  confirmed in motion.
- Assemble a page that uses route types, WASM components, topics, typed
  fetch, image optimization and preload together by following the
  sections in order.

## What the agent CANNOT do

- Hand-edit `src/routes/routes_gen.go` (regenerated on every build) or
  generated `_templ.go` files (they regenerate).
- Set `RouteConfig.Path` manually: the router populates it.
- Declare a templ func ABOVE the file's first exported route func: that
  func is the route renderer; helpers go below it.
- Expect inferred Props types: the `RouteConfig[T]` type argument must
  match the templ function's first argument.
- Write `<html>/<head>/<body>` outside `src/layouts/`: only layouts own
  document tags; `src/components/` templates must stay fragment-only.
- Emit unescaped user content: auto-escaping is the default and the
  point; raw markup enters only for trusted, justified values.
- Add page JavaScript for interaction: htmx attributes and
  `ClientSideState` cover it; the only JS allowed is the vendored-library
  exception (`gothic-philosophy`).
- Put auth, session or per-user data on `STATIC`/`ISR`: the middleware
  does not run per request there; an auth check on a STATIC route runs
  once and protects nothing. Those routes are `DYNAMIC`.
- Auth-protect anything under `src/api/`: those routes register without
  middleware; move them to `main.go` groups.
- Write API endpoints as `.templ` files: `src/api/` scans `.go` files
  only.
- Expect 2.x event names to fire: listeners on `htmx:afterSwap` and
  friends are dead; use the namespaced names or the `Evt*` constants.
- Use `hx-method="query"` against a route that only accepts GET: the
  request arrives as `QUERY`.
- Gate an extension on the allowlist by registering before the
  `htmx-config` meta is parsed: the meta is read at boot, before any
  `defineExtension`.
- Serve htmx from a separate script tag or CDN: the runtime is the one
  inside `gothic-core.wasm`; a second htmx copy would shadow or conflict
  with it.
- Re-create preload with a script tag: it is built into the runtime.
- Use positional `OptimizedImageProps{...}` literals: keyed literals
  only (the field order is source-breaking).
- Mark every image `Priority: true`: LCP priority is for the
  above-the-fold image; the rest stays lazy.
- Inline a stateful component in SSR HTML: always `StatefulComponentOf`.
- Use `net/http`, `crypto/tls`, `os/exec` (or packages importing them)
  under the default compiler: build error. Use `Fetch` from `core/wasm`.
- Reference a package-level `var` or `init()` from `ClientSideState`:
  build error. Use `const`/`func`.
- Call `Peek()` on a plain `*Observable[T]`: topic fields only.
- Rely on `Get()` inside an effect body to subscribe: deps come from the
  deps list.
- Call `Fetch`/`GetFileBytes` at the top level of `ClientSideState`:
  they block; call inside a goroutine or callback.
- Run a blocking `Fetch` on the interaction path when responsiveness
  matters: use `FetchChan`/`FetchAsync` (or a goroutine at minimum).
- Share state between components via a package global or
  `DurableObserve`: globals are unreachable from `ClientSideState`,
  `DurableObserve` is store-only and private to one placement; use a
  topic.
- Combine `Multiplexed` with `CreateWasmFuncWithReturn`: the
  bare-global callback collides across shared scopes.
- Treat `Fetch`'s result as a string: it returns `(Response, error)`;
  read via `resp.Text()`/`resp.Bytes()`.
:::gothic core@>=1.8.0-beta.2
- Expect the old `Fetch`/`FetchAsync`/`FetchChan` to accept a `Cancel` or
  context, or to deliver a result after scope teardown; use the cancellable
  forms for that.
- Expect `FetchAsyncContext`'s `done` to run after unmount/halt; use
  `FetchAsyncCancelable` and read `h.Result` when a worker must join.
- Abandon a stalled request by dropping the goroutine/timeout only: the fetch
  stays alive; call `Cancel`/cancel the context and wait for the terminal result.
:::

- Decode with an inferred or non-struct type argument: build error.
- Put a DTO in a package that (transitively) imports `net/http`: TinyGo
  build failure. Use a leaf `net/http`-free package.
- Rely on `,omitempty` in `Encode`: fields are always emitted.
- Send exact int64 values > 2^53 as JSON numbers: precision loss
  through `float64`.
- Call `MapAny` on a non-object JSON root: it errors.
- Bypass CORS: cross-origin requests need server
  `Access-Control-Allow-*` headers.
- Read `HttpOnly` cookies (e.g. auth sessions): the browser sends them,
  WASM cannot read them.
- Scaffold a `.js` file to glue the page when the tools above cover it.
- Design desktop-first and shrink: base styles are the mobile layout;
  prefixes grow it.
- Rely on hover for anything a touch device must reach.
- Declare a page responsive from a single width: the ladder is the
  check.
- Treat the viewport pin as surviving a `browser_mode` relaunch: re-pin
  after switching headless/headful (`gothic-dev-mcp`).
- Move style state into a stylesheet runtime or JS style objects:
  utilities in markup, class/style toggles through the helpers.
:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
- Put `@tailwind` directives inside a CSS module: build error naming the file and
  line — keep them in `src/css/app.css` and use `@apply` in the module.
- Use `@import` inside a `*.module.css` file: rejected; use `composes ... from
  "./other.module.css"` or put global imports in `src/css/app.css`.
- Hand-edit `css_modules_gen.go`, `public/css/**`, or `.gothicCli/css-cache.json`:
  regenerate with `gothic css` / `gothic build`.
- Pass request/user-controlled values to `CSSModule(...)` or `CSSClass(...)`:
  they are static template names validated at build; use `LookupCSSClass` and handle
  the error for computed names.
:::

## Pitfalls

| Symptom | Cause | Fix |
|---|---|---|
| Wrong page renders on a multi-templ-file route | A templ func was declared ABOVE the intended route handler | Move added funcs BELOW the first exported route func |
| Prop type errors at build | `RouteConfig[T]` doesn't match the templ func's first argument | Align the type argument with the props |
| Text `user@example.com` breaks | A space before `@` turns it into a component call | Render literals as `{ "@username" }` |
| `templ generate` fails with `expected nodes, but none were found` | A text node starts with a Go reserved word (`for`, `if`, `range`, ...) | Escape it as an expression: `This is {"for"} you` |
| Whitespace-sensitive text renders collapsed | Multi-line text nodes collapse newlines | Render such strings from a Go `const` |
| Style value dropped or escaped oddly | Unsupported type in `style={ }` | Use string/`SafeCSS`/map/`templ.KV` forms |
| Script runs before it exists / duplicated per mount | A `<script>` inside a component body rendered N times | Load vendored scripts from the layout, pinned (see `gothic-philosophy`); or move the logic to WASM |
| Dynamic attribute silently renamed | Sanitization rejected an unsafe key | Fix the key; pass scripts as `templ.ComponentScript` |
| Route registers as `DefaultConfig` | No `RouteConfig` var in file | Add `var X = routes.RouteConfig[T]{...}` |
| Route panics at registration: `has no Type configured` | `RouteConfig`/`ApiRouteConfig` omitted `Type` (zero value is `UNSET`) | Set `Type: routes.STATIC`, `DYNAMIC` or `ISR` |
| Route panics: `ISR` without positive `RevalidateInSec`, or `RevalidateInSec` set on `STATIC`/`DYNAMIC` | Invalid cache config | Set `RevalidateInSec > 0` only on `ISR` routes |
| URL param always empty | Directory not named `var_paramName` | Rename the directory to the `var_` convention |
| Auth not enforced on a page | Route type is STATIC: its middleware ran once (the first cache-miss request) and the cached render is served to every later request | Use DYNAMIC for anything auth/session/role-dependent |
| Everyone sees one user's data on a "static" page | Per-user render cached (STATIC/ISR) | Route type `DYNAMIC` |
| ISR page serves stale content | `RevalidateInSec` too high | Lower it, or switch to DYNAMIC |
| Ranking page hammers the database | Route is DYNAMIC for public, slow-changing data | `ISR` + `RevalidateInSec` |
| API handler not found | No top-level no-return func in the file | `func Name(w http.ResponseWriter, r *http.Request)` |
| Preload "doesn't work" | The target is a DYNAMIC route or never followed | Preload shines on STATIC/ISR targets that users actually click |
| `hx-action` button does nothing, no console error | Pre-v4.0.1 runtime (the element was never initialised) | Update the core to the release shipping htmx-go v4 |
| JS listener never fires | Bound to a 2.x event name | Migrate to the 4.0 namespaced name |
| `hx-method="query"` request fails | Route accepts only GET | Accept the `QUERY` method, or use `hx-method="get"` |
| `hx-status:2xx` ignored on a 200 | Pattern misspelled, or the element's own `hx-swap` set on a pre-v4.0.1 core | Check the attribute name; update the core |
| `<hx-partial>` does nothing | It was written on the PAGE: partials are only read from a response | Return it from the handler, each partial with its own `hx-target` |
| Extension "not registered" console error | Name missing from the `htmx-config` `extensions` allowlist | Add it to the comma-separated list |
| htmx-config changes have no effect mid-page | Meta is read once, at boot | Full-page reload; keep config in the layout head |
| WASM component never mounts | Stateful component returned as plain templ instead of `StatefulComponentOf` | Wrap with `StatefulComponentOf(&Config)` |
| The UI stopped updating after an action | Effect reads an observable missing from the deps list | List every observable the effect reads |
| A callback from `setTimeout`/a promise hits the wrong instance | No `window.event` on the stack: the proxy falls back to the FIRST registered instance with that function name | Unique `CreateWasmFunc` names per placement (or dispatch through the explicit scope) |
| The default render flashes for a frame before the data arrives | WASM still booting: the SSR default paints first | Normal by design: the online gate replays durable/topic state before the component goes live |
| WASM unchanged after a toolchain or CLI update, no error | The cache key is a source fingerprint: toolchain-only changes do not invalidate it | `gothic wasm clean` + `gothic wasm` |
| The UI freezes while data loads (buttons dead) | Blocking `Fetch` on the interaction path | `FetchChan`/`FetchAsync`, or `go func()` around it |
:::gothic core@>=1.8.0-beta.2
| Fetch still in flight after the user cancelled or navigated away | Called `Fetch`/`FetchAsync`/`FetchChan` (automatic abort only, no caller Cancel) | Use `FetchCancelable`, `FetchChanContext`, `FetchContext`, `FetchAsyncContext`, or `FetchAsyncCancelable`; cancel and await the terminal result |
| Waiting on `<-FetchChan` hangs after unmount | Old `FetchChan` does not deliver a result on teardown | Use `FetchCancelable` handle or `FetchChanContext`; the sentinel arrives as `ErrFetchCancelled` |
| `FetchAsyncContext` callback never runs on unmount | `done` is suppressed after teardown by design | Use `FetchAsyncCancelable` and read `h.Result` to join the worker |
| Comparing abort errors by string (`AbortError: ...`) | Browser/transport messages vary | Compare sentinels with `errors.Is(res.Err, ErrFetchCancelled)` / `ErrFetchTimeout` |
| Pre-dispatch cancel test never reaches `fetch` | AWS body hashing was pending and cancellation arrived first | Pre-dispatch cancel issues no request by contract; resolve the hash or use a GET first |
| Old skill example passes `context.Context` to `Fetch` | Compile error: old Fetch has no context parameter | Use `FetchContext(ctx, url, cfg...)` or `FetchChanContext(ctx, url, cfg...)` |
:::

| Build error mentioning a package-level var/init | `ClientSideState` reached a `var`/`init()` | Use `const`/pure `func`; state → Topic |
:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
| CSS module styles missing | Module never compiled or not loaded | Add `@gothicComponents.CSSModule("path")`; run `gothic css` (or `build_css`) and check `public/css/...` |
| Build error: `@tailwind directives belong only in the global stylesheet` | `@tailwind` inside a module | Move the directives to `src/css/app.css`; use `@apply` in the module |
| Terminal/MCP warning `[css-class-collision]` | Two plain modules loaded together define the same class; last stylesheet wins | Rename the class in one module or move it to a `*.module.css` + `CSSClass` |
| Build error `unknown CSS module` / `unknown class in that module` | Typo in a literal `CSSModule("...")`/`CSSClass("...", "...")` in `.templ` | Fix the path/class; the error names `file:line` |
| Two copies of a component, one stylesheet | Expected: `CSSModule` dedupes `<link>` per response | Nothing; verify one `link[data-gothic-css-module]` for the module |
:::
| Two placements fight over the same DOM node | DOM writes outside the scope helpers, or a missing `[data-gothic-scope]` | Use `SetText`/`SetAttr`/… inside `ClientSideState` |
| State gone after navigation | Per-placement state without a durable key | `DurableObserve` + stable `data-gothic-durable-key`, or a Topic |
| Topic publish never received | Topic name mismatched, or the accessor never called in `ClientSideState` | Match `TopicConfig.Name` exactly; call the typed accessor (it auto-registers) |
| JSON field empty after fetch | DTO imports `net/http` or `Encode` not codegen'd | net/http-free DTO; `Decode[T]` (the Decode/Encode rules above) |
| Upload stalls or partial files | Chunks without `Content-Range`, or the whole body at once | Chunked `BodyBytes` + `Content-Range` (the files subsection above) |
| Image loads twice / placeholder stuck | Non-keyed literal dropped `IsFirstLoad`, or `blurred/original` variants not generated | Keyed literals + `gothic optimize-images` |
| LCP late despite lazy images | LCP candidate not marked | `Priority: true` on the above-fold image (keyed literal) |
| JS chart library demands its own JSON shape, WASM twists itself to produce it | The shape is being built client-side | Build it in a `src/api/` BFF route and render/serve there; the page consumes the same URL |
| Looks right at 1440, broken at 375 | Desktop-first styles | Mobile-first: unprefixed mobile layout, `sm:`/`md:` upward |
| Menu unreachable on mobile | Hover-only trigger | Tap/click trigger; verify with `act` at 375 |
| Horizontal scroll on small screens | Fixed widths or overflowing rows | `flex-wrap`, `max-w-*`, `truncate`; verify at 320 |
| New utility class does nothing | CSS build stale | `hot-reload` rebuilds on save; force with `build_css` |
| LCP slow on mobile | Hero image unoptimized/unprioritized | `OptimizedImage` keyed + `Priority: true` + `gothic optimize-images` |
| Layout checked at one width only | The ladder skipped | Climb 375 → 768 → 1024 → 1440 → 2560 with `set_viewport` + `view` |
