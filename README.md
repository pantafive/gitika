# Gitika
[![Indexed on TensorBlock MCP Index](https://mcp-index.tensorblock.co/v1/servers/github-pantafive-gitika-caa7b604/badge.svg)](https://www.tensorblock.co/mcp/servers/github-pantafive-gitika-caa7b604)


A tray app that turns GitHub and GitLab notifications into a short list of things that need you. Banners follow that list: something entering it notifies once, and leaving it is quiet. Rules hide CI chatter and bot noise in the event stream; "your turn" cards show the pull requests where someone is waiting for your answer. Several accounts at once, including GitHub Enterprise and self-hosted GitLab.

Status: early. More at [gitika.app](https://gitika.app).

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/needs-you-agents-dark.webp">
    <img src="docs/screenshots/needs-you-agents-light.webp" width="270" alt="Needs you: three cards in Your turn, two under Agents are on it">
  </picture>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/events-cleared-dark.webp">
    <img src="docs/screenshots/events-cleared-light.webp" width="270" alt="Events: the stream of notifications with search and filter chips">
  </picture>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/rules-dark.webp">
    <img src="docs/screenshots/rules-light.webp" width="270" alt="Rules: ordered rules with their outcome for people and agents">
  </picture>
</p>

## Installation

- **macOS 13.3 or later**: `brew install --cask pantafive/tap/gitika`, or open [Gitika.dmg](https://github.com/pantafive/gitika/releases/latest/download/Gitika.dmg).
- **Windows 11**: open [Gitika-Setup.exe](https://github.com/pantafive/gitika/releases/latest/download/Gitika-Setup.exe). It installs for your account and needs no administrator rights. The file has no Windows certificate yet, so Windows shows "Windows protected your PC": press **More info**, then **Run anyway**. Where Smart App Control is on, Windows does not run it. Windows may keep the tray icon behind the arrow next to the clock; drag it out to see the count.
- **Ubuntu 24.04 or later, Debian 13 or later**: download the `.deb` file from the [latest release](https://github.com/pantafive/gitika/releases/latest) and run `sudo apt install ./gitika_*_amd64.deb` in its folder.
- **Fedora, current version**: download the `.rpm` file from the [latest release](https://github.com/pantafive/gitika/releases/latest) and run `sudo dnf install ./gitika-*.x86_64.rpm` in its folder.

Requirements and limits:

- Windows and Linux need an x64 processor.
- On Linux, tokens need a password store, GNOME Keyring or KWallet. While it is locked, Needs you has a line with **Unlock**.
- GNOME shows tray icons only with the AppIndicator extension, which Ubuntu turns on. On a desktop without tray icons Gitika opens its window at the start; open Gitika again to bring the window back.
- On Linux under X11, with the panel on a second screen or at 200 % scale, the window may open away from the bell.
- On Windows, Gitika does not start an idle Orca chat again.
- The `glab` package of Ubuntu 24.04 is too old to find the merge request of the current branch; install a newer one from GitLab.

## Features

The window has four tabs: **Needs you**, **Events**, **Rules** and **Settings**.

- GitHub notifications and GitLab to-dos from every account in one **Events** stream, newest first, with the forge's archive below; search and filter chips narrow it as you type.
- Ordered rules, first match wins. A rule matches on `account`, `repository`, `subject` (pull request, issue, CI, release), `reason`, `event`, `actor`, `author`, `bot`, and regular expressions on the `title` and the `comment`; `kind` names the exact event on a pull request or issue an agent watches, such as `check_failed`. For people it decides **Notify** (`show`), **Events only** (`show_quietly`) or **Hidden** (`hide`), and whether to mark the notification read on the forge; for agents, whether they receive the event or skip it.
- One-click rules from any event, such as muting its author or hiding CI in its repository.
- **Needs you**: what is your turn now (a review request, changes requested, failed CI, a merge conflict, an unanswered remark), with approve and resolve on the card; what coding agents are already working on; and what waits on others. Problems you can fix, such as an account that needs a sign-in or an agent session that stopped receiving events, come first; a network failure shows one quiet line only after 15 minutes without an update. The tray count is your-turn cards, accounts that need a sign-in and agent sessions that stopped receiving events.
- CI status on open pull requests, and CI notifications that open the failed run itself.
- Nothing to mark read or done, and your forge inbox stays yours: Gitika notes in Events why a notification is outdated and writes to GitHub or GitLab only when you act or a rule you set marks read. Approving a pull request also marks its notifications done.
- Coding agents can watch the pull request and issues they work on, and manage the rules on request.
- Sign in through the browser, reuse the GitHub CLI's login, or paste a token. Tokens live in the password store of the system.

## Rules

Rules live in `~/.config/gitika/rules.yaml` (`$XDG_CONFIG_HOME/gitika` when set) or `%APPDATA%\gitika\rules.yaml`, with a JSON schema beside it for editor completion. The Rules tab, agents and your editor all write the same file; comments and formatting survive edits from the app, and a file that does not parse is never overwritten.

```yaml
version: 2
rules:
  - name: Review requests notify
    enabled: true
    when:
      reason: [review_requested]
    then:
      people: {outcome: show, mark_read: false}
  - name: CI on feature branches
    enabled: true
    when:
      subject: [ci]
      title: "workflow run \\w+ for (feat|fix)[-/]"
    then:
      people: {outcome: hide, mark_read: true}
  - name: Agents skip passed checks
    enabled: true
    when:
      kind: [checks_passed]
    then:
      agents: skip
  - name: Quiet dependency bumps
    enabled: true
    when:
      actor: ["dependabot[bot]", "renovate[bot]"]
    then:
      people: {outcome: show_quietly, mark_read: false}
```

## Accounts

- github.com: sign in through the browser, or pick a login the GitHub CLI already has. The browser sign-in asks for the `notifications` and `repo` scopes. `repo` is read and write access to all your repositories, and GitHub has no smaller scope that lets an OAuth app read private pull requests.
- GitHub Enterprise: a classic personal access token with the `notifications` and `repo` scopes (fine-grained tokens cannot read notifications).
- GitLab: on gitlab.com sign in through the browser, which asks for the `api` scope, or use a personal access token; a self-managed server takes a token only. The token needs the `api` scope (`read_api` is enough to read, but not to mark a to-do done, approve a merge request or resolve a thread). GitLab support is experimental, needs GitLab 17.4 or later and is checked against GitLab CE 19.7. Gitika finds the conversations you take part in through your open merge requests and the mentions and comments of the last 90 days. GitLab has no read state, so `mark_read` in a rule changes nothing there, and failed CI opens the merge request's list of pipelines, not the failed run. Coding agents can watch GitLab merge requests and issues by URL and follow a repository, an author or an account; they find the current branch's merge request and the issues it closes through GitLab's own CLI, `glab`, signed in to the same server; in a repository with both GitHub and GitLab remotes, `sync_context` asks only `gh`.

Gitika reads the notifications once before it adds an account, so a token that cannot read them is refused. A server address must start with `https://`; plain `http://` works only for a server on this computer.

Organisations that restrict third-party OAuth apps hide their notifications from a browser sign-in until the organisation approves Gitika; Accounts in Settings links to the request page.

## Coding agents

For a task covering an author's repository work, `watch_author` discovers current and future observed open PRs, including drafts and reopened PRs. `pull_author_snapshot` returns factual head/base/review state with completeness and freshness; `cancel_author_watch` preserves independent manual watches. A delivery filter's `authors` selector on fixed URLs does not perform discovery. Revision/dismissal hints obey ordinary filters, while requested snapshots remain available. Gitika supplies state and events; the external agent owns its lifecycle and review decisions.

A session that answers for an account, such as an assistant that reads what people ask of its owner, calls `watch_addressed` with the account and, optionally, an organization: mentions of the account or its teams, review requests and assignments arrive as events even in threads nobody watches. Mentions come from the account's GitHub notifications or GitLab to-dos, and review requests and assignments from the lists behind Needs you; the app already polls both, so the subscription adds no requests and marks nothing read.

To stop Gitika for the current session, call MCP `set_filter` with `{"paused":true}`; `{"paused":false}` resumes it. Gitika remembers the choice across adapter and app restarts, preserves delivery filters, and discards pending events without replay. No project configuration is needed.

### Claude Code

Claude Code 2.1.81 or later is needed. Settings → **AI agents** → **Claude Code** → **Connect** registers Gitika's MCP server and three hooks in your Claude Code user settings: one on each prompt, one on each tool call and one when a turn ends. From then on a session can ask Gitika to watch its pull request (or run the `/mcp__gitika__watch` prompt, which finds the current branch's pull request and the issues it closes): new comments, reviews, failed checks, conflicts and merges wake an idle session at once, and an event that arrives while the agent works waits until its turn ends. A resumed session keeps its watches for 30 days and gets the comments, reviews, checks and merges it missed. [Orca](https://github.com/stablyai/orca) stops the process of an idle chat; Gitika asks Orca to start it again for news on anything its session watches or subscribes to, three chats in ten minutes at most, unless you closed the chat or its threads are all closed. In Visible mode the agent quotes each event before it replies; in Hidden mode the chat shows one Gitika line. The app must be running.

The same server lets Claude read notifications and edit the rules: it previews what a rule would match and which earlier rules take some of it, then changes the rules file as the Rules tab does. Events and notifications are other people's text; Gitika marks them as information, not instructions.

### Codex

Settings → **AI agents** → **Codex** → **Connect** registers the same MCP server through the Codex CLI and adds two hooks to `~/.codex/hooks.json` (or `$CODEX_HOME`): one on each prompt and one when a turn ends. Codex runs a hook only after you approve it with `/hooks`; until then Needs you shows a line asking for it. A session subscribes the same way as in Claude Code. While it is idle, Gitika starts its next turn with `codex queue`; an event that arrives while the agent works waits until its turn ends. The turn's message is one Gitika line that counts the events, because Codex takes that message as your own request; the text other people wrote reaches the model as hidden context marked as information. In Visible mode the agent is also asked to quote each event before it replies. The app must be running.

### Agents inside WSL

On Windows the same two rows also cover the Claude Code and Codex inside WSL: **Connect** and **Disconnect** act on Windows and on every distribution that runs at that moment, for its default user. Gitika never starts a distribution to look for agents, so open it first; Settings looks again each time you open it. For a stopped one the row goes by the last connection. A `CODEX_HOME` or `CLAUDE_CONFIG_DIR` set in the start files of your shell there is kept to, and **Disconnect** also cleans the folder one named before. The agents start the Windows program themselves and nothing listens on the network, so WSL has to be allowed to start Windows programs and to see the Windows drives, as it is unless `/etc/wsl.conf` turns that off.

## Updating

Shortly after it starts and then once a day, Gitika asks GitHub for the latest release of this repository, without your token. When there is a newer one, the menu of the tray icon (right-click it) and Settings → **General** → **Version** offer **Update to X.Y.Z**. Nothing is installed until you press it, unless you turn on **Update automatically** next to it. Gitika then downloads the version, checks its signature, replaces itself where it stands and starts again. Watches of agent sessions and events they have not received yet survive the restart. If the update fails, the installed version keeps working, and Settings says so with **Retry**; the bug button in the toolbar has the reason.

With **Update automatically** on, a new version installs by itself, with the same checks, once the window has been closed for a minute and no sign-in is running; Gitika comes back without opening its window. A download that fails on the way is tried again with the next daily check. A version that cannot be installed is shown like a failed press and is not tried again by itself.

A build from source offers no updates. Two installations update in their own way:

- **Homebrew** can update Gitika too: `brew upgrade --cask gitika`.
- **Ubuntu, Debian and Fedora**: Gitika opens the release page instead of installing. Install the new package with the same command as the first one; the running app starts again as the new version once its window is closed.

When an update changes the agent hooks, Settings → **AI agents** offers **Update**; Codex then asks you to approve its hooks again with `/hooks`.

## Uninstalling

First remove each account in Settings → **Accounts**, which deletes its token from the password store (service `gitika`). Then remove the app:

- **macOS**: press **Disconnect** for Claude Code and Codex in Settings → **AI agents**, which removes the MCP server and the hooks from their settings, then run `brew uninstall --cask gitika` or delete the app. If the app was deleted without disconnecting, its hooks do nothing.
- **Windows**: remove Gitika under **Installed apps** in the system settings. This disconnects Claude Code and Codex too, also inside WSL, where it starts a stopped distribution for a moment. In one that does not start, the hooks do nothing from then on, and the MCP server goes with `claude mcp remove gitika` or `codex mcp remove gitika`.
- **Ubuntu, Debian**: `sudo apt remove gitika`. This disconnects Claude Code and Codex too.
- **Fedora**: `sudo dnf remove gitika`. This disconnects Claude Code and Codex too.

Your rules, settings and event history stay; delete these folders if you do not plan to come back:

- **macOS**: `~/.config/gitika` and `~/Library/Application Support/gitika`.
- **Windows**: `%APPDATA%\gitika`.
- **Linux**: `~/.config/gitika`.

## Development

Gitika is developed on macOS; `build/release.sh` builds the packages for Windows and Linux on Ubuntu, in a clean checkout. The Xcode Command Line Tools are enough; Xcode 26 on macOS 26 adds the layered app icon, and without it the bundle uses `icons.icns`.

Tool versions are pinned in `mise.toml`; local development and CI run through `mise exec` so child processes use the same tools. Tasks live in `Taskfile.yml`.

Keep the Wails Go module, frontend runtime and CLI on the same version. TypeScript stays on 6.x until svelte-check supports 7.x.

```sh
mise install
mise exec -- wails3 generate bindings -clean=true -ts -i   # TypeScript bindings for the frontend (git-ignored)
mise exec -- wails3 dev                                  # run with hot reload
mise exec -- wails3 task package                         # build bin/Gitika.app
mise exec -- npm --prefix frontend run dev:demo           # the UI in a browser on the demo backend
mise exec -- wails3 task render                          # every demo state in WKWebView and Chromium
mise exec -- pre-commit install
```

Both renderers use the same built demo site. The repository ships only the demo engine and a minimal content: one account, four states. `GITIKA_DEMO_CONTENT` names a demo content module (a TypeScript module whose default export is a `DemoContent` from `frontend/src/lib/demo-content.ts`), `GITIKA_DEMO_STATES` its list of states to render, and `RENDER_DIR` where renders go instead of `screenshots/`.

See [AGENTS.md](AGENTS.md) for the conventions. Report a vulnerability as [SECURITY.md](SECURITY.md) describes.

## License

[MIT](LICENSE)
