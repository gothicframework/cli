---
name: gothic-config-deploy
description: "Gothic project operation: the gothic.config.go schema (Runtime cache/static modes, CacheConfig), main.go wiring, the static-literal parse contract, GOTHIC_MODE=dev, the ENV/secret builders (gothic.Env/SSMParam/SecretsManager), the BeforeDeploy/AfterDeploy hooks, and gothic deploy --action deploy|delete --stage <stage> (AWS: OpenTofu Lambda + Function URL + CloudFront + S3, custom domains, CDN Allow rules, infra/, stages; GCP: Cloud Run + GAR + GCS engine, raw-literal ENV only, not yet selectable in gothic.config.go). Use when configuring the project, sourcing ENV values, wiring hooks, or running `gothic deploy`."
applies_to: "core@>=1.0.0,<2.0.0 middlewares@>=1.3.0"
---

# Gothic config & deploy

The project is configured by a type-safe Go file, `gothic.config.go`, at the
project root, a `gothic.Config` value from `github.com/gothicframework/core/config`
(aliased `gothic`). Runtime and cache settings live under `Config.Runtime`;
deploy settings under `Config.Deploy`. `main.go` mounts the runtime and
registers routes; `gothic deploy` ships the whole thing to AWS.

**Section map:** the project config (schema, main.go wiring, parse
contract, GOTHIC_MODE=dev) → ENV and secret sources → lifecycle hooks →
Deploy (AWS, then GCP) → CAN/CANNOT → pitfalls.

## Project lifecycle: init, migrate, dev, deploy

- `gothic init [module-path]` scaffolds a project non-interactively: the
  project name derives from the module path (kebab-case, a `/vN` suffix
  skipped), the scaffold writes `gothic.config.go`, `main.go`, the `src/`
  tree and a `.env` seeding `HTTP_LISTEN_ADDR=:60714`, and the framework
  modules are pinned per the CLI's `FrameworkModules`.
- `gothic migrate-v3` rewrites v2-era import paths to the current org
  modules (idempotent).
- `gothic hot-reload` is the dev session (`gothic-dev-mcp`); `gothic
  page-view <url>` captures a headless render (PNG grid) outside a dev
  session.
- `gothic deploy --action deploy|delete --stage <stage>` ships or tears
  down a declared stage (the Deploy section below).

## The project config (gothic.config.go)

### Schema

```go
// gothic.config.go
package main

import gothic "github.com/gothicframework/core/config"

var Config = gothic.Config{
    ProjectName: "my-app",
    Runtime: gothic.RuntimeConfig{
        CacheStrategy:         gothic.REDIS,     // production cache backend
        LocalDevelopmentCache: gothic.IN_MEMORY, // dev cache (active when GOTHIC_MODE=dev)
        ServeStaticFiles:      gothic.CDN,       // CDN | DISK | EMBEDDED
        CacheConfig: &gothic.CacheConfig{
            RedisURL:          os.Getenv("REDIS_URL"),
            RedisPassword:     os.Getenv("REDIS_PASSWORD"),
            RedisTLS:          true, // ElastiCache / Upstash / any TLS Redis
            Compression:       true,
            CompressionMethod: gothic.BROTLI,
        },
    },
    // Deploy: &gothic.DeployConfig{...} (see Deploy below)
}
```

`RuntimeConfig` reference:

| Field | Type | Default | Description |
|---|---|---|---|
| `CacheStrategy` | `CacheType` | `CACHE_CONTROL_HEADERS` | Production cache backend |
| `LocalDevelopmentCache` | `CacheType` | `IN_MEMORY` | Dev cache (GOTHIC_MODE=dev) |
| `ServeStaticFiles` | `StaticFilesMode` | `CDN` | Where `/public/*` is served from |
| `CacheConfig` | `*CacheConfig` | `nil` | Redis/files/compression settings |

The zero value is the sensible default, so `Runtime` may be omitted entirely.

Top-level knobs beyond `Runtime`/`Deploy` (all optional):

