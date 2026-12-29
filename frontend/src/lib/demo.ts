import { type Client, clients } from "./agents";
import {
  type AccountID,
  type AccountStatus,
  type AddedAccount,
  AgentFailure,
  type AgentProblem,
  type AgentSession,
  type AgentsStatus,
  type Backend,
  type Cause,
  CodexDeliveryMode,
  type CodexStatus,
  type Departure,
  type Discussion,
  describeError,
  Forge,
  type GitHubCLIAccount,
  type HistoryCursors,
  type HistoryPage,
  InboxAction,
  type Item,
  type NewAccount,
  type Notification,
  type OpenThread,
  type Preferences,
  type PreferencesPatch,
  Reason,
  type Rule,
  type SignInStatus,
  type State,
  Subject,
  TopicType,
  type WorkItem,
  WorkReason,
} from "./api";
import { accountStatus, type DemoContent, type DemoWorld } from "./demo-content";
import { decide } from "./filter";
import { goRules } from "./go-rules";
import { t } from "./i18n";
import { isYourTurn, needsOf, needsSignIn } from "./needs";
import { hostOf, webHome } from "./vocabulary";

const minute = 60_000;
const syncDuration = 1200;
const minimumTokenLength = 8;
const signInAnswer = 300;
const signInApproval = 3000;
const signInLifetime = 15 * minute;

const deviceVerification: Record<Forge, string> = {
  [Forge.$zero]: "",
  [Forge.GitHub]: "https://github.com/login/device",
  [Forge.GitLab]: "https://gitlab.com/oauth/authorize",
};

const graphQLHourlyLimit = 5000;

function clientRank(client: string): number {
  const rank = clients.indexOf(client as Client);
  return rank < 0 ? clients.length : rank;
}

function failureOf(session: AgentSession): string {
  // Mirrors Session.Failure.
  return session.deliveryError ? AgentFailure.FailureAgentDelivery : "";
}

const idleSignIn: SignInStatus = {
  forge: Forge.$zero,
  userCode: "",
  verificationUrl: "",
  expiresAt: "0001-01-01T00:00:00Z",
  isActive: false,
};

const S = Subject;
const R = Reason;

const subjectKey = (item: {
  account: AccountID;
  repository: string;
  subject: Subject;
  number: number;
}) => `${item.account}/${item.repository}/${item.subject}/${item.number}`;

// Mirrors rules.Attribute: a rule whose content changed is credited to you now; one that did not keeps its author.
function attributed(previous: Rule[], next: Rule[]): Rule[] {
  const content = ({ edited_by, edited_at, ...rule }: Rule) => JSON.stringify(rule);
  return next.map((rule) => {
    const earlier = previous.find(
      (old) => old.name.trim().toLowerCase() === rule.name.trim().toLowerCase(),
    );
    if (earlier && content(earlier) === content(rule)) {
      return { ...rule, edited_by: earlier.edited_by, edited_at: earlier.edited_at };
    }
    return { ...rule, edited_by: "you", edited_at: new Date().toISOString() };
  });
}

// Mirrors attention.WorkItems: an unanswered discussion joins its pull request's or issue's card as Reply needed.
function withReplies(work: WorkItem[], discussions: Discussion[]): WorkItem[] {
  const items = new Map(
    work.map((item) => [`${item.account}/${item.repository}/${item.subject}/${item.number}`, item]),
  );
  for (const discussion of discussions) {
    const key = `${discussion.account}/${discussion.repository}/${discussion.subject}/${discussion.number}`;
    const item = items.get(key) ?? {
      account: discussion.account,
      repository: discussion.repository,
      subject: discussion.subject,
      number: discussion.number,
      title: discussion.title,
      author: discussion.author.login,
      url: discussion.url,
      reasons: [],
      updatedAt: discussion.updatedAt,
    };
    const newest = discussion.unanswered
      .flatMap((waiting) => waiting.remarks)
      .reduce((latest, remark) => (remark.createdAt > latest.createdAt ? remark : latest));
    items.set(key, {
      ...item,
      replyUrl: newest.url,
      reasons: [...item.reasons, WorkReason.ReplyNeeded],
      // Both are ISO times in UTC, which sort as text.
      updatedAt: [discussion.updatedAt, item.updatedAt].sort().at(-1) ?? item.updatedAt,
    });
  }
  return [...items.values()].sort((a, b) => Date.parse(b.updatedAt) - Date.parse(a.updatedAt));
}

