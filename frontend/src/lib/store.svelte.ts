import { createContext } from "svelte";
import type { Client, IntegrationAction } from "./agents";
import {
  type Account,
  type AccountID,
  type AddedAccount,
  type Backend,
  describeError,
  Forge,
  type GitHubCLIAccount,
  guidanceOf,
  type NewAccount,
  noAgents,
  type PreferencesPatch,
  type Rule,
  type State,
  type WorkItem,
} from "./api";
import { type EventFilter, noFilter } from "./events";
import { type History, HistoryLoader } from "./history";
import { t } from "./i18n";
import { conditionsOf, isAlerting, observe, type Problem, report } from "./problems";
import { uniqueName } from "./rules";

const clockTick = 30_000;

const noticeDuration = 4000;

export interface Notice {
  message: string;
}

const emptyState: State = {
  revision: 0,
  version: "",
  update: { isInstalling: false },
  installsUpdates: true,
  language: "",
  signIn: {
    forge: Forge.$zero,
    userCode: "",
    verificationUrl: "",
    expiresAt: "0001-01-01T00:00:00Z",
    isActive: false,
  },
  signInForges: [],
  accounts: [],
  items: [],
  cleared: [],
  departures: [],
  discussions: [],
  threads: [],
  work: [],
  agentProblems: [],
  needsYou: 0,
  rules: [],
  ruleMatches: {},
  rulesFile: { path: "", revision: 0 },
  preferences: { systemNotifications: false },
  agents: noAgents,
  systemNotificationsBlocked: false,
  launchAtLogin: { isSupported: false, isEnabled: false },
};

const emptyHistory: History = {
  items: [],
  next: {},
  errors: {},
  error: "",
  detailError: "",
  isLoading: false,
  isLoaded: false,
  updatedAt: 0,
  isRefreshing: false,
  isStale: false,
};

export class Store {
  state: State = $state(emptyState);
  isLoaded = $state(false);
  loadError = $state("");
  now = $state(Date.now());
  history: History = $state(emptyHistory);
  // The Events filter outlives the screen, so switching tabs keeps it.
  eventFilter: EventFilter = $state(noFilter());
  notice: Notice | null = $state(null);
  // Problems is the list behind the toolbar bug; the interface itself shows failures only as status words.
  problems: Problem[] = $state([]);
  problemsSeenAt = $state(0);

  readonly accounts: Account[] = $derived(this.state.accounts.map((status) => status.account));
  readonly addresses: Map<string, string> = $derived(
    new Map(this.state.accounts.map((status) => [status.account.id, status.address])),
  );
  readonly isProblemAlerting: boolean = $derived(isAlerting(this.problems, this.problemsSeenAt));
  readonly isSyncing: boolean = $derived(this.state.accounts.some((status) => status.isSyncing));
  readonly lastSync: number = $derived(
    Math.max(0, ...this.state.accounts.map((status) => Date.parse(status.syncedAt))),
  );

  readonly #backend: Backend;
  #loading: Promise<void> | null = null;
  #isStale = false;
  readonly #history: HistoryLoader;
  #historyEnabled = false;
  #noticeTimer: ReturnType<typeof setTimeout> | undefined;