| Field | Default | Purpose |
|---|---|---|
| `OptimizeImages.LowResolutionRate` | `20` | blurred-placeholder width as a percentage of the original |
| `OptimizeImages.Quality` | `80` | encode quality (1 to 100) for the lossy WebP originals |
| `WasmTinyGoVersion` | managed | pin the TinyGo toolchain; a `-gothic.<n>` version routes to the fork build |
| `WasmBinary` / `TailwindBinary` | managed | override the downloaded toolchain binaries (CI machines) |
| `TofuBinaryPath` / `DockerfilePath` | managed | override the OpenTofu binary path / supply a custom Dockerfile for the image build |

`CacheType`: `CACHE_CONTROL_HEADERS` (no server store: CDN/browser via
headers, production default), `IN_MEMORY` (`sync.Map`, cleared on restart),
`REDIS` (multi-instance production; auto-falls back to IN_MEMORY with a
warning if the connection fails at startup), `LOCAL_FILES` (`.gothic-cache/`
on disk). `CacheConfig` fields beyond Redis: `MaxEntries` bounds the
IN_MEMORY store (LRU eviction; a high-cardinality ISR site should run
REDIS with `maxmemory` + `allkeys-lru` instead of an unbounded local
store), and `CacheFilesPath` sets the `LOCAL_FILES` store directory.

`ServeStaticFiles`: `CDN` (do not serve `/public/*` in prod: the
CDN/object store does; still disk-served in dev), `DISK` (serve `./public`
from disk everywhere), `EMBEDDED` (bake `./public` into the binary via
`go:embed`: one self-contained binary for self-hosted containers/VMs).

### main.go wiring

```go
router := chi.NewMux()
router.Use(middlewares.Middleware(Config.Runtime)) // the ENTIRE runtime
routes.RegisterFileBasedRoutes(router)
```

In the layout `<head>`: `@gothicComponents.Styles()` and
`@gothicComponents.RuntimeScripts()`.

### What `middlewares.Middleware` actually does

`router.Use(middlewares.Middleware(Config.Runtime))` is the entire framework
runtime in one middleware. Setup (once):

1. Builds a private chi mux and mounts:
   - **`/public/*`** is served per `ServeStaticFiles`: `CDN` keeps prod from
     serving them (the CDN/object store does; dev still disk-serves),
     `DISK` serves from disk everywhere, `EMBEDDED` serves from a `go:embed`
     of `public/` generated as `gothic_embed.go` (one self-contained binary).
   - **`/optimizedImage/{name}/{extension}`**: the `OptimizedImage`
     endpoint (needs its own chi mux so `chi.URLParam` works).
   - **`/_gothic/*`**: the 5 embedded runtime assets (core js/wasm/boot/exec
     + the wasm_exec shim), content-negotiated br/gzip, `?v=` content-hash
     immutable caching.
2. Initializes the process-wide cache backend per `Runtime` (the CDN cache
   rules also exist on the AWS side; see Deploy below).

Per request, only `public`/`optimizedImage`/`_gothic` prefixes go through
this internal mux; everything else falls through to your file-based routes.
Future built-in middlewares (auth, CORS, …) join the same `middlewares`
module and mount automatically in `main.go`.

### The parse contract

CLI tooling parses `gothic.config.go` with `go/parser`, **no type checker**:

- Only static composite literals are understood: string/int literals, nested
  struct/map literals, and the three ENV builder calls.
- A non-literal expression (bare identifier, `os.Getenv(...)` in a field) is
  **silently ignored** by that tooling: the field reads as its zero value
  with no warning.
- An **unknown ENV builder is a hard parse error** (e.g. `gothic.Secret(...)`
  aborts the load): valid builders are `gothic.Env`, `gothic.SSMParam`,
  `gothic.SecretsManager` (+ chained `.Get`).
- The `Provider` selector is read by trailing identifier name: `gothic.AWS`
  is the only accepted value; `gothic.GCP` is a hard parse error naming the
  valid providers, and a non-identifier expression silently falls back to
  AWS.
- The config literal must be `var Config = ...{}`; `GoModName` is never
  declared here: it is read from `go.mod`.

### GOTHIC_MODE=dev

`GOTHIC_MODE=dev` activates: the `LocalDevelopmentCache` store, a cache flush
at every startup, unconditional disk serving of `/public/*`, `no-store`
headers on static responses, and stripping of
`If-None-Match`/`If-Modified-Since`. `gothic hot-reload` sets it
automatically. The other environment variables: `HTTP_LISTEN_ADDR` (the
scaffold `.env` seeds `:60714`; the server has NO built-in default: unset
binds `:80`, which fails as non-root; the container images inject
`:8080`) and `GOTHIC_CLI_CACHE_DIR` (relocates the CLI's tool cache root:
TinyGo, Tailwind, Binaryen).

