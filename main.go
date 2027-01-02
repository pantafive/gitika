package main

import (
	"cmp"
	"context"
	"embed"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/agenthooks"
	"github.com/pantafive/gitika/agentmcp"
	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/claudecode"
	"github.com/pantafive/gitika/codex"
	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/github"
	"github.com/pantafive/gitika/gitlab"
	"github.com/pantafive/gitika/orca"
	"github.com/pantafive/gitika/process"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/signin"
	"github.com/pantafive/gitika/update"
	"github.com/pantafive/gitika/watch"
	"github.com/pantafive/gitika/wsl"
)

const (
	appName         = "Gitika"
	appDirectory    = "gitika"
	keychainService = "gitika"
	requestTimeout  = 30 * time.Second
	// Covers every page of one fetch, so one slow forge cannot stall its account forever.
	fetchTimeout = 45 * time.Second
	// OAuth application client IDs for browser sign-in; an empty ID leaves that forge on the token form.
	gitHubClientID  = "Ov23liiQ6sCNgwFLMW5h"
	gitLabClientID  = "999cbbf9f21c2d35d3f9403b3358ac008626db93539b09c5af80eaf194ea1cea"
	agentSocketName = "agent.sock"
	// Editors save in several filesystem steps; one reload after they settle is enough.
	rulesDebounce         = 250 * time.Millisecond
	sessionsDirectoryName = "sessions"
	agentSessionsFileName = "agent-sessions.json"
	// Matches CFBundleIdentifier in build/darwin/Info.plist.
	bundleIdentifier          = "app.gitika"
	notificationSettingsURL   = "x-apple.systempreferences:com.apple.Notifications-Settings.extension?id=" + bundleIdentifier
	gitHubOAuthAppSettingsURL = "https://github.com/settings/connections/applications/"
)

// toolDirectories complete the minimal PATH a GUI app starts with; tools such as claude may need node from one of
// these. Windows keeps programs elsewhere, and everyone who uses the computer could create these folders there.
func toolDirectories(goos string) []string {
	if goos == "windows" {
		return nil
	}
	return []string{"/opt/homebrew/bin", "/usr/local/bin"}
}

// sessionHost is the one app known to stop the sessions of idle chats and to start them again for a message.
var sessionHost = orca.NewCLI(orca.ExecRunner(orca.DefaultPaths(runtime.GOOS)...))

// An update installs only when Apple certifies that this developer signed it as this app. The release workflow holds
// the app it signs to the same text.
//
//go:embed build/darwin/update-requirement.txt
var updateRequirement string

// Windows has no such certificate: an update there needs a signature made with one of these keys.
//
//go:embed build/windows/update-keys.pem
var updateKeys []byte

// The bell of build/appicon.icon on a transparent 44 px square, scaled by 0.0592, centred, 5.4 px from the top.
//
//go:embed build/tray-light.png
var trayLight []byte

//go:embed build/tray-dark.png
var trayDark []byte

// build/appicon.png at 64 px.
//
//go:embed build/tray-app.png
var trayApp []byte

//go:embed all:frontend/dist
var assets embed.FS

func init() {
	application.RegisterEvent[application.Void](desktop.EventInboxChanged)
}