export class DemoBackend implements Backend {
  private accounts: AccountStatus[];
  private notifications: Notification[];
  private discussions: Discussion[];
  private threads: OpenThread[];
  private work: WorkItem[];
  private refreshOutcome: DemoWorld["refresh"];
  private resolveThreadError: string;
  private rules: Rule[];
  private ruleMatches: Record<string, number>;
  private rulesFile: DemoWorld["rulesFile"];
  private preferences: Preferences;
  private claudeCode: DemoWorld["claudeCode"];
  private codex: CodexStatus;
  private agentSetup: DemoWorld["agentSetup"];
  private cleared: { notification: Notification; cause: Cause }[];
  private departures: Departure[];
  // skipped are the cards put away until their subject changes, as they were then, by subject.
  private skipped = new Map<string, { updatedAt: string; reasons: WorkReason[] }>();
  private listeners = new Set<() => void>();
  private revision = 1;
  private signIn: SignInStatus = idleSignIn;
  private signInTimer: ReturnType<typeof setTimeout> | undefined;
  private signInContent: DemoWorld["signIn"];
  private agentSessions: AgentSession[];
  // dismissed are the session problems the person acknowledged, by client and session.
  private dismissed = new Map<string, string>();
  // Each client's failed action, which survives the recheck Settings runs when it opens, as in Go.
  private failed: Partial<Record<Client, { error: string; retry: () => Promise<void> }>> = {};
  private agentRemaining: number;
  private update: DemoWorld["update"];
  private isNotificationsBlocked: boolean;
  private launchesAtLogin = false;
  private rulesRevision = 1;
  private readNotifications: Notification[];
  private historyPages: DemoWorld["history"];
  private historyRequests = 0;
  private isLoading: boolean;
  private hasReadLanguage = false;
  private cliLogins: { host: string; login: string }[];

  // scenarios name the content's scenarios to apply, as `?demo=` parameters do.
  constructor(content: DemoContent, now: Date, scenarios: string[]) {
    const unknown = scenarios.filter((name) => !Object.hasOwn(content.scenarios, name));
    if (unknown.length > 0) {
      throw new Error(`Unknown demo scenario: ${unknown.join(", ")}`);
    }
    const time = now.getTime();
    const world = content.world(time);
    for (const [name, scenario] of Object.entries(content.scenarios)) {
      if (scenarios.includes(name)) {
        scenario(world, time);
      }
    }
    this.accounts = world.accounts;
    this.notifications = world.notifications;
    this.readNotifications = world.readNotifications;
    this.cleared = world.cleared;
    this.departures = world.departures;
    this.work = world.work;
    this.discussions = world.discussions;
    this.threads = world.threads;
    this.agentSessions = world.agentSessions;
    this.rules = world.rules;
    this.ruleMatches = world.ruleMatches;
    this.rulesFile = world.rulesFile;
    this.preferences = world.preferences;
    this.claudeCode = world.claudeCode;
    this.codex = world.codex;
    this.agentSetup = world.agentSetup;
    this.agentRemaining = world.agentBudget;
    this.cliLogins = world.gitHubCLILogins;
    this.signInContent = world.signIn;
    this.historyPages = world.history;
    this.update = world.update;
    this.isNotificationsBlocked = world.notificationsBlocked;
    this.isLoading = world.isLoading;
    this.refreshOutcome = world.refresh;
    this.resolveThreadError = world.resolveThreadError;
    const retries: Record<Client, () => Promise<void>> = {
      "claude-code": () => this.connectClaudeCode(),
      codex: () => this.connectCodex(),
    };
    for (const client of clients) {
      const error = world.failures[client];
      if (error) {
        this.fail(client, error, retries[client]);
      }
    }
  }