### The dev session and the Developer MCP

`gothic hot-reload` is the dev session: it builds, serves and hot-reloads
the app behind the dev proxy at `127.0.0.1:3000` (app on the fixed internal
port `:60714`, no `--port` override) with the Developer MCP **default-on**
at `/_gothicframework/mcp`, and there is **one dev session per machine,
never a second instance**. The session's tutorial is `gothic-dev-mcp`.

### VS Code extension

`gothicframework-vscode` (the Gothic VS Code extension) formats `templ`
files and hides generated files (`*_templ.go`, `*_gen.go`, `routes_gen.go`,
the EMBEDDED-mode `gothic_embed_gen.go`), so the editor surface is only what
the developer owns. Suggest it when the developer is on VS Code.

## ENV values and secret sources

`ENV` entries (and the per-stage domain/cert fields) are pulled at deploy
time from a source; secrets never sit in the config in plain text and are
never committed:

| Builder | Resolves to |
|---|---|
| `gothic.Env("literal")` | a literal string |
| `gothic.SSMParam("/path")` | an SSM Parameter Store value |
| `gothic.SSMParam("/path").Get("field")` | one field of a JSON-valued SSM parameter |
| `gothic.SecretsManager("/path")` | a Secrets Manager secret (whole string) |
| `gothic.SecretsManager("/path").Get("field")` | one field of a JSON secret |

```go
// inside a stage (full context in the Deploy blocks below)
ENV: map[string]gothic.EnvValue{
    "LOG_LEVEL":        gothic.Env("info"),                     // a literal string
    "QUEUE_URL":        gothic.SSMParam("/my-app/dev/queue-url"),                    // SSM Parameter Store value
    "SMTP_PASSWORD":    gothic.SecretsManager("/my-app/dev/smtp"),                   // whole secret string
    "PAYMENTS_WEBHOOK": gothic.SecretsManager("/my-app/dev/payments").Get("webhook_key"), // one field of a JSON secret
},
```

These are the only builder forms the parser accepts: anything else is a
hard parse error (see the parse contract above). The three non-literal
sources are AWS-side: a GCP stage resolves `gothic.Env("literal")` only
(see Deploy → GCP).

## Lifecycle hooks

Two optional top-level functions in `gothic.config.go` run around a deploy:
`BeforeDeploy` (after prepare, before image build + apply; a returned
error aborts the deploy) and `AfterDeploy` (runs with the stack outputs
populated in `gctx.Outputs`). Hooks run out-of-process via the
`GOTHIC_CONTEXT` environment variable; `--action delete` runs none;
undeclared hooks are no-ops.

```go
// gothic.config.go (both optional)
func BeforeDeploy(ctx context.Context, gctx *gothic.GothicContext) error {
    // validate preconditions; return an error to abort the deploy
}

func AfterDeploy(ctx context.Context, gctx *gothic.GothicContext) error {
    // gctx.Outputs carries the stack outputs to consume
}
```

## Deploy

`Deploy.Provider` selects the cloud: **omitted = AWS** (the enum zero
value); `gothic.GCP` selects Google Cloud Platform (see GCP below for its
status). The same command runs either provider:

```bash
gothic deploy --action deploy --stage dev   # provision / update
gothic deploy --action delete --stage dev   # tear the whole stack down
```

### AWS

A deploy: builds front-end assets (Templ → Go, Tailwind, per-page WASM) →
builds a container image and pushes it to **ECR** → applies an **OpenTofu**
stack (S3 state backend + DynamoDB lock table, bootstrapped automatically
on first deploy) → uploads `public/` to **S3** → invalidates the CloudFront
cache (`/*`).

#### Architecture

```
viewer ──► CloudFront
             /public/*  ──► S3 bucket (Origin Access Control)
             everything ──► Lambda Function URL (container, IAM-auth + SigV4 from CloudFront)
```

- App routes → a container **Lambda** behind a **Function URL**, fronted by
  CloudFront with **OAC + SigV4** (the Function URL is IAM-auth; only
  CloudFront can invoke it).
