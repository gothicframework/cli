---
name: gothic-engine
description: "Gothic engine: two doors in one skill. Part I: the laws every tool, template and generated artifact must hold (naming and validation regexes, deterministic resource names, the versioning model, append-only enums, generated-file rules, CSS Modules contract, import-path hygiene); consult before changing anything with a rule. Part II: the WASM engine internals (the three actors, the two-tier gothic:* bus, the zero-copy JS bridge, the binary wire format, teardown, the TinyGO GC reality, the debugging playbook with console fingerprints). Read it when a bug smells like the engine."
applies_to: "core@>=1.0.0,<2.0.0"
---

# Gothic engine: the laws and the internals

A Gothic page has two truths: the laws every artifact must hold, and the machine that runs it. **Part I** is the lawbook; consult it before changing anything with a rule. **Part II** is the engine room; read it when the evidence points inside the WASM motor, not at app code. Every fact is stated once; the wire contracts are specified in Part II and pointed at from Part I.

## Part I: the laws (consult first)

The laws every tool, template, and generated artifact must hold. Each entry names the rule, where it is enforced, and what breaks when violated.

### Philosophy: minimal JavaScript

Gothic's design bet: the interactive parts of a web app are built with the Go/WASM runtime, not with JavaScript. The framework ships the tools: ClientSideState observables, Topics, typed `Fetch`/`Decode`, the htmx engine compiled into `core.wasm`. When a capability can be expressed in Go/WASM, that is the expected implementation:

- Do not scaffold hand-written `.js` glue files and serve them. The tooling (routes, `ClientSideState`, topics, htmx attributes) covers wiring without any page JS.
- The accepted escape hatch is a **vendored third-party library** with no Go/WASM equivalent: load its upstream `<script>` (it attaches to `window.htmx` if it is an htmx extension), and prefer documenting the reason it must be JS over porting logic into a bespoke script file.
- Reaching for `.js` before checking the Go-side tool list (`Fetch`, `Decode`, typed JSON, topics, htmx triggers/publish, preload) is the recurring anti-pattern this law exists to stop.

The full design rationale behind the bet lives in the `gothic-philosophy` skill; this section is the law as the tooling enforces it.

### Naming and validation rules

| Rule | Regex / law | Enforced at | Breaks if violated |
|---|---|---|---|
| Project name | `^[a-z0-9]+(-[a-z0-9]+)*$`: kebab, no underscore/uppercase | `gothic init` prompts/derives | Invalid project name propagates into every AWS resource name and fails bucket validation at deploy |
| Stage name | `^[a-zA-Z0-9]+$`: alphanumeric only | `gothic deploy` entry | A dash breaks the deterministic `project-stage-suffix` names and the state key `gothic/<project>/<stage>/…` |
| S3 bucket name | `^[a-z0-9][a-z0-9.\-]{1,61}[a-z0-9]$` | checked on `ProjectName-stage-suffix` before any AWS call | AWS rejects the bucket / assets target an invalid bucket |
| URL param dirs | `var_paramName/` → `{paramName}` | router + WASM path scanner | Params read empty in handlers |
| Go major suffix | a module's last segment `vN` is skipped for project-name derivation (`github.com/you/my-app/v3` → `my-app`) | `gothic init` | n/a |

### Deterministic naming

- **ResourceSuffix** = `hex(crc32.IEEE(goModuleName + ":" + projectName))`: 8 lowercase-hex chars, derived from the globally unique module path. Every machine and every fresh clone derives the SAME suffix; there is no stored app-id.
- **ECR repo, asset bucket, Lambda** are each named `project-stage-suffix` (identical strings), per stage, never shared. A shared ECR repo would let a `dev` teardown delete images a `prod` Lambda still pulls.
- **State bucket + lock table** are `project-state-suffix` / `project-lock-suffix`, shared across all stages of a project; state keys are `gothic/<project>/<stage>/terraform.tfstate`.
- **`deploy` refuses an undeclared stage** (a typo would stand up a parallel stack); **`delete` is permissive** with a warning. `--action` is restricted to `deploy|delete`; `-s` defaults `dev`.

### Versioning model