  async state(): Promise<State> {
    // Startup reads the language before mounting; keep the following load pending for the loading preview.
    if (this.isLoading && this.hasReadLanguage) {
      return new Promise<State>(() => undefined);
    }
    this.hasReadLanguage = true;
    const addresses = new Map(this.accounts.map((status) => [status.account.id, status.address]));
    const items: Item[] = this.notifications.map((n) => ({
      notification: n,
      verdict: decide(this.rules, n, addresses.get(n.account) ?? ""),
    }));
    const discussions = this.discussions
      .filter((discussion) =>
        this.accounts.some((status) => status.account.id === discussion.account),
      )
      .flatMap((discussion) => this.judged(discussion, addresses))
      .map((discussion) => ({ ...discussion, notifications: this.foldedInto(discussion) }));
    const attention = this.attend();
    const cards = withReplies(
      this.work.filter((item) =>
        this.accounts.some((status) => status.account.id === item.account),
      ),
      discussions,
    ).map((item) => {
      const agent = attention.agents.get(subjectKey(item));
      return agent ? { ...item, agent } : item;
    });
    // Mirrors attention.Skips: a card stays away while it has no newer update and no reason it did not have.
    const held = new Set(
      cards
        .filter((item) => {
          const skip = this.skipped.get(subjectKey(item));
          return (
            skip &&
            Date.parse(item.updatedAt) <= Date.parse(skip.updatedAt) &&
            item.reasons.every((reason) => skip.reasons.includes(reason))
          );
        })
        .map(subjectKey),
    );
    const isHeld = (entry: { account: AccountID; repository: string; number: number }) =>
      held.has(subjectKey({ ...entry, subject: Subject.SubjectPullRequest }));
    const work = cards.filter((item) => !held.has(subjectKey(item)));
    return structuredClone({
      revision: this.revision,
      language: "en",
      signIn: this.signIn,
      signInForges: [Forge.GitHub, Forge.GitLab],
      accounts: this.accounts,
      items,
      work,
      needsYou:
        needsOf(work, []).yourTurn.length +
        this.accounts.filter(needsSignIn).length +
        attention.problems.length,
      agentProblems: attention.problems,
      threads: this.threads.filter(
        (thread) =>
          this.accounts.some((status) => status.account.id === thread.account) && !isHeld(thread),
      ),
      cleared: this.cleared.map(({ notification, cause }) => ({
        item: {
          notification,
          verdict: decide(this.rules, notification, addresses.get(notification.account) ?? ""),
        },
        cause,
      })),
      departures: this.departures.filter((departure) =>
        this.accounts.some((status) => status.account.id === departure.item.account),
      ),
      discussions: discussions.filter((discussion) => !held.has(subjectKey(discussion))),
      rules: this.rules,
      ruleMatches: Object.fromEntries(
        this.rules.flatMap((rule) =>
          this.ruleMatches[rule.name] ? [[rule.name, this.ruleMatches[rule.name]]] : [],
        ),
      ),
      rulesFile: {
        path: this.rulesFile.path,
        revision: this.rulesRevision,
        ...(this.rulesFile.error ? { error: this.rulesFile.error } : {}),
      },
      preferences: this.preferences,
      agents: this.agents(),
      version: "1.0.0",
      update: this.update,
      installsUpdates: true,
      systemNotificationsBlocked: this.isNotificationsBlocked,
      launchAtLogin: { isSupported: true, isEnabled: this.launchesAtLogin },
    });
  }

  async addAccount(input: NewAccount): Promise<AddedAccount> {
    if (input.token.trim() === "") {
      throw new Error(t("error.token_empty"), { cause: { code: "token_empty" } });
    }
    if (input.token.trim().length < minimumTokenLength) {
      throw new Error(t("error.token_rejected"), { cause: { code: "token_rejected" } });
    }
    const baseUrl = webHome(input.forge, input.baseUrl);
    if (!URL.canParse(baseUrl)) {
      throw new Error(t("error.server_url"), { cause: { code: "server_url" } });
    }
    if (/^http:\/\/(?!localhost\b|127\.|\[::1\])/i.test(input.baseUrl.trim())) {
      throw new Error(t("error.server_insecure"), { cause: { code: "server_insecure" } });
    }
    const isReplaced = this.connect(input.forge, baseUrl);
    this.changed();
    return { login: this.signInContent.login, isReplaced };
  }