func main() {
	// A hook orders itself among a turn's hooks by when its process started.
	started := time.Now()
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	configDirectory, err := os.UserConfigDir()
	if err != nil {
		logger.Error("config directory unavailable", "error", err)
		os.Exit(1)
	}
	agentSocket := filepath.Join(configDirectory, appDirectory, agentSocketName)
	sessionsDirectory := filepath.Join(configDirectory, appDirectory, sessionsDirectoryName)
	inWSL := wsl.NewSystem(settings.NewStateFile[wsl.Connection](filepath.Join(configDirectory, appDirectory, "wsl.json"), "connected WSL distributions"), logger)
	// `gitika hook <kind>` is an agent's hook: a prompt marks the session busy and Stop marks it idle. Claude Code's
	// asynchronous Stop hook then waits and wakes the session with Gitika events; for Codex the app queues them,
	// and the prompt hook hands over the Hidden ones. Any other kind, a bare `gitika hook` included, stays quiet
	// and never starts the app.
	if len(os.Args) > 1 && os.Args[1] == "hook" {
		kind := ""
		if len(os.Args) > 2 {
			kind = os.Args[2]
		}
		os.Exit(runHook(kind, started, filepath.Join(configDirectory, appDirectory), inWSL, logger))
	}
	// `gitika mcp` is the stdio server a coding agent launches; it must not start the tray app.
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		if err := runAgentServer(agentSocket, inWSL, logger); err != nil {
			logger.Error("agent server stopped", "error", err)
			os.Exit(1)
		}
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		logger.Error("home directory unavailable", "error", err)
		os.Exit(1)
	}
	rulesDirectory := settings.RulesDirectory(runtime.GOOS, os.Getenv, home, appDirectory)
	executable, err := os.Executable()
	if err != nil {
		logger.Error("executable path unknown", "error", err)
		executable = appDirectory
	}

	directories := toolDirectories(runtime.GOOS)
	codexCLI := codex.NewCLI(runtime.GOOS, home, os.Getenv, codex.ExecRunner(home, directories...), codex.ExecTalker(home, directories...))
	inWSL.Executable = executable
	claudeCodeSetup, codexSetup := agentSetups(codexCLI, inWSL, home, executable, logger)
	// `gitika disconnect` is what an uninstaller runs, so that no agent calls a program that is gone.
	if len(os.Args) > 1 && os.Args[1] == "disconnect" {
		disconnect(logger, claudeCodeSetup, codexSetup)
		return
	}

	cacheDirectory, err := os.UserCacheDir()
	if err != nil {
		logger.Error("cache directory unavailable", "error", err)
		cacheDirectory = configDirectory
	}

	var tray *desktop.Tray
	// A second copy would poll, notify and save settings alongside the first and take its agent socket; it exits
	// inside application.New, and the running one opens its popover instead.
	app := application.New(application.Options{
		Name:   appName,
		Logger: logger,
		Assets: application.AssetOptions{Handler: application.AssetFileServerFS(assets)},
		Mac:    application.MacOptions{ActivationPolicy: application.ActivationPolicyAccessory},
		// By default the browser's cache goes to the roaming profile, in a folder named gitika.exe.
		Windows: application.WindowsOptions{WebviewUserDataPath: filepath.Join(cacheDirectory, appDirectory)},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: bundleIdentifier,
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				if tray != nil {
					tray.Open()
				}
			},
		},
	})
	httpClient := &http.Client{Timeout: requestTimeout}
	gitLabClients := gitlab.NewClients(httpClient)
	openLink := desktop.WebLinkOpener(app.Browser.OpenURL)
	flows, refreshers := signInMethods(httpClient)
	gitHubCLI := github.NewCLI(github.GHRunner(github.DefaultGHPaths(runtime.GOOS)...))
	feedback, err := settings.OpenAgentFeedback(filepath.Join(configDirectory, appDirectory, "agent-feedback.jsonl"), time.Now)
	if err != nil {
		logger.Error("agent event feedback unavailable", "error", err)
	}
	version := releaseVersion(infoPlist)
	releases, updater := updates(app, version, executable, logger)
	service := desktop.NewService(desktop.Dependencies{
		Version:       version,
		Releases:      releases,
		Updates:       updater,
		IsWindowOpen:  func() bool { return tray != nil && tray.IsOpen() },
		UpdateQuiet:   time.Minute,
		AgentFeedback: feedback,
		FilterAudit:   settings.NewFilterAuditFile(filepath.Join(configDirectory, appDirectory, "filter-audit.json")),
		SessionPauses: settings.NewSessionPauseFile(filepath.Join(configDirectory, appDirectory, "session-pauses.json")),
		AgentSessions: settings.NewAgentSessionFile(filepath.Join(configDirectory, appDirectory, agentSessionsFileName)),
		Settings:      settings.NewStore(filepath.Join(configDirectory, appDirectory, "settings.json")),
		Dismissals:    settings.NewDismissalFile(filepath.Join(configDirectory, appDirectory, "dismissals.json")),
		Notifications: settings.NewNotificationFile(filepath.Join(configDirectory, appDirectory, "notifications.json")),
		Departures:    settings.NewStateFile[desktop.Departure](filepath.Join(configDirectory, appDirectory, "departures.json"), "departures"),
		Skips:         settings.NewStateFile[attention.Skip](filepath.Join(configDirectory, appDirectory, "skips.json"), "skipped cards"),
		Syncs:         settings.NewSyncFile(filepath.Join(configDirectory, appDirectory, "syncs.json")),
		Photos:        settings.NewStateFile[desktop.Photo](filepath.Join(configDirectory, appDirectory, "photos.json"), "profile photos"),
		Matches:       settings.NewMatchFile(filepath.Join(configDirectory, appDirectory, "rule-matches.json")),
		Autostart:     app.Autostart,
		Tokens:        settings.NewKeychain(keychainService),
		Connect:       connector(gitLabClients, httpClient, logger),
		SignIn:        flows,
		Refreshers:    refreshers,
		Notifier:      desktop.NewSystemNotifier(notifications.New(), openLink, logger),
		Events:        app.Event,
		OpenURL:       openLink,
		OpenNotificationSettings: func() error {
			return app.Browser.OpenURL(notificationSettingsURL)
		},
		GitHubAppSettingsURL: gitHubAppSettingsURL(),
		Rules:                settings.NewRulesFile(rulesDirectory),
		RulesDebounce:        rulesDebounce,
		OpenFile:             app.Browser.OpenFile,
		GitHubCLILogins:      gitHubCLILogins(gitHubCLI),
		GitHubCLIToken:       gitHubCLI.Token,
		Now:                  time.Now,
		Logger:               logger,

		FetchTimeout: fetchTimeout,

		AgentSocket:            agentSocket,
		AgentSessionsDirectory: sessionsDirectory,
		Watcher: func(account forge.Account, token string) watch.Watcher {
			if account.Forge == forge.GitLab {
				return gitLabClients.Watcher(account)
			}
			return github.NewWatcher(account, token, httpClient)
		},
		HourlyLimit: github.GraphQLHourlyLimit,
		ClaudeCode:  claudeCodeSetup,
		Codex:       codexSetup,
		CodexQueue:  inWSL.CodexQueue(codexCLI.Queue),
		WakeChat:    sessionHost.Wake,
	})
	app.RegisterService(application.NewServiceWithOptions(service, application.ServiceOptions{MarshalError: desktop.MarshalFailure}))
	tray = desktop.NewTray(app, desktop.TrayIcons{LightTheme: trayLight, DarkTheme: trayDark, AnyTheme: trayApp}, service)

	run(app, tray, executable, logger)
}

