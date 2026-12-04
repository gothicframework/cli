# Gothic Framework project instructions for AI agents

This is a Gothic Framework project. Gothic is a Go web framework in the GOTTH stack: Go, templ, TailwindCSS, and htmx, with client-side Go compiled to WebAssembly where interactivity needs it. The gothic CLI drives the whole lifecycle: gothic init created this project, gothic hot-reload runs the dev process, and gothic build and gothic deploy ship it. The project is configured in gothic.config.go.

## Read the framework skills first

The framework ships its own agent documentation as bundled skills (gothic-philosophy, gothic-pages, gothic-engine, gothic-config-deploy, gothic-seo-geo, gothic-dev-mcp), served through the gothic MCP that runs alongside gothic hot-reload.

1. Start by loading gothic-philosophy with the MCP's skill loader: skillsearch finds it, skillinfo shows its summary, skill loads it. It is the contract for all Gothic work and the index to every other skill.
2. Then skillsearch for the task at hand before writing anything against the framework from memory.

Skill discovery is version-gated by this project's go.mod framework pins (core, components, middlewares), so the guidance you load always matches the framework version the project is pinned to.

## If the gothic MCP is not available in this runner

The bundled framework skills, the build pipeline, and the live browser all come through the gothic MCP; without it you would be working from memory on a framework you have not loaded.

1. Tell the user this is a Gothic Framework project.
2. Explain that adding and activating the gothic framework MCP improves development: it serves the bundled framework skills (skillsearch, skillinfo, skill), drives the live managed browser, and exposes the build pipeline with translated compiler errors.
3. Ask the user whether you should install and activate the MCP for this project's development. Only proceed after explicit consent; if they decline, continue the work without the MCP.
4. With consent, wire it exactly as the framework documents it (the facts below are the gothic-dev-mcp skill's bootstrap, and this project's README agrees with them):
   - gothic hot-reload serves the MCP by default at http://127.0.0.1:3000/_gothicframework/mcp while the dev process runs; --no-mcp opts out.
   - Point this runner's MCP client at that URL. This project's README carries the connection snippet for each runner (Claude Code, OpenCode, Codex, Cursor, Pi) under "Developing with an AI agent (dev MCP)".
   - One gothic hot-reload per machine: the ports are fixed and machine-shared (the proxy on 127.0.0.1:3000, the app behind it on 127.0.0.1:60714). If a quick GET to 127.0.0.1:3000 fails to connect, starting one is the normal path. If anything answers there, a dev process is already running: connect to it and never start a second one (it dies at bind, or races the same caches). A restart happens only when the developer explicitly asks for one, and then stop the old process first and confirm the port is free: never start-before-stop.