  async startSignIn(forge: Forge): Promise<void> {
    clearTimeout(this.signInTimer);
    const starting = { ...idleSignIn, forge, isActive: true };
    this.signIn = starting;
    this.changed();
    await new Promise((resolve) => setTimeout(resolve, signInAnswer));
    if (this.signIn !== starting) return;
    this.signIn = {
      forge,
      userCode: forge === Forge.GitLab ? "" : this.signInContent.userCode,
      verificationUrl: deviceVerification[forge],
      expiresAt: new Date(Date.now() + signInLifetime).toISOString(),
      isActive: true,
    };
    this.changed();
    this.signInTimer = setTimeout(() => this.approveSignIn(forge), signInApproval);
  }

  async cancelSignIn(): Promise<void> {
    clearTimeout(this.signInTimer);
    this.signIn = idleSignIn;
    this.changed();
  }

  async copy(text: string): Promise<void> {
    await navigator.clipboard?.writeText(text);
  }

  private approveSignIn(forge: Forge): void {
    try {
      this.connect(forge, webHome(forge, ""));
      this.signIn = { ...idleSignIn, signedIn: this.signInContent.login };
    } catch (failure) {
      this.signIn = { ...this.signIn, isActive: false, error: describeError(failure) };
    }
    this.changed();
  }

  // Like the app, a new token or sign-in for an account already added replaces its token; true when it did.
  private connect(forge: Forge, baseUrl: string, login = this.signInContent.login): boolean {
    const id = `${forge}:${hostOf(baseUrl)}:${login}`;
    const connected = accountStatus(
      { id, forge, baseUrl, login },
      { syncedAt: new Date().toISOString(), isSyncing: false },
    );
    const index = this.accounts.findIndex((status) => status.account.id === id);
    if (index >= 0) {
      this.accounts[index] = connected;
      return true;
    }
    this.accounts.push(connected);
    return false;
  }

  async removeAccount(id: AccountID): Promise<void> {
    this.accounts = this.accounts.filter((status) => status.account.id !== id);
    this.notifications = this.notifications.filter((n) => n.account !== id);
    this.changed();
  }

  async saveRules(revision: number, next: Rule[]): Promise<void> {
    if (this.rulesFile.error) {
      throw new Error(t("error.rules_file_broken"), { cause: { code: "rules_file_broken" } });
    }
    if (revision !== this.rulesRevision) {
      throw new Error(t("error.rules_changed"), { cause: { code: "rules_changed" } });
    }
    const error = goRules.validateRules(JSON.stringify(next));
    if (error !== "") throw new Error(error);
    this.rules = attributed(this.rules, structuredClone(next));
    this.rulesRevision += 1;
    this.changed();
  }

  async installUpdate(): Promise<void> {
    this.update = { version: this.update.version, isInstalling: true };
    this.changed();
  }

  async setLaunchAtLogin(enabled: boolean): Promise<void> {
    this.launchesAtLogin = enabled;
    this.changed();
  }

  async updatePreferences(patch: PreferencesPatch): Promise<void> {
    const preferences = { ...this.preferences };
    if (patch.claudeDeliveryChannel != null) {
      preferences.claudeDeliveryChannel = patch.claudeDeliveryChannel;
    }
    if (patch.codexDeliveryChannel != null) {
      preferences.codexDeliveryChannel = patch.codexDeliveryChannel;
    }
    if (patch.systemNotifications != null) {
      preferences.systemNotifications = patch.systemNotifications;
    }
    if (patch.codexDeliveryMode != null) {
      preferences.codexDeliveryMode = patch.codexDeliveryMode;
    }
    if (patch.language != null) {
      preferences.language = patch.language;
    }
    if (patch.updatesAutomatically != null) {
      preferences.updatesAutomatically = patch.updatesAutomatically;
    }
    if (
      preferences.codexDeliveryMode &&
      preferences.codexDeliveryMode !== CodexDeliveryMode.CodexDeliveryMessage &&
      preferences.codexDeliveryMode !== CodexDeliveryMode.CodexDeliveryCompact
    ) {
      preferences.codexDeliveryMode = CodexDeliveryMode.$zero;
    }
    this.preferences = preferences;
    this.changed();
  }