// run returns when the app quits, and starts the version that took its place, if one did.
func run(app *application.App, tray *desktop.Tray, executable string, logger *slog.Logger) {
	var isReplaced atomic.Bool
	go quitWhenReplaced(app, tray, executable, &isReplaced)
	if err := app.Run(); err != nil {
		logger.Error("application stopped", "error", err)
		os.Exit(1)
	}
	if isReplaced.Load() {
		logger.Error("starting the new version failed", "error", syscall.Exec(executable, os.Args, os.Environ())) //nolint:gosec // the app's own path
	}
}

// quitWhenReplaced makes room for the version a package manager put in the app's place, once the window is closed. On
// other systems the app replaces itself.
func quitWhenReplaced(app *application.App, tray *desktop.Tray, executable string, isReplaced *atomic.Bool) {
	if runtime.GOOS != "linux" || !update.Replaced(app.Context(), executable, 5*time.Second) {
		return
	}
	for tray.IsOpen() {
		time.Sleep(time.Second)
	}
	isReplaced.Store(true)
	app.Quit()
}

func agentSetups(codexCLI *codex.CLI, inWSL *wsl.System, home, executable string, logger *slog.Logger) (agenthooks.Setup[claudecode.Status], agenthooks.Setup[codex.Status]) {
	claudeCodeSetup := claudecode.NewSetup(claudecode.SetupOptions{
		CLI:        claudecode.NewCLI(runtime.GOOS, home, os.Getenv, claudecode.ExecRunner(home, toolDirectories(runtime.GOOS)...)),
		Settings:   claudecode.NewSettingsFile(home),
		Executable: executable,
		GOOS:       runtime.GOOS,
		Logger:     logger,
	})
	codexSetup := codex.NewSetup(codex.SetupOptions{
		CLI:        codexCLI,
		Home:       cmp.Or(os.Getenv("CODEX_HOME"), filepath.Join(home, ".codex")),
		Executable: executable,
		GOOS:       runtime.GOOS,
		Logger:     logger,
	})
	if runtime.GOOS == "windows" {
		return inWSL.ClaudeCode(claudeCodeSetup), inWSL.Codex(codexSetup)
	}
	return claudeCodeSetup, codexSetup
}

func disconnect(logger *slog.Logger, agents ...interface {
	Disconnect(ctx context.Context) error
},
) {
	for _, agent := range agents {
		// Each has its own time: a WSL that hangs for one must not leave the other connected on Windows.
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		if err := agent.Disconnect(ctx); err != nil {
			logger.Error("an agent stays connected", "error", err)
		}
		cancel()
	}
}