- The CLI module is `github.com/gothicframework/cli/v4` (the `/v4` path element carries the generation). The libraries `core`, `components`, `middlewares` are suffixless modules versioning independently at v1.x.
- A suffixless module cannot be tagged `/vN` (N≥2): a v2 of `core` would need a `/v2` module path.
- `gothic init` is the only command that writes framework versions into a user's `go.mod` (pinned per module); nothing else rewrites those pins. The `require` lines are the version truth: they state the intended version regardless of how the module resolves locally.

### Append-only enums

- `StaticFilesMode`: `CDN(0)`, `DISK(1)`, `EMBEDDED(2)`. **Never reorder or renumber**; ordinals are baked into projects' compiled configs and the CLI keys off them. Never rename existing identifiers (a legacy-name alias may be kept in the parser for not-yet-updated sources).
- `ConfigType`: `{UNSET, ISR, STATIC, DYNAMIC}` (`UNSET` is the zero value; registration rejects it, so every route must set `Type`); `HttpMethod`: `{GET, POST, PUT, PATCH, DELETE}`. `DefaultConfig` = STATIC+GET; `DefaultApiConfig` = DYNAMIC+GET.

### Generated files: never hand-edited

`src/routes/routes_gen.go`, `src/topics/topic_gen.go`, the root `gothic_embed.go` (EMBEDDED static mode), and everything under `.gothicCli/` are outputs of `gothic build` / `gothic wasm` / deploy. Edit the source `.templ`/`.go`/`infra/` files and regenerate. WASM cache: `.gothicCli/wasm-cache.json` (per-symbol hashes); templ cache: `.gothicCli/templ-cache.json`.

:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
With CSS Modules the generated set also includes the root `css_modules_gen.go`,
everything under `public/css/`, and the build state under `.gothicCli/`
(`css-cache.json`, `css-warnings.json`, and the `css/scoped/` staging files). Edit
`src/css/**/*.css` and regenerate with `gothic css` / `gothic build` / `hot-reload`.
:::

:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
### CSS Modules contract

- **Layout**: `src/css/app.css` is the global Tailwind entry (`public/styles.css`,
  linked by `@gothicComponents.Styles()`) and holds only site-wide base CSS:
  `@tailwind` directives, tokens, resets and element defaults. Page, component
  and layout rules live in their owning module under `src/css/**` (`pages/`,
  `components/`, `shared/`) and load only where their owner calls `CSSModule`.
  Every other `*.css` under `src/css/**` is a module compiled to
  `public/css/<same path>.css` with a content-hash URL
  `?v=<sha256(output)[:16]>`.
- **No Tailwind directives in modules**: `@tailwind` belongs only in `app.css`; a
  module that uses it fails the build with `file:line`. `@apply`, `theme()`,
  `config()`, `@screen`, `@responsive`, `@variants`, `@import`, and `@layer
  base|components|utilities` route the module through Tailwind; plain CSS is
  minified in Go.
- **Loading**: `@gothicComponents.CSSModule("pages/home.css")` emits the link from
  the generated manifest; the per-request tracker installed by
  `middlewares.Middleware` emits each module once per response.
- **Collisions**: plain modules share the class namespace; two modules loaded
  together by the same template tree that define the same class emit
  `warning [css-class-collision]` and write `.gothicCli/css-warnings.json` (MCP
  `build_css`/`sync` expose them too). Warnings never fail the build.
- **Scoped modules**: `*.module.css` hashes local classes and `@keyframes`
  deterministically; `composes`/`:global(...)` work; `@import` is rejected. Read
  classes with `CSSClass("module", "class", extras...)` (or `LookupCSSClass` for
  `(string, error)`); literal calls in `.templ` are validated at build time.
- **Cache**: `.gothicCli/css-cache.json` keys each unit by an input hash; an
  unchanged unit is not recompiled, and an edited module changes only its own
  `?v=` URL. `public/styles.css` and the module files are cacheable immutably
  because the URL changes with the content.
:::

### Import-path hygiene

- v3 user code never imports the legacy v2 module path (the pre-`gothicframework` org): `gothic migrate-v3` rewrites every such import to the `github.com/gothicframework` org modules, and the rewrite is idempotent (unknown subpaths fall back to `core`, so no legacy path is ever emitted).
- `core/router` is internally `package helpers` but is always imported aliased `routes`.

### WASM wire contracts (load-bearing)

The wire machinery (the versioned codec frame, the `gothic:topic-*` event-name contracts, the ~100 kB payload ceiling, scope isolation and teardown) is specified once, in Part II below: see **The two-tier bus (where state actually flows)** and **The wire format (codec)**. The law: those event names and frame layouts are frozen contracts; changing them ships only as an intentional, irreversible `WireVersion` break.