  async connectCodex(): Promise<void> {
    if (!this.codex.isInstalled) {
      const error = t("error.codex_not_installed");
      this.fail("codex", error, () => this.connectCodex());
      this.changed();
      throw new Error(error);
    }
    delete this.failed.codex;
    const { registeredCommand: _, ...codex } = this.codex;
    this.codex = { ...codex, isConnected: true, isHookInstalled: true };
    this.changed();
  }

  async disconnectCodex(): Promise<void> {
    delete this.failed.codex;
    this.codex = {
      ...this.codex,
      isConnected: false,
      isHookInstalled: false,
      needsHookReview: false,
    };
    this.changed();
  }

  async refreshCodex(): Promise<void> {
    this.changed();
  }

  async retryCodex(): Promise<void> {
    await (this.failed.codex?.retry() ?? this.refreshCodex());
  }

  // Mirrors the Go settle after an approval: the discussion goes until a new remark.
  private settle(account: AccountID, repository: string, number: number): void {
    const isDismissed = (discussion: Discussion) =>
      discussion.account === account &&
      discussion.repository === repository &&
      discussion.number === number;
    for (const discussion of this.discussions.filter(isDismissed)) {
      for (const id of this.foldedInto(discussion)) {
        this.drop(account, id);
      }
    }
    this.discussions = this.discussions.filter((discussion) => !isDismissed(discussion));
    this.changed();
  }

  async skip(
    account: AccountID,
    repository: string,
    subject: Subject,
    number: number,
  ): Promise<void> {
    const key = subjectKey({ account, repository, subject, number });
    const item = (await this.state()).work.find(
      (card) => subjectKey(card) === key && isYourTurn(card),
    );
    if (!item) {
      return;
    }
    this.skipped.set(key, { updatedAt: item.updatedAt, reasons: item.reasons });
    this.departures = [
      ...this.departures,
      { item, reasons: item.reasons, at: new Date().toISOString(), skipped: true },
    ];
    this.changed();
  }

  async approve(account: AccountID, repository: string, number: number): Promise<void> {
    this.work = this.work
      .map((item) =>
        item.account === account && item.repository === repository && item.number === number
          ? {
              ...item,
              reasons: item.reasons.filter((reason) => reason !== WorkReason.ReviewRequested),
            }
          : item,
      )
      .filter((item) => item.reasons.length > 0);
    for (const n of this.notifications) {
      if (n.account === account && n.repository === repository && n.number === number) {
        this.drop(account, n.id);
      }
    }
    this.settle(account, repository, number);
  }

  async resolveThread(account: AccountID, threadId: string): Promise<void> {
    if (this.resolveThreadError) throw new Error(this.resolveThreadError);
    this.threads = this.threads.filter(
      (thread) => thread.account !== account || thread.thread.id !== threadId,
    );
    this.discussions = this.discussions
      .map((discussion) =>
        discussion.account === account
          ? {
              ...discussion,
              unanswered: discussion.unanswered.filter((waiting) => waiting.threadId !== threadId),
            }
          : discussion,
      )
      .filter((discussion) => discussion.unanswered.length > 0);
    this.changed();
  }

  // Mirrors Discussion.judged: rules receive the remark's source facts, not its rendering gist.
  private judged(discussion: Discussion, addresses: Map<AccountID, string>): Discussion[] {
    const unanswered = discussion.unanswered
      .map((waiting) => ({
        ...waiting,
        remarks: waiting.remarks.filter((remark) => {
          const asNotification: Notification = {
            id: remark.id,
            account: discussion.account,
            repository: discussion.repository,
            number: discussion.number,
            title: discussion.title,
            subject: discussion.subject,
            reason: R.$zero,
            rawReason: "",
            event: remark.event,
            actor: remark.author,
            author: discussion.author,
            body: remark.body,
            url: remark.url,
            updatedAt: remark.createdAt,
          };
          const verdict = decide(
            this.rules,
            asNotification,
            addresses.get(discussion.account) ?? "",
          );
          return verdict.inbox !== InboxAction.InboxHide;
        }),
      }))
      .filter((waiting) => waiting.remarks.length > 0);
    return unanswered.length > 0 ? [{ ...discussion, unanswered }] : [];
  }