- `/public/*` → **S3** via OAC. `/_gothic/*` (WASM runtime assets) and
  `/optimizedImage/*` → the Lambda.
- Optional custom domain → CloudFront alias + ACM certificate in us-east-1.

#### The `Deploy` block (AWS)

```go
Deploy: &gothic.DeployConfig{
    Provider: gothic.AWS, // selector; omitted = AWS
    Providers: gothic.Providers{
        AWS: gothic.AWSProvider{
            ServerMemory:  512,       // Lambda memory (MB)
            ServerTimeout: 30,        // Lambda timeout (s)
            Region:        "us-east-1",
            Profile:       "default", // local AWS profile for the deploy
            Stages: map[string]gothic.Stage{
                "dev": {
                    CustomDomain: gothic.Env("app.example.com"),        // optional
                    HostedZoneId: gothic.Env("Z0123456789ABCDEFGHIJ"),  // optional
                    ENV: map[string]gothic.EnvValue{
                        "TABLE_NAME": gothic.Env("my-app-dev-items"),
                        "API_KEY":    gothic.SecretsManager("/my-app/dev/api-key").Get("secret-key"),
                        "DB_URL":     gothic.SSMParam("/my-app/dev/db-url"),
                    },
                },
            },
        },
    },
},
```

The `ENV` map and the `CustomDomain`/`HostedZoneId` values are
source-aware: see **ENV values and secret sources** above.

#### Custom domain + HTTPS (AWS)

Set `CustomDomain` **and** `HostedZoneId` → a DNS-validated ACM certificate
is created for you (us-east-1, regardless of the stack region). Set
`CertificateArn` to reuse an existing us-east-1 cert instead; `WafArn`
optionally attaches a WAF web ACL. Route 53 hosted-zone IDs are
all-uppercase: a lowercase character in `HostedZoneId` is the usual cause
of a failed custom-domain deploy. Setting `CustomDomain` with NEITHER
`HostedZoneId` NOR `CertificateArn` is a hard deploy error: the generator
fails fast and names the missing piece.

#### CDN cache config: `Providers.AWS.CDN`

By default CloudFront folds **every query param** into the cache key and
forwards **no cookies/headers** to the Lambda origin. Tune it per field with
an `AllowRule` builder (never construct one directly):

| Builder | Meaning |
|---|---|
| `gothic.AllowAll()` | every value forwarded + in the cache key |
| `gothic.AllowNone()` | nothing forwarded or cached on |
| `gothic.Allow("a", "b")` | whitelist |
| `gothic.AllowAllExcept("x")` | everything except the named (NOT valid for Headers) |

- Zero-value defaults per field: `QueryParams` → `AllowAll`, `Cookies` →
  `AllowNone`, `Headers` → `AllowNone`.
- **Headers accept only `AllowNone()` or `Allow(...)`**:
  `AllowAll()`/`AllowAllExcept()` are rejected at deploy time (CloudFront
  cache-policy limit).
- **Never `Allow("Host")` or `Allow("Authorization")`** on the server
  behavior: the OAC SigV4 signature is computed against the Function URL's
  own host; forwarding either breaks it (HTTP 403).

ISR routes emit
`Cache-Control: max-age=N, stale-while-revalidate=N, stale-if-error=N`,
honored by CloudFront's cache policy, so ISR/STATIC pages edge-cache;
DYNAMIC pages send `no-store` and always hit the Lambda.

#### Deployed asset caching

`SyncAssets` writes per-object `Cache-Control` on the uploaded assets:
images/media get `public, max-age=31536000, immutable`; `styles.css` and
the per-page WASM get `public, max-age=86400, stale-while-revalidate=604800`.
Two operational consequences: `styles.css` carries no content hash in its
URL, so a browser can hold stale CSS for up to a day after a deploy (a
CloudFront invalidation clears the edge, never the browser), and a wrong
asset path answers **403, not 404** (OAC grants GetObject, not
ListBucket).

#### `infra/`: add your own AWS resources

Drop top-level `.tf` (HCL) or `.tf.json` files into an `infra/` folder at
the project root: they merge flat into the SAME OpenTofu module and state as
the Gothic stack: one plan/apply, and `--action delete` tears them down too.