## Part II: the internals (when a bug smells like the engine)

Read this when the evidence points INSIDE the engine, not at app code: a performance cliff that follows no app logic, a crash whose stack is bridge plumbing, state that propagates wrong between components, a payload that balloons memory. The goal here: understand what the machine actually does, so a defect can be reproduced, fingerprinted and reported, or fixed upstream in the framework repos (`github.com/gothicframework/core`, `htmx-go`) with a PR.

### The three actors on a hydrated page

```
Actor 3  JS core (gothic-core.js + boot loader + the two wasm_exec shims)
         idempotent window globals installed once: __gothic_topic (buffer
         pool), __gothicDispatchAsync, __gothicFindScope, __gothicDurableKey,
         __gothicInstallProxy, __gothicInstances/__gothic_registry/__gothic_set,
         __gothicTeardown + the unmount MutationObserver, __gothicMux.
Actor 2  the static core (gothic-core.wasm, served from /_gothic/ with ?v=
         content hashes): ONE per page, boots once behind a
         __gothicCoreReady/__gothicCoreBooting latch. Compiled at framework
         release with the pinned TinyGo toolchain (a std-Go build is the
         documented rollback). OPAQUE: a store-and-forward hub keyed by
         (key, field) strings that NEVER decodes a payload byte: it
         byte-diffs and copies. htmx is compiled INTO this core and installs
         window.htmx at boot.
Actor 1  per-component TinyGo runtime: one small .wasm per ClientSideState,
         rebuilt on every save: the observable/effect graph, scoped DOM
         helpers, topics, durable, the codec.
```

Actors 1 and 2 never call each other directly. **Everything** between them rides Actor 3's `document` event bus plus the `__gothic_topic` buffer pool.

### The two-tier bus (where state actually flows)

- **Control plane, JSON in `CustomEvent.detail`**: `gothic:core:register` / `gothic:core:ack:<scope>` / `gothic:core:online` / `gothic:core:ping`, `gothic:core:topic-register` / `gothic:core:topic-online:<key>`, and the durable twins. Handshake metadata only: keys and field **names**.
- **Data plane, raw binary frames**: `gothic:topic-req:<key>:<field>` (send) → core stores + byte-diffs → `gothic:topic:<key>:<field>` (broadcast verbatim). The event carries only a name; the bytes are read from `__gothic_topic`. The topic-event family is exactly `gothic:topic-req:<key>:<field>`, `gothic:topic:<key>:<field>` and `gothic:topic-online:<key>`; the htmx alias binds `topic:` → `gothic:topic:`: renaming any of these strings breaks every compiled page. Durable has its own namespace, store-only (no fan-out): replay at register.

**The ordering law**: on join, the core replays every stored frame FIRST, then schedules the online ack, both `queueMicrotask`. A re-mounting component applies restored values before its online gate flips, so defaults never clobber state. And **every** cross-actor dispatch is microtask-deferred on both sides: a synchronous dispatch into a still-unwinding TinyGo asyncify stack throws `RuntimeError: unreachable`. An early write is queued, not dropped: a `Set` fired before the topic's online gate is buffered and flushed when the gate opens.