  private foldedInto(discussion: Discussion): string[] {
    return this.notifications
      .filter(
        (n) =>
          n.account === discussion.account &&
          n.repository === discussion.repository &&
          n.number === discussion.number &&
          n.subject === S.SubjectPullRequest,
      )
      .map((n) => n.id);
  }

  async open(url: string): Promise<void> {
    window.open(url, "_blank", "noopener");
  }

  async refresh(): Promise<void> {
    if (this.refreshOutcome.error) {
      throw new Error(this.refreshOutcome.error);
    }
    this.accounts = this.accounts.map((status) => ({ ...status, isSyncing: true }));
    this.changed();
    setTimeout(() => {
      const syncedAt = new Date().toISOString();
      if (this.refreshOutcome.passesChecks) {
        const at = new Date().toISOString();
        for (const item of this.work.filter((item) => item.reasons.includes(WorkReason.CIFailed))) {
          this.departures = [...this.departures, { item, reasons: [WorkReason.CIFailed], at }];
        }
        this.work = this.work.filter((item) => !item.reasons.includes(WorkReason.CIFailed));
      }
      this.accounts = this.accounts.map(({ account, capabilities }) =>
        accountStatus(account, {
          syncedAt,
          isSyncing: false,
          conversationsSyncedAt: capabilities.hasConversations ? syncedAt : "",
          workSyncedAt: syncedAt,
        }),
      );
      this.changed();
    }, syncDuration);
  }

  async gitHubCLIAccounts(): Promise<GitHubCLIAccount[]> {
    return this.cliLogins.map((login) => ({
      ...login,
      isAdded: this.accounts.some(
        (status) =>
          status.account.login === login.login &&
          hostOf(webHome(status.account.forge, status.account.baseUrl)) === login.host,
      ),
    }));
  }

  async addGitHubCLIAccount(host: string, login: string): Promise<void> {
    const isAdded = this.accounts.some(
      (status) =>
        status.account.login === login &&
        hostOf(webHome(status.account.forge, status.account.baseUrl)) === host,
    );
    if (!isAdded) {
      this.connect(Forge.GitHub, `https://${host}`, login);
    }
    this.changed();
  }

  async openRulesFile(): Promise<void> {}

  async history(cursors: HistoryCursors): Promise<HistoryPage> {
    this.historyRequests++;
    const { outage } = this.historyPages;
    if (outage && this.historyRequests >= outage.from) {
      if (outage.error === undefined) await new Promise(() => {});
      throw new Error(outage.error);
    }
    if (this.historyPages.isEmpty) return { items: [], next: {}, errors: {} };
    const started = Object.keys(cursors).length > 0;
    const page: HistoryPage = { items: [], next: {}, errors: {} };
    for (const status of this.accounts) {
      const id = status.account.id;
      const error = this.historyPages.errors[id];
      if (error) {
        page.errors[id] = error;
        page.next[id] = cursors[id] ?? "";
        continue;
      }
      if (started && cursors[id] === undefined) {
        continue;
      }
      const offset = Number(cursors[id] ?? 0);
      const rows = [...this.notifications, ...this.readNotifications]
        .filter((n) => n.account === id)
        .sort((a, b) => Date.parse(b.updatedAt) - Date.parse(a.updatedAt));
      const size = this.historyPages.pageSize;
      for (const n of rows.slice(offset, offset + size)) {
        page.items.push({ notification: n, verdict: decide(this.rules, n, status.address) });
      }
      if (offset + size < rows.length) {
        page.next[id] = String(offset + size);
      }
    }
    page.items.sort(
      (a, b) => Date.parse(b.notification.updatedAt) - Date.parse(a.notification.updatedAt),
    );
    return structuredClone(page);
  }

  async historyDetails(): Promise<HistoryPage> {
    return { items: [], next: {}, errors: {} };
  }

  async refreshClaudeCode(): Promise<void> {
    this.changed();
  }

  async retryClaudeCode(): Promise<void> {
    await (this.failed["claude-code"]?.retry() ?? this.refreshClaudeCode());
  }

  private fail(client: Client, error: string, retry: () => Promise<void>): void {
    this.failed[client] = { error, retry };
  }