func updates(app *application.App, version, executable string, logger *slog.Logger) (desktop.Releases, desktop.Updater) {
	if version == "" {
		return nil, nil
	}
	options := update.Options{Module: app.Updater, Version: version, Executable: executable}
	switch runtime.GOOS {
	case "darwin":
		options.Asset, options.Requirement = "Gitika-%s.zip", updateRequirement
	case "windows":
		options.Asset, options.Keys = "Gitika-%s-windows-x64.zip", updateKeys
	default:
		options.Asset = "gitika_%s_amd64.deb"
		source, err := update.NewSource(options)
		if err != nil {
			logger.Error("releases unknown", "error", err)
			return nil, nil
		}
		return source, nil
	}
	updater, err := update.New(options)
	if err != nil {
		logger.Error("updates unavailable", "error", err)
		return nil, nil
	}
	return updater, updater
}

func connector(gitLabClients *gitlab.Clients, httpClient *http.Client, logger *slog.Logger) func(forge.Account, signin.Credential) desktop.Provider {
	return func(account forge.Account, credential signin.Credential) desktop.Provider {
		if account.Forge == forge.GitLab {
			return gitLabClients.Connect(account, credential)
		}
		return github.New(account, credential.AccessToken, httpClient, logger)
	}
}

func signInMethods(httpClient *http.Client) (map[forge.Kind]signin.Flow, map[forge.Kind]signin.Refresher) {
	flows := map[forge.Kind]signin.Flow{}
	refreshers := map[forge.Kind]signin.Refresher{}
	if gitHubClientID != "" {
		flows[forge.GitHub] = github.NewDeviceFlow(forge.GitHub.PublicAPI(), gitHubClientID, httpClient)
	}
	if gitLabClientID != "" {
		flow := gitlab.NewBrowserSignIn(forge.GitLab.PublicAPI(), gitLabClientID, httpClient, time.Now, desktop.SignInPage)
		flows[forge.GitLab] = flow
		refreshers[forge.GitLab] = flow
	}
	return flows, refreshers
}

func runAgentServer(socketPath string, inWSL *wsl.System, logger *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	options := agentmcp.LocalOptions{SocketPath: socketPath, Chat: sessionHost.ChatOf(ctx, os.Getppid()), Log: logger}
	session, isInWSL, err := inWSL.CurrentSession()
	if err != nil {
		return err
	}
	if isInWSL {
		options.Host, options.Process, options.Command = session.Distribution, session.Process, session.Command
	}
	return agentmcp.RunLocal(ctx, options)
}

func gitHubAppSettingsURL() string {
	if gitHubClientID == "" {
		return ""
	}
	return gitHubOAuthAppSettingsURL + gitHubClientID
}

func gitHubCLILogins(cli *github.CLI) func(context.Context) ([]desktop.GitHubCLILogin, error) {
	return func(ctx context.Context) ([]desktop.GitHubCLILogin, error) {
		accounts, err := cli.Accounts(ctx)
		if errors.Is(err, github.ErrCLINotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("list GitHub CLI accounts: %w", err)
		}
		logins := make([]desktop.GitHubCLILogin, 0, len(accounts))
		for _, account := range accounts {
			logins = append(logins, desktop.GitHubCLILogin{Host: account.Host, Login: account.Login})
		}
		return logins, nil
	}
}

func runHook(kind string, started time.Time, stateDirectory string, inWSL *wsl.System, logger *slog.Logger) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Claude Code names the process that runs its hooks and the MCP server, which outlives a /clear.
	claude, _ := strconv.Atoi(os.Getenv("CLAUDE_PID"))
	isAlive := func() bool { return claude <= 0 || process.IsRunning(claude) }
	session, isInWSL, err := inWSL.CurrentSession()
	if err != nil {
		logger.Error("hook of an unknown distribution", "error", err)
		return agentmcp.HookQuiet
	}
	if isInWSL {
		isAlive = session.IsAgentRunning
	}
	sessions := settings.NewAgentSessionFile(filepath.Join(stateDirectory, agentSessionsFileName))
	code, err := agentmcp.RunHook(ctx, agentmcp.HookOptions{
		Kind:      kind,
		Started:   started,
		Stdin:     os.Stdin,
		Stdout:    os.Stdout,
		Stderr:    os.Stderr,
		Directory: filepath.Join(stateDirectory, sessionsDirectoryName),
		Process:   claude,
		Host:      session.Distribution,
		Remembered: func(session string) bool {
			remembered, err := sessions.Load()
			return err == nil && slices.ContainsFunc(remembered, func(r agentdelivery.RememberedSession) bool { return r.Session == session })
		},
		Alive: isAlive,
	})
	if err != nil {
		logger.Error("hook failed", "error", err)
	}
	return code
}