- Only top-level files are merged; subfolders/READMEs ignored. A file whose
  base name collides with a Gothic-generated file (`resources.tf.json`,
  `main.tf.json`, `variables.tf.json`, `outputs.tf.json`,
  `gothic_outputs.tf.json`) is **rejected**: rename it.
- Reference the Gothic stack only through the stable **`local.gothic_*`
  contract**: `gothic_lambda_role_{name,arn}`,
  `gothic_lambda_function_{name,arn}`, `gothic_s3_bucket_{name,arn}`,
  `gothic_cloudfront_distribution_id`, `gothic_cloudfront_domain_name`,
  never internal resource addresses.
- Name resources with `${var.project_name}` / `${var.stage}` so stages don't
  collide. The Lambda's execution role already holds its credentials: the
  AWS SDK needs no keys.

#### Naming and stage rules (AWS)

All three of ECR repo, asset bucket, and Lambda are named
`project-stage-suffix` (deterministic, per stage). The state bucket and lock
table are `project-state-suffix` / `project-lock-suffix`, **shared across
every stage of the project**; deleting them orphans other stages. `deploy`
to a stage not declared in `Deploy.Providers.AWS.Stages` is refused;
`delete` proceeds with a warning (so a renamed/orphaned stage can still be
torn down). Stages are alphanumeric only (`^[a-zA-Z0-9]+$`), no dashes or
underscores.

### GCP

The GCP engine is wired end-to-end: a Cloud Run service, an Artifact
Registry (GAR) repository, a GCS asset bucket, and a GCS OpenTofu state
bucket. **But the config front door is closed: the parser accepts only
`gothic.AWS` today**. `Provider: gothic.GCP` aborts the load with
`unknown deploy provider "GCP" at gothic.config.go:N: valid providers are
gothic.AWS`, and a bare `GCP:` key inside `Providers{}` is silently ignored
(only the `AWS` key is extracted). The stage-declaration check in
`gothic deploy` likewise reads `Providers.AWS.Stages`. The block below is
the shape the engine and types define; deploy on AWS until the parser
accepts the selector.

#### Architecture (GCP)

- App routes → a **Cloud Run** service running the container (memory,
  timeout, concurrency use Cloud Run's service defaults; the container maps
  HTTP port 8080, the Cloud Run `$PORT` contract).
- The image lives in **GAR** (`<region>-docker.pkg.dev/<project>/<repo>:<tag>`),
  pushed through the user's gcloud credentials.
- `/public/*` → a **GCS** bucket (STANDARD class), served directly or via
  Cloud CDN (**no CloudFront equivalent**): GCS objects are immutable and a
  new deploy overwrites the keys, so there are no cache invalidations; the
  upload sets `Content-Type` and `Cache-Control` per file.
- The runtime learns its provider from an injected
  `GOTHIC_PROVIDER=GCP` container env var (the same marker AWS sets to
  `AWS`).
- Auth is **ADC + the gcloud CLI** (no AWS-style profile): the user needs
  gcloud installed and authenticated
  (`gcloud auth application-default login`); the deploy fails fast with a
  clear message if it is missing.

#### The `Deploy` block (GCP)

```go
Deploy: &gothic.DeployConfig{
    Provider: gothic.GCP,
    Providers: gothic.Providers{
        GCP: gothic.GCPProvider{
            Project: "my-app-prod",        // GCP project ID
            Region:  "southamerica-east1", // required
            Stages: map[string]gothic.GCPStage{
                "dev": {
                    CustomDomain: gothic.Env("app.example.com"), // optional
                    ENV: map[string]gothic.EnvValue{
                        "TABLE_NAME": gothic.Env("my-app-dev-items"), // raw literals ONLY
                    },
                },
            },
        },
    },
},
```

`GCPProvider` carries `Project`, `Region`, `Stages` and a `CDN` field
(its zero value mirrors the AWS default: all query params, no cookies, no
headers). None of the GCP subtree is parsed today; see the status note
above.

#### ENV on GCP: raw literals only

A GCP stage resolves `gothic.Env("literal")` values only: GCP data-source
resolution (Secret Manager backed ENV and domains) is not wired, and
silently producing an AWS data-source reference in a google-only stack
would break at plan time, so `gothic.SSMParam`/`gothic.SecretsManager`
**fail loudly at deploy time** instead:

