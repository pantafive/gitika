# Agent and contributor guide

Gitika is a cross-platform tray app for GitHub and GitLab notifications with rich filtering. Go + Wails v3 backend, Svelte 5 + TypeScript frontend, UI follows the Apple Human Interface Guidelines.

## Systems

macOS; Windows 11, Ubuntu 24.04, Debian 13 and current Fedora on x64. Screenshot renders cover macOS.

## Public by default

The repository is open source. Nothing personal or internal goes into code, commits, issues, PRs or screenshots: no real names, emails, company names, hostnames, tokens or internal discussions. Commits use a GitHub `noreply` address. Demo and test data are fictional (`octo-org/rocket`, `jane-doe`).

Everything written to the repository is in English.

## Design

Frontend tokens and control usage are defined in `frontend/DESIGN.md`; reuse the components in `frontend/src/ui/` before adding a control.

Domain-driven and object-oriented, minimally: behaviour lives on the types that own the data, each subdomain is its own package with its own language, and adapters and the desktop shell only translate and wire. A pattern earns its place by removing a real problem, never for its own sake. When a concept grows its own rules and vocabulary, give it its own package right away rather than letting it spread through another.

## Rules of the code

- Domain packages import no framework, forge client or I/O; adapters translate a forge into the domain, `main.go` wires them.
- Gitika works for everyone, whatever terminal, editor or app runs their agents, and asks no extra program or setting of them: a solution that holds everywhere comes first. Where none is possible, the workaround for one such app lives in a package of its own that `main.go` registers, and the other packages speak only of a session's host.
- The frontend talks to Go only through `frontend/src/lib/api.ts`; its demo engine must render every state for browser development and screenshots. The demo content lives outside the repository, in the module `GITIKA_DEMO_CONTENT` names and the states list `GITIKA_DEMO_STATES` names; without them the minimal built-in content renders.

## Text

Words a person reads go through a catalog: `t()` with `frontend/src/lib/locales/en.ts` in the UI, `i18n/` in Go. Rule names, the rules file schema, MCP tool text and forge errors stay as they are.

## Tooling

- Tool versions are pinned in `mise.toml`; tasks live in `Taskfile.yml` (`wails3 task <name>`).
- `.pre-commit-config.yaml` is the whole lint setup: golangci-lint, Biome, svelte-check, gitleaks.
- CI (`.github/workflows/ci.yml`) runs golangci-lint, Biome, svelte-check and the Go and frontend tests on macOS, and the Go tests on Windows and Linux, for pushes to `main` and pull requests. `e2e.yml` installs, uses, updates and removes the packages on real desktops: run it before a release. gitleaks runs only in the pre-commit hook, so install it before the first commit.
- Commit messages: single line, imperative, lowercase; PR titles follow Conventional Commits.
- `wails3 task render` renders every demo state in WKWebView and Chromium into `screenshots/<engine>/` (git-ignored), or `RENDER_DIR/<engine>/`. Check both before shipping UI changes.