  constructor(backend: Backend) {
    this.#backend = backend;
    this.#history = new HistoryLoader(
      (cursors) => backend.history(cursors),
      (value) => {
        this.history = value;
      },
      (cursors) => backend.historyDetails(cursors),
    );
  }

  start(): () => void {
    const unsubscribe = this.#backend.onChange(() => void this.reload());
    const clock = setInterval(() => {
      this.now = Date.now();
      if (this.#historyEnabled) void this.#history.warm();
    }, clockTick);
    void this.reload();
    return () => {
      unsubscribe();
      clearInterval(clock);
    };
  }

  reload(): Promise<void> {
    if (this.#loading) {
      this.#isStale = true;
      return this.#loading;
    }
    this.#loading = this.#load().finally(() => {
      this.#loading = null;
    });
    return this.#loading;
  }

  async #load(): Promise<void> {
    do {
      this.#isStale = false;
      try {
        const next = await this.#backend.state();
        if (next.revision >= this.state.revision) {
          // Words on screen were picked in the old language; the page reloads to pick them again.
          if (this.state.language !== "" && next.language !== this.state.language) {
            location.reload();
          }
          const historyChanged =
            JSON.stringify(
              this.state.accounts.map((s) => [s.account, s.capabilities.hasHistory, s.address]),
            ) !==
              JSON.stringify(
                next.accounts.map((s) => [s.account, s.capabilities.hasHistory, s.address]),
              ) ||
            this.state.rulesFile.revision !== next.rulesFile.revision ||
            (this.state.signIn.isActive && !next.signIn.isActive);
          this.state = next;
          if (historyChanged) {
            this.#history.invalidate();
          }
          this.#historyEnabled = next.accounts.some((status) => status.capabilities.hasHistory);
          if (this.#historyEnabled) void this.#history.warm();
        }
        this.loadError = "";
      } catch (error) {
        this.loadError = describeError(error);
      }
    } while (this.#isStale);
    this.now = Date.now();
    this.#observeProblems();
    this.isLoaded = true;
  }

  #observeProblems(): void {
    const conditions = conditionsOf(this.state);
    if (this.loadError) {
      conditions.push({ key: "load", source: t("problems.source.load"), detail: this.loadError });
    }
    this.problems = observe(this.problems, conditions, Date.now());
  }

  // report adds a failed action to Problems; source names what failed, as the person would say it.
  report(source: string, error: unknown): void {
    this.problems = report(this.problems, source, describeError(error), Date.now());
    this.announce(t("problems.failed", { source }));
  }

  // explain is what a form shows for its failed step: the application's advice when the error carries some, else
  // a status sentence, with the diagnostic in Problems.
  explain(source: string, error: unknown): string {
    const guidance = guidanceOf(error);
    if (guidance) {
      return guidance;
    }
    this.problems = report(this.problems, source, describeError(error), Date.now());
    return t("problems.failed", { source });
  }

  seeProblems(): void {
    this.problemsSeenAt = Date.now();
  }

  announce(message: string): void {
    clearTimeout(this.#noticeTimer);
    this.notice = { message };
    this.#noticeTimer = setTimeout(() => {
      this.notice = null;
    }, noticeDuration);
  }

  // announceOnReturn keeps the message until the person, who is in the browser, is back and had time to read it.
  announceOnReturn(message: string): void {
    this.announce(message);
    if (document.hasFocus()) {
      return;
    }
    clearTimeout(this.#noticeTimer);
    const notice = this.notice;
    window.addEventListener(
      "focus",
      () => {
        if (this.notice === notice) {
          this.announce(message);
        }
      },
      { once: true },
    );
  }

  async refresh(): Promise<void> {
    await this.#backend.refresh();
    await this.reload();
    if (this.#historyEnabled) {
      await this.#history.refresh();
    }
  }

  async approve(account: AccountID, repository: string, number: number): Promise<void> {
    try {
      await this.#backend.approve(account, repository, number);
    } finally {
      await this.reload();
    }
  }

  async resolveThread(discussion: { account: AccountID }, threadId: string): Promise<void> {
    await this.#backend.resolveThread(discussion.account, threadId);
    await this.reload();
  }

  async skip(item: WorkItem): Promise<void> {
    try {
      await this.#backend.skip(item.account, item.repository, item.subject, item.number);
    } finally {
      await this.reload();
    }
  }

  // The first page stays hot; later pages load only when Events asks for them.
  async openHistory(): Promise<void> {
    await this.#history.open();
  }

  async loadMoreHistory(): Promise<void> {
    await this.#history.more();
  }

  closeHistory(): void {
    this.#history.close();
  }

  async open(url: string): Promise<void> {
    await this.#backend.open(url);
  }

  // The revision is the rules file the edit started from; the backend refuses the save when the file moved on.
  async saveRules(rules: Rule[], revision = this.state.rulesFile.revision): Promise<void> {
    await this.#backend.saveRules(revision, $state.snapshot(rules));
    await this.reload();
  }

  async prependRule(rule: Rule): Promise<void> {
    const named = { ...rule, name: uniqueName(rule.name, this.state.rules) };
    await this.saveRules([named, ...this.state.rules]);
  }

  // runIntegration carries out the action a client's Settings row or session problem line offers.
  async runIntegration(client: Client, action: IntegrationAction): Promise<void> {
    try {
      await this.#integrationStep(client, action);
    } finally {
      await this.reload();
    }
  }

  #integrationStep(client: Client, action: IntegrationAction): Promise<void> {
    const backend = this.#backend;
    // Retry repeats the action that failed, or checks the client again.
    if (client === "claude-code") {
      return action === "disconnect"
        ? backend.disconnectClaudeCode()
        : action === "retry"
          ? backend.retryClaudeCode()
          : backend.connectClaudeCode();
    }
    return action === "disconnect"
      ? backend.disconnectCodex()
      : action === "retry"
        ? backend.retryCodex()
        : backend.connectCodex();
  }

  // checkIntegrations reads every client's installation again, as opening Settings does.
  async checkIntegrations(): Promise<void> {
    const backend = this.#backend;
    await Promise.allSettled([backend.refreshClaudeCode(), backend.refreshCodex()]);
    await this.reload();
  }

  async dismissAgentProblem(client: string, session: string): Promise<void> {
    await this.#backend.dismissAgentProblem(client, session);
    await this.reload();
  }

  async openRulesFile(): Promise<void> {
    await this.#backend.openRulesFile();
  }

  async addAccount(input: NewAccount): Promise<AddedAccount> {
    const added = await this.#backend.addAccount(input);
    await this.reload();
    return added;
  }

  async startSignIn(forge: Forge): Promise<void> {
    await this.#backend.startSignIn(forge);
    await this.reload();
  }

  async cancelSignIn(): Promise<void> {
    await this.#backend.cancelSignIn();
    await this.reload();
  }

  async copy(text: string): Promise<void> {
    await this.#backend.copy(text);
  }

  async removeAccount(account: Account): Promise<void> {
    await this.#backend.removeAccount(account.id);
    await this.reload();
  }

  async installUpdate(): Promise<void> {
    await this.#backend.installUpdate();
  }

  async setLaunchAtLogin(enabled: boolean): Promise<void> {
    try {
      await this.#backend.setLaunchAtLogin(enabled);
    } finally {
      await this.reload();
    }
  }

  async updatePreferences(patch: PreferencesPatch): Promise<void> {
    await this.#backend.updatePreferences(patch);
    await this.reload();
  }

  gitHubCLIAccounts(): Promise<GitHubCLIAccount[]> {
    return this.#backend.gitHubCLIAccounts();
  }

  async addGitHubCLIAccount(account: GitHubCLIAccount): Promise<void> {
    await this.#backend.addGitHubCLIAccount(account.host, account.login);
    await this.reload();
  }

  async openNotificationSettings(): Promise<void> {
    await this.#backend.openNotificationSettings();
  }

  async hide(): Promise<void> {
    await this.#backend.hide();
  }

  async quit(): Promise<void> {
    await this.#backend.quit();
  }
}

export const [useStore, provideStore] = createContext<Store>();