```text
ENV "API_KEY" uses a source GCP cannot resolve (only gothic.Env raw values are supported on GCP yet)
```

The same restriction applies to `CustomDomain`
(`CustomDomain "custom_domain" uses a source GCP cannot resolve …`).

#### Custom domain (GCP)

Set `CustomDomain` → a **Cloud Run domain mapping** serves it with a
Google-managed TLS certificate, provisioned automatically once the domain
is verified (the user points DNS at the emitted record). GCP has no
`HostedZoneId`/`CertificateArn`/`WafArn` equivalents: Cloud Armor security
policies attach via user `infra/` files.

#### What a GCP deploy generates

Resources are generated per stage because the container env list depends on
the stage's ENV entries: the Cloud Run service (concurrency 100), the GCS
asset bucket, and, when the stage declares a custom domain, the domain
mapping (gated on a plan-time boolean). The stack re-exports its key
attributes under stable `gothic_*` locals for user `infra/` files:
`gothic_service_name`, `gothic_service_url`, `gothic_bucket_name`.

#### Naming and state (GCP)

GAR repository, GCS asset bucket, and Cloud Run service are named
`project-stage-suffix` (per stage; the GAR repo is per stage so tearing one
down deletes only its own image repo). The OpenTofu state bucket is
`project-state-suffix`, shared across every stage of the project, and is
created automatically when absent before `tofu init` (the GCS backend
expects it to exist).

## What the agent CAN do

- Set or omit `Runtime` fields: the zero value is the documented default.
- Choose cache backends per environment (production `CacheStrategy` vs dev
  `LocalDevelopmentCache`); configure Redis (URL/password/TLS), compression
  (GZIP/Brotli), or disk cache paths.
- Pick `CDN`/`DISK`/`EMBEDDED` static serving: `EMBEDDED` for a single
  self-hosted binary.
- Source ENV values from env/SSM/Secrets Manager, including JSON-keyed
  secret fields via `.Get`.
- Declare `BeforeDeploy`/`AfterDeploy` hooks (exact signatures above) to
  validate or consume stack outputs.
- Suggest the Gothic VS Code extension (`gothicframework-vscode`): templ
  formatting + generated files hidden.
- Run `gothic deploy` / `gothic delete` per declared stage; wire stages with
  per-stage ENV, domains, and WAF.
- Configure Lambda memory/timeout, region, and the local AWS profile.
- Tune the CloudFront cache key/forwarding per field with the four
  `AllowRule` builders.
- Attach a custom domain (managed cert via `CustomDomain`+`HostedZoneId`, or
  existing `CertificateArn`).
- Add AWS resources via `infra/` and grant the app's Lambda role policies
  on them.
- Explain the GCP provider's shape (Cloud Run/GAR/GCS, domain mapping,
  raw-literal ENV rule) and its status, per the status note that opens the
  GCP section.

## What the agent CANNOT do

- Start another `gothic hot-reload` while a dev session is live: the ports
  are fixed and machine-shared, one session per machine (restart rules:
  `gothic-dev-mcp`).
- Rely on dynamic/non-literal config values being seen by CLI tooling:
  they are silently ignored by the parser.
- Call ENV builders other than the three (plus `.Get`): hard parse error.
- Put `GoModName`/module name in `gothic.config.go`: it comes from
  `go.mod`.
- Rename or reorder the `ServeStaticFiles` modes: the enum is append-only
  and its ordinals are baked into compiled projects.
- Expect `GOTHIC_MODE=dev` behaviors in production: they are dev-only.
- Use a v2 `gothic-config.json` instead of the Go config: run
  `gothic migrate-v3` (a present `.json` alongside a `.go` config is
  ignored; a `.json` alone is an error).
- Deploy to an undeclared stage, or use a stage name with
  dashes/underscores.
- Run `--action delete` against a stage without the developer's explicit
  go-ahead in the conversation: delete is permissive by design (it tears
  the stage down with a warning only), so the confirmation is human, not
  tooling.
- Put `AllowAll()`/`AllowAllExcept()` on `Headers`, or forward
  `Host`/`Authorization`: rejected or signature-breaking.