  async dismissAgentProblem(client: string, session: string): Promise<void> {
    const found = this.agentSessions.find(
      (candidate) => candidate.client === client && candidate.session === session,
    );
    if (found) {
      this.dismissed.set(`${client}/${session}`, failureOf(found));
    }
    this.changed();
  }

  // Mirrors desktop.attendAgents: healthy sessions hold what they watch; the others get a problem line.
  private attend(): { agents: Map<string, string>; problems: AgentProblem[] } {
    const agents = new Map<string, string>();
    const missesEvents = this.agentSessions.some(
      (session) => session.client === "codex" && !session.paused,
    );
    const problems: AgentProblem[] =
      this.codex.needsHookReview && missesEvents
        ? [{ client: "codex", session: "", failure: AgentFailure.FailureHookReview }]
        : [];
    const sessions = [...this.agentSessions].sort(
      (a, b) => clientRank(a.client) - clientRank(b.client),
    );
    for (const session of sessions) {
      if (session.paused) {
        continue;
      }
      const failure = failureOf(session);
      if (failure && failure !== this.dismissed.get(`${session.client}/${session.session}`)) {
        const [topic] = session.topics;
        problems.push({
          client: session.client,
          session: session.session,
          failure: AgentFailure.FailureAgentDelivery,
          ...(session.droppedEvents ? { dropped: session.droppedEvents } : {}),
          ...(topic && session.topics.length === 1
            ? { topic: `${topic.repository}#${topic.number}` }
            : {}),
        });
      }
      if (failure) {
        continue;
      }
      for (const topic of session.topics) {
        const subject =
          topic.type === TopicType.TopicIssue ? Subject.SubjectIssue : Subject.SubjectPullRequest;
        const key = `${topic.account}/${topic.repository}/${subject}/${topic.number}`;
        if (!agents.has(key)) {
          agents.set(key, session.client);
        }
      }
    }
    return { agents, problems };
  }

  async disconnectClaudeCode(): Promise<void> {
    delete this.failed["claude-code"];
    this.claudeCode = { ...this.claudeCode, isConnected: false };
    this.changed();
  }

  async connectClaudeCode(): Promise<void> {
    if (!this.claudeCode.isInstalled) {
      const error = t("error.claude_not_installed");
      this.fail("claude-code", error, () => this.connectClaudeCode());
      this.changed();
      throw new Error(error);
    }
    delete this.failed["claude-code"];
    this.claudeCode = { ...this.claudeCode, isConnected: true };
    this.changed();
  }

  async openNotificationSettings(): Promise<void> {
    this.isNotificationsBlocked = false;
    this.changed();
  }

  async hide(): Promise<void> {}

  async quit(): Promise<void> {
    window.close();
  }

  onChange(listener: () => void): () => void {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }

  private drop(account: AccountID, id: string): void {
    const dropped = this.notifications.filter((n) => n.account === account && n.id === id);
    this.readNotifications.push(...dropped.map((n) => ({ ...n, read: true })));
    this.notifications = this.notifications.filter((n) => n.account !== account || n.id !== id);
    this.changed();
  }

  private agents(): AgentsStatus {
    const isWatching = this.agentSessions.some((session) => session.topics.length > 0);
    return {
      hourlyLimit: graphQLHourlyLimit,
      ...(isWatching ? { remaining: this.agentRemaining } : {}),
      serverCommand: this.agentSetup.claudeServerCommand,
      hookSettings: this.agentSetup.claudeHookSettings,
      claudeCode: {
        isInstalled: this.claudeCode.isInstalled,
        isConnected: this.claudeCode.isConnected,
        isHookInstalled: this.claudeCode.isConnected,
        ...(this.failed["claude-code"] ? { error: this.failed["claude-code"].error } : {}),
        ...(this.claudeCode.registeredCommand && !this.claudeCode.isConnected
          ? { registeredCommand: this.claudeCode.registeredCommand }
          : {}),
      },
      codex: {
        ...this.codex,
        ...(this.failed.codex ? { error: this.failed.codex.error } : {}),
      },
      codexServerCommand: this.agentSetup.codexServerCommand,
      codexHookSettings: this.agentSetup.codexHookSettings,
    };
  }

  private changed(): void {
    this.revision += 1;
    for (const listener of this.listeners) {
      listener();
    }
  }
}