**The opacity law**: the core stores frames verbatim and byte-diffs (`DecideForward`): it never decodes. JSON-ifying the data plane reintroduces the documented heap-ratchet crash (large payloads pinned on TinyGo's no-shrink WASM32 heap). Topic payloads stay under ~100 kB: WASM32 linear memory grows but never shrinks. Per-field everything: `topic.Set(wholeStruct)` fans out one frame per field, and unchanged fields are never re-encoded: that change detection is what keeps a 1-byte toggle from rebroadcasting a multi-MB sibling.

### The JS⇄WASM bridge, zero-copy

- **Send**: `dispatchDirect` writes the frame pointer into `__gothic_set[bootstrapScope()]`: JS reads the bytes **directly out of the instance's linear memory**. No `Uint8Array` per send, no value slot.
- **Receive**: `__getInto(fullKey, ptr, cap)` copies the pooled frame into the listener's **reused scratch buffer** in the receiving module's memory, never boxes the pool's array into a TinyGo slot. Return codes: `-1` no frame; `~n` scratch too small (grow to `^n`); `0` empty; `n>0` copied.
- **GC reality**: WASM32 linear memory never shrinks; TinyGo (0.42+, official) reclaims `js.Value` slots via finalizers + idle-point pressure. There is no manual GC shim. `js.Func`s appended per-fire to the package `keep`/`retained*Fns` lists are permanent roots: build once, reuse, and one-shot dispatch funcs `Release()` themselves.

### The wire format (codec)

Every binary codec frame opens with **one `WireVersion` byte (`0x01`)**, then the fields positionally in declaration order: little-endian, no tags, no length prefix. A decoder built for one version rejects any other: bumping `WireVersion` is an intentional, irreversible wire break.

```
01           WireVersion
01 00 00 00  i32 1            (4 bytes LE)
02 00 00 00  string len 2     (U32 LE length prefix)
68 69        "hi"
```

`int`→i64, `uint`→u64, `int8/16`→i32 sign-extended; strings/bytes/slices/maps carry a `U32` length/count prefix; `time.Time` is UnixNano i64; pointers get a `U8` nil-tag; `gothic:"skip"` fields emit zero bytes (server-only). The codec is **generated** (`topic_gen.go`), both sides share it; unsupported types are a build-time codegen error, not a runtime one. Two transports coexist: per-field frames ride **raw** through linear memory (`view[0] == 0x01`); the whole-key string-typed path hex-encodes (`view[0] == 0x30`, the ASCII `'0'` of `"01…"`).

### Lifecycle: mount, scope, teardown

A component boots with `go.argv = ['gothic','GOTHIC_SCOPE=<id>']` and a random `data-gothic-scope` stamped on its wrapper. Callbacks dispatch through `window[name]` proxy → `__gothicFindScope` → `__gothic_registry[scope][name]`. When the scope's DOM is removed, the MutationObserver schedules `__gothicTeardown(id)`: `OnUnmount` cleanups → scoped listeners detach → JS refs drop → `__halt` → Go `main()` returns → the instance is collectible. Teardown on DOM removal is mandatory, not best-effort: a placement skipped here leaks the whole WASM instance. `Multiplexed` components share ONE instance across N placements, each with an isolated scope; it halts when the last placement unmounts.

Two diagnostics live here: a `_default` scope in debug output means the scope-ID injection was bypassed (an inline component or a custom `go.run`: remount through `StatefulComponentOf`), and a callback fired outside a DOM event carries no `window.event`, so the scope proxy falls back to the FIRST registered instance with that function name (do not share `CreateWasmFunc` names across placements).

### Debugging playbook

1. **Instrument with the dev MCP** (the `gothic-dev-mcp` skill): `logs` reads the dev bus: topic traffic, durable writes, control-plane events, act marks (this IS the two-tier bus, visible); `trace` covers the server side; `probe` reads the globals (`__gothicCoreReady`, `__gothicInstances`, `__gothic_registry[scope]`).
2. **Console fingerprints**:
   - `call to released function`: a `js.Func` was `Release()`d and JS invoked it after. Classic causes: promise handlers attached to DIFFERENT promises (`.then(f).catch(c)`; attach both on the SAME promise: `then(f, c)`), or a callback firing after teardown.
   - `Reflect.set called on non-object`: a pending-event ref died before the callback's epilogue wrote back. Classic historical cause: a server started OUTSIDE the CLI serving a stale/mismatched `wasm_exec` shim. Every server serves the single embedded shim today: if you see it, verify which shim your origin serves before blaming the engine.
   - `RuntimeError: unreachable`: a synchronous dispatch into an unwinding asyncify stack. Everything cross-actor must defer via microtask.
   - `403` from the origin on every mutating request (POST/PUT/PATCH), GET fine: the SigV4 body hash did not match the body actually sent (a custom `Fetch` body, a non-urlencoded content type, multipart). The signer is automatic on AWS: suspect the body shape, not the signer (multipart → `UNSIGNED-PAYLOAD`; URL-param requests → the empty-body hash).
3. **Split engine from app code**: reproduce with the smallest flow (one component, one topic field, one event); then flip the route's `WasmCompiler` to `routes.Golang` (full stdlib, different GC): if the symptom changes shape, the TinyGo toolchain is implicated; if identical, the shared protocol/JS layer is.
4. **Respect the blind zone**: `//go:build js && wasm` code is invisible to `go test`: the browser is the only verifier. Engine-suspect findings need a browser reproduction, not a unit test.
5. **Memory/perf suspects**: whole-struct `Set()` on hot paths (use per-field `Set`); payloads creeping past ~100 kB (WASM32 never gives memory back); fresh `js.Func` per event (permanent-root leak); a second actor-2-style hub or stale shim served by a hand-rolled server.

## What the agent CAN do

**Laws (Part I):**

- Rely on deterministic naming: the same module path + project name always derives the same suffix and resource names.
- Validate inputs against the exact regexes above before any name reaches AWS.
- Add NEW enum values by appending (documenting the ordinal), and version-gate any code that depends on the new value.
:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
- Author CSS modules (`src/css/**`) with `@gothicComponents.CSSModule(...)`, keep `@tailwind` in `app.css`, and treat `.gothicCli/css-warnings.json` / MCP `warnings` as required review items.
:::
- Treat the `require`-block versions as the authoritative library versions when checking capability or compatibility.

**Engine (Part II):**

- Read the bus live (`logs`), the server stages (`trace`) and the page globals (`probe`) to localize a defect to one actor or one wire leg.
- Fingerprint a crash class from the console message and check the known causes in the playbook before reporting.
- Build a minimal reproduction and, when the defect is real and in the engine, report it upstream with the fingerprint, the MCP evidence, the compiler/toolchain used and the smallest repro; or PR against `github.com/gothicframework/core` (`core/wasm/…`) / `htmx-go` respecting the laws in Part I.

## What the agent CANNOT do

**Laws (Part I):**

- Reorder or renumber an append-only enum (`StaticFilesMode`, `ConfigType`, `HttpMethod`): compiled projects carry the ordinals.
- Hand-edit generated files (`routes_gen.go`, `topic_gen.go`, `gothic_embed.go`, `.gothicCli/*`).
- Emit or keep the legacy v2 org import paths in v3 code: run
  `gothic migrate-v3` instead of hand-fixing them.
- Share an ECR repo across stages, or make `ResourceSuffix` non-deterministic.
:::gothic components@>=1.4.0-beta.1 middlewares@>=1.4.0-beta.1
- Hand-edit `css_modules_gen.go`, `public/css/**`, or `.gothicCli/css-*`; put `@tailwind` or `@import` (in `*.module.css`) inside a module; pass dynamic user input to `CSSModule`/`CSSClass`.
:::
- Ship hand-written glue `.js` files when the capability exists in the Go/WASM layer: check typed `Fetch`, `Decode`, topics and htmx first; a vendored third-party `<script>` is the last-resort escape hatch, not the default.
- Bypass the declared-stage check with a typo'd stage name: it is the guard against parallel stacks.

**Engine (Part II):**

- Decode, JSON-ify or "simplify" the data plane: the core stays opaque; the two-tier split is load-bearing (it exists to keep large payloads off TinyGo's no-shrink heap).
- Make any cross-actor dispatch synchronous, or reorder the online gate so the ack precedes the replay drain.
- Add a per-fire `js.Func` to the retained roots, or un-pool the zero-copy buffers (`dispatchHold`, per-listener scratch, pooled `Uint8Array`).
- Change a `gothic:*` event name or the wire layout without bumping `WireVersion`: the strings are duplicated byte-identically between the TinyGo runtime and the core's protocol package; both sides move together.
- Trust `recover()`/defer-guard patterns in TinyGo WASM: `recover()` is a no-op there; validate at the boundary, let JS-side `try/catch` cover calls into foreign code.

## Pitfalls

| Symptom | Actual cause | Where to look |
|---|---|---|
| State restored, then clobbered by a default | Online ack raced ahead of replays | Microtask ordering of ack vs replay |
| `RuntimeError: unreachable` on state change | Sync dispatch into an asyncify stack | The dispatch path that skipped the microtask defer |
| Memory grows with every toggle, never drops | Per-fire `js.Func` in retained roots, or a per-receive box | The `keep`/`retained*Fns` lists; `__getInto` usage |
| Bytes look wrong at frame start | Hex-transported frame read as raw (or vice versa) | `view[0]`: `0x01` = raw per-field; `0x30` = hex `"01…"` |
| Crash only on a hand-started server | Stale/mismatched served shim | Verify the served `wasm_exec` matches the embedded one |
| Feature works in `go test`, dies in browser | The `js && wasm` blind zone | Browser reproduction only |