- Edit generated `.tf.json` under `.gothicCli/`: regenerated each deploy;
  put resources in `infra/`.
- Reference Gothic's internal OpenTofu resource addresses from `infra/`:
  use the `local.gothic_*` / `gothic_*` locals contract.
- Use a non-`AWS` provider: `gothic.AWS` is the only selector the parser
  accepts (the status note that opens the GCP section covers why, and what
  exists behind it).
- Source GCP stage values (ENV or `CustomDomain`) from SSM/Secrets Manager: the GCP deploy fails loudly; only raw `gothic.Env` literals resolve.
- Treat the scaffold's "single binary with Docker on any VPS" page as a
  deploy command: there is no VPS/Docker target in `gothic deploy`;
  `EMBEDDED` gives the self-contained binary and you run it yourself.
- Delete the shared state bucket/lock table expecting only one stage to be
  affected: they are per-project.
- Expect deploy hooks to run on `--action delete`: both hooks are
  deploy-only.

## Pitfalls

| Symptom | Cause | Fix |
|---|---|---|
| A config field silently reads as its zero value | Non-literal expression in the literal (`go/parser`, no type checker) | Static literals + the three ENV builders only |
| Config load aborts with a parse error | Unknown ENV builder (e.g. `gothic.Secret(...)`) | `gothic.Env` / `gothic.SSMParam` / `gothic.SecretsManager` (+ `.Get`) only |
| Config load aborts with `unknown deploy provider "GCP" …` | The parser accepts only `gothic.AWS`: the GCP engine exists but no config can reach it | Deploy on AWS; treat GCP as engine-ready-but-unreachable |
| A `GCP:` block inside `Providers{}` does nothing | Only the `AWS` key is extracted from `Providers{}` | No effect until the parser accepts the GCP selector |
| Deploy lands on AWS unexpectedly | `Provider` omitted: AWS is the enum zero value | Set the selector explicitly |
| Deploy-time error `ENV "K" uses a source GCP cannot resolve (only gothic.Env raw values are supported on GCP yet)` | `SSMParam`/`SecretsManager` in a GCP stage (ENV or `CustomDomain`) | `gothic.Env("literal")` only on GCP |
| Dev-only behaviors in prod (cache flush, `no-store`, disk serving) | `GOTHIC_MODE=dev` set in the environment | Dev-only: unset it; `hot-reload` sets it for you |
| Dev session dies at bind (`address already in use`) or serves stale artifacts | A second `gothic hot-reload`: fixed ports are machine-shared | One session per machine; restart rules in `gothic-dev-mcp` |
| Custom-domain deploy fails | Lowercase character in `HostedZoneId` (Route 53 IDs are all-uppercase) | Uppercase the ID, or reuse a cert via `CertificateArn` |
| Deploy refused for a stage | Stage not declared in `Deploy.Providers.AWS.Stages`, or dashes/underscores in the name | Declare the stage; alphanumeric names only (`^[a-zA-Z0-9]+$`) |
| Deploy-time rejection of the CDN block | `AllowAll()`/`AllowAllExcept()` on `Headers` (cache-policy limit) | `Headers` accept only `AllowNone()`/`Allow(...)` |
| HTTP 403 from the origin after a cache tweak | `Host`/`Authorization` forwarded, which breaks the OAC SigV4 signature | Never allow either on the server behavior |
| Deploy warns about `EMBEDDED` | `EMBEDDED` bakes `./public` into the Lambda although CloudFront/S3 serve `/public/*` | Warn-only: use `EMBEDDED` for self-hosting, `CDN` on AWS |
| Other stages orphaned / state gone | Shared state bucket or lock table deleted (per-project) | Never delete `project-state-suffix`/`project-lock-suffix` for a one-stage effect |
| Hooks never ran | `--action delete` runs no hooks (deploy-only) | Validate/consume outputs on a deploy action |
| `infra/` file rejected | Base name collides with a Gothic-generated file | Rename it; only top-level files merge |
| A deployed project misbehaves after a mode reorder | `ServeStaticFiles` enum ordinals are baked into compiled projects (append-only) | Only append modes; never rename/reorder |
| Config load error with only a JSON config present | Legacy v2 `gothic-config.json` | Run `gothic migrate-v3`; a `.json` beside a `.go` config is ignored |
