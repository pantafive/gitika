export { WorkReason } from "../../bindings/github.com/pantafive/gitika/attention/models.js";

import type {
  WorkItem as WireWorkItem,
  WorkReason,
} from "../../bindings/github.com/pantafive/gitika/attention/models.js";
export type WorkItem = Omit<WireWorkItem, "reasons"> & { reasons: WorkReason[] };
export type Departure = Omit<WireDeparture, "item" | "reasons"> & {
  item: WorkItem;
  reasons: WorkReason[];
};

import { Application, Clipboard, Events, Window } from "@wailsio/runtime";
import { FailureCode } from "../../bindings/github.com/pantafive/gitika/desktop/models.js";
import * as Service from "../../bindings/github.com/pantafive/gitika/desktop/service.js";
import { type Key, t } from "./i18n";

export type { Status as CodexStatus } from "../../bindings/github.com/pantafive/gitika/codex/models.js";
export type { RemarkGist } from "../../bindings/github.com/pantafive/gitika/conversation/models.js";
export type {
  AddedAccount,
  AgentProblem,
  Cleared,
  GitHubCLIAccount,
  Item,
  NewAccount,
} from "../../bindings/github.com/pantafive/gitika/desktop/models.js";
export { AgentFailure } from "../../bindings/github.com/pantafive/gitika/desktop/models.js";
export type {
  Account,
  AccountID,
  Capabilities,
} from "../../bindings/github.com/pantafive/gitika/forge/models.js";
export { Kind as Forge } from "../../bindings/github.com/pantafive/gitika/forge/models.js";
export type { Notification } from "../../bindings/github.com/pantafive/gitika/inbox/models.js";
export {
  Cause,
  Checks,
  EventKind,
  Kind,
  LinkKind,
  Reason,
  Subject,
} from "../../bindings/github.com/pantafive/gitika/inbox/models.js";
export type {
  Effects as RuleThen,
  PeopleEffect,
  Rule,
  Verdict,
  When as RuleWhen,
} from "../../bindings/github.com/pantafive/gitika/rules/models.js";
export {
  AgentDelivery,
  InboxAction,
  PeopleOutcome,
} from "../../bindings/github.com/pantafive/gitika/rules/models.js";
export type { Preferences } from "../../bindings/github.com/pantafive/gitika/settings/models.js";
export { CodexDeliveryMode } from "../../bindings/github.com/pantafive/gitika/settings/models.js";
export { TopicType } from "../../bindings/github.com/pantafive/gitika/watch/models.js";

export enum Audience {
  AudiencePeople = "people",
  AudienceAgents = "agents",
  AudienceBoth = "both",
}
export type Reactions = {
  inbox: import("../../bindings/github.com/pantafive/gitika/rules/models.js").InboxAction;
  banner: boolean;
  mark_read: boolean;
};

import type { Session as WireSession } from "../../bindings/github.com/pantafive/gitika/agentdelivery/models.js";
import type {
  Remark,
  RemarkGist,
  Discussion as WireDiscussion,
  OpenThread as WireOpenThread,
  Thread as WireThread,
  Unanswered as WireUnanswered,
} from "../../bindings/github.com/pantafive/gitika/conversation/models.js";
import type {
  AddedAccount,
  AgentProblem,
  Failure,
  GitHubCLIAccount,
  Item,
  NewAccount,
  AccountStatus as WireAccountStatus,
  AgentsStatus as WireAgents,
  Departure as WireDeparture,
  HistoryPage as WireHistoryPage,
  SignInStatus as WireSignInStatus,
  State as WireState,
  UpdateStatus as WireUpdateStatus,
} from "../../bindings/github.com/pantafive/gitika/desktop/models.js";
import type {
  AccountID,
  Kind as ForgeName,
} from "../../bindings/github.com/pantafive/gitika/forge/models.js";
import type { Subject } from "../../bindings/github.com/pantafive/gitika/inbox/models.js";
import type { Rule } from "../../bindings/github.com/pantafive/gitika/rules/models.js";
import type { PreferencesPatch as WirePreferencesPatch } from "../../bindings/github.com/pantafive/gitika/settings/models.js";
import type {
  Reference,
  WatchedTopic as WireTopic,
} from "../../bindings/github.com/pantafive/gitika/watch/models.js";

const inboxChanged = "inbox:changed";

export type PreferencesPatch = {
  [Field in keyof WirePreferencesPatch]?: NonNullable<WirePreferencesPatch[Field]>;
};

export type WatchedTopic = Omit<WireTopic, "closingIssues"> & { closingIssues: Reference[] };
export type AgentSession = Omit<WireSession, "topics" | "authorWatches"> & {
  topics: WatchedTopic[];
  authorWatches: import("../../bindings/github.com/pantafive/gitika/watch/models.js").AuthorWatch[];
};

export type AccountStatus = Omit<
  WireAccountStatus,
  "error" | "conversationsError" | "workError" | "historyError"
> & {
  error?: string;
  // The forge rejected or expired a sign-in in any of the account's refreshes; signing in again recovers it.
  needsSignIn?: boolean;
  conversationsError?: string;
  workError?: string;
  historyError?: string;
};
const signInCodes = new Set([
  FailureCode.FailureTokenRejected,
  FailureCode.FailureSignInExpired,
  FailureCode.FailureTokenScope,
]);
// error is the whole diagnostic for Problems; guidance is the application's own advice in it, shown in the form.
export type SignInStatus = Omit<WireSignInStatus, "error"> & { error?: string; guidance?: string };
// The window shows only the API budget and Claude Code's setup; sessions and their errors are for agents over MCP.
export type AgentsStatus = Omit<WireAgents, "sessions" | "errors" | "watchedCount">;
export type Unanswered = Omit<WireUnanswered, "remarks"> & { remarks: RemarkGist[] };
export type Discussion = Omit<WireDiscussion, "unanswered" | "notifications"> & {
  unanswered: Unanswered[];
  notifications: string[];
};

export type OpenThread = Omit<WireOpenThread, "thread"> & {
  thread: Omit<WireThread, "comments"> & { comments: Remark[] };
};

export type State = Omit<
  { [Field in keyof WireState]: NonNullable<WireState[Field]> },
  | "agents"
  | "accounts"
  | "signIn"
  | "discussions"
  | "threads"
  | "work"
  | "departures"
  | "language"
  | "agentProblems"
  | "update"
> & {
  update: UpdateStatus;
  agentProblems: AgentProblem[];
  agents: AgentsStatus;
  accounts: AccountStatus[];
  signIn: SignInStatus;
  discussions: Discussion[];
  threads: OpenThread[];
  work: WorkItem[];
  departures: Departure[];
  language: string;
};

// error is the whole diagnostic for Problems; the interface says only that the update failed.
export type UpdateStatus = Omit<WireUpdateStatus, "error"> & { error?: string };

export type HistoryCursors = Record<AccountID, string>;

export type HistoryPage = Omit<WireHistoryPage, "items" | "next" | "errors" | "details"> & {
  items: Item[];
  next: HistoryCursors;
  errors: Record<AccountID, string>;
  details?: HistoryCursors;
};

function present(
  map: { [key: string]: string | undefined } | null | undefined,
): Record<string, string> {
  return Object.fromEntries(
    Object.entries(map ?? {}).filter((entry): entry is [string, string] => Boolean(entry[1])),
  );
}

function failuresOf(map: WireHistoryPage["errors"]): Record<AccountID, string> {
  return Object.fromEntries(
    Object.entries(map ?? {}).flatMap(([account, failure]) =>
      failure ? [[account, failureText(failure)]] : [],
    ),
  );
}

export const noAgents: AgentsStatus = {
  hourlyLimit: 5000,
  serverCommand: "",
  hookSettings: "",
  claudeCode: { isInstalled: false, isConnected: false, isHookInstalled: false },
  codex: { isInstalled: false, isConnected: false, isHookInstalled: false, needsHookReview: false },
  codexServerCommand: "",
  codexHookSettings: "",
};

async function state(): Promise<State> {
  const wire = await Service.State();
  return {
    ...wire,
    accounts: (wire.accounts ?? []).map((account) => ({
      ...account,
      error: account.error ? failureText(account.error) : undefined,
      needsSignIn: [account.error, account.workError, account.conversationsError].some((failure) =>
        signInCodes.has(failure?.code ?? FailureCode.$zero),
      ),
      workError: account.workError ? failureText(account.workError) : undefined,
      conversationsError: account.conversationsError
        ? failureText(account.conversationsError)
        : undefined,
      historyError: account.historyError ? failureText(account.historyError) : undefined,
    })),
    signIn: {
      ...wire.signIn,
      error: wire.signIn.error ? failureText(wire.signIn.error) : undefined,
      guidance: wire.signIn.error ? adviceOf(wire.signIn.error, new Set()).join("\n") : undefined,
    },
    update: {
      ...wire.update,
      error: wire.update.error ? failureText(wire.update.error) : undefined,
    },
    items: wire.items ?? [],
    work: (wire.work ?? []).map((item) => ({ ...item, reasons: item.reasons ?? [] })),
    threads: (wire.threads ?? []).map((thread) => ({
      ...thread,
      thread: { ...thread.thread, comments: thread.thread.comments ?? [] },
    })),
    cleared: wire.cleared ?? [],
    departures: (wire.departures ?? []).map((departure) => ({
      ...departure,
      item: { ...departure.item, reasons: departure.item.reasons ?? [] },
      reasons: departure.reasons ?? [],
    })),
    discussions: (wire.discussions ?? []).map((discussion) => ({
      ...discussion,
      notifications: discussion.notifications ?? [],
      unanswered: (discussion.unanswered ?? []).map((waiting) => ({
        ...waiting,
        remarks: waiting.remarks ?? [],
      })),
    })),
    agentProblems: wire.agentProblems ?? [],
    rules: wire.rules ?? [],
    ruleMatches: wire.ruleMatches ?? {},
    signInForges: wire.signInForges ?? [],
    agents: wire.agents,
  };
}

export interface Backend {
  state(): Promise<State>;
  addAccount(input: NewAccount): Promise<AddedAccount>;
  startSignIn(forge: ForgeName): Promise<void>;
  cancelSignIn(): Promise<void>;
  copy(text: string): Promise<void>;
  removeAccount(id: AccountID): Promise<void>;
  saveRules(revision: number, rules: Rule[]): Promise<void>;
  openRulesFile(): Promise<void>;
  connectClaudeCode(): Promise<void>;
  disconnectClaudeCode(): Promise<void>;
  refreshClaudeCode(): Promise<void>;
  retryClaudeCode(): Promise<void>;
  dismissAgentProblem(client: string, session: string): Promise<void>;
  connectCodex(): Promise<void>;
  disconnectCodex(): Promise<void>;
  refreshCodex(): Promise<void>;
  retryCodex(): Promise<void>;
  history(cursors: HistoryCursors): Promise<HistoryPage>;
  historyDetails(cursors: HistoryCursors): Promise<HistoryPage>;
  updatePreferences(patch: PreferencesPatch): Promise<void>;
  setLaunchAtLogin(enabled: boolean): Promise<void>;
  skip(account: AccountID, repository: string, subject: Subject, number: number): Promise<void>;
  resolveThread(account: AccountID, threadId: string): Promise<void>;
  approve(account: AccountID, repository: string, number: number): Promise<void>;
  open(url: string): Promise<void>;
  refresh(): Promise<void>;
  openNotificationSettings(): Promise<void>;
  gitHubCLIAccounts(): Promise<GitHubCLIAccount[]>;
  addGitHubCLIAccount(host: string, login: string): Promise<void>;
  installUpdate(): Promise<void>;
  hide(): Promise<void>;
  quit(): Promise<void>;
  onChange(listener: () => void): () => void;
}

const wails: Backend = {
  state,
  addAccount: (input) => Service.AddAccount(input),
  startSignIn: (forge) => Service.StartSignIn(forge),
  cancelSignIn: () => Service.CancelSignIn(),
  copy: (text) => Clipboard.SetText(text),
  removeAccount: (id) => Service.RemoveAccount(id),
  saveRules: (revision, rules) => Service.SaveRules(revision, JSON.stringify(rules)),
  openRulesFile: () => Service.OpenRulesFile(),
  connectClaudeCode: () => Service.ConnectClaudeCode(),
  disconnectClaudeCode: () => Service.DisconnectClaudeCode(),
  refreshClaudeCode: () => Service.RefreshClaudeCode(),
  retryClaudeCode: () => Service.RetryClaudeCode(),
  dismissAgentProblem: (client, session) => Service.DismissAgentProblem(client, session),
  connectCodex: () => Service.ConnectCodex(),
  disconnectCodex: () => Service.DisconnectCodex(),
  refreshCodex: () => Service.RefreshCodex(),
  retryCodex: () => Service.RetryCodex(),
  history: async (cursors) => {
    const page = await Service.History(cursors);
    // Empty is a valid first-page retry cursor; do not drop a failed account.
    const next = Object.fromEntries(
      Object.entries(page.next ?? {}).filter(
        (entry): entry is [string, string] => typeof entry[1] === "string",
      ),
    );
    return {
      items: page.items ?? [],
      next,
      errors: failuresOf(page.errors),
      details: present(page.details),
    };
  },
  historyDetails: async (cursors) => {
    const page = await Service.HistoryDetails(cursors);
    return { items: page.items ?? [], next: {}, errors: failuresOf(page.errors) };
  },
  updatePreferences: (patch) => Service.UpdatePreferences(patch),
  setLaunchAtLogin: (enabled) => Service.SetLaunchAtLogin(enabled),
  skip: (account, repository, subject, number) =>
    Service.Skip(account, repository, subject, number),
  resolveThread: (account, threadId) => Service.ResolveThread(account, threadId),
  approve: (account, repository, number) => Service.Approve(account, repository, number),
  open: (url) => Service.Open(url),
  refresh: () => Service.Refresh(),
  openNotificationSettings: () => Service.OpenNotificationSettings(),
  gitHubCLIAccounts: async () => (await Service.GitHubCLIAccounts()) ?? [],
  addGitHubCLIAccount: (host, login) => Service.AddGitHubCLIAccount(host, login),
  installUpdate: () => Service.InstallUpdate(),
  hide: () => Window.Hide(),
  quit: () => Application.Quit(),
  onChange: (listener) => Events.On(inboxChanged, () => listener()),
};

export async function connect(): Promise<Backend> {
  if (import.meta.env.MODE !== "demo") {
    return wails;
  }
  const [{ DemoBackend }, { default: content }] = await Promise.all([
    import("./demo"),
    import("$demo-content"),
  ]);
  return new DemoBackend(content, new Date(), new URLSearchParams(location.search).getAll("demo"));
}

const failureKeys: ReadonlyMap<string, Key> = new Map(
  Object.entries({
    token_rejected: "error.token_rejected",
    token_empty: "error.token_empty",
    token_scope: "error.token_scope",
    server_url: "error.server_url",
    server_insecure: "error.server_insecure",
    duplicate_account: "error.duplicate_account",
    unknown_account: "error.unknown_account",
    unsupported_link: "error.unsupported_link",
    login_item_needs_approval: "error.login_item_needs_approval",
    sign_in_unavailable: "error.sign_in_unavailable",
    sign_in_expired: "error.sign_in_expired",
    rules_file_broken: "error.rules_file_broken",
    rules_changed: "error.rules_changed",
    approval_cleanup_failed: "error.approval_cleanup_failed",
    account_token_cleanup_failed: "error.account_token_cleanup_failed",
    no_keychain: "error.no_keychain",
    update_location: "error.update_location",
    update_failed: "error.update_failed",
  } satisfies Record<Exclude<NonNullable<Failure["code"]>, "">, Key>),
);

function failureText(failure: Failure | null | undefined): string {
  if (!failure) return "";
  const key = typeof failure.code === "string" ? failureKeys.get(failure.code) : undefined;
  const message = key ? t(key, { forge: failure.forge ?? "" }) : "";
  const detail = [failure.detail ?? "", ...(failure.causes ?? []).map(failureText)]
    .filter(Boolean)
    .join("\n");
  return withDetail(message, detail);
}

function withDetail(message: string, detail: string): string {
  return message && detail ? `${message.replace(/\.$/, "")}: ${detail}` : message || detail;
}

// Wails causes are untrusted payloads, not generated model instances.
function causeText(
  cause: unknown,
  ancestors: Set<object>,
): { text: string; hasGuidance: boolean } | undefined {
  if (typeof cause !== "object" || cause === null || Array.isArray(cause)) return undefined;
  if (ancestors.has(cause)) return undefined;
  if ("code" in cause && typeof cause.code !== "string") return undefined;
  const code = "code" in cause ? cause.code : "";
  const key = typeof code === "string" ? failureKeys.get(code) : undefined;
  if (code && !key) return undefined;
  if ("detail" in cause && typeof cause.detail !== "string") return undefined;
  if ("forge" in cause && typeof cause.forge !== "string") return undefined;
  if ("causes" in cause && !Array.isArray(cause.causes)) return undefined;
  const children: unknown[] = "causes" in cause && Array.isArray(cause.causes) ? cause.causes : [];
  const detail = "detail" in cause && typeof cause.detail === "string" ? cause.detail : "";
  if (!key && !detail && children.length === 0) return undefined;

  ancestors.add(cause);
  const nested = Array.from(children, (child) => causeText(child, ancestors));
  ancestors.delete(cause);
  if (nested.some((child) => child === undefined)) return undefined;
  const details = [detail, ...nested.map((child) => child?.text ?? "")].filter(Boolean).join("\n");
  const message = key ? t(key, { forge: "forge" in cause ? String(cause.forge) : "" }) : "";
  return {
    text: withDetail(message, details),
    hasGuidance: Boolean(key) || nested.some((child) => child?.hasGuidance),
  };
}

// guidanceOf is the application's own advice an error carries, without diagnostics; empty when it carries none.
export function guidanceOf(error: unknown): string {
  if (typeof error !== "object" || error === null || !("cause" in error)) return "";
  const causes: unknown[] = Array.isArray(error.cause) ? error.cause : [error.cause];
  return causes.flatMap((cause) => adviceOf(cause, new Set())).join("\n");
}

function adviceOf(cause: unknown, seen: Set<object>): string[] {
  if (typeof cause !== "object" || cause === null || seen.has(cause)) return [];
  seen.add(cause);
  const code = "code" in cause && typeof cause.code === "string" ? cause.code : "";
  const key = failureKeys.get(code);
  const own = key ? [t(key, { forge: "forge" in cause ? String(cause.forge) : "" })] : [];
  const children: unknown[] = "causes" in cause && Array.isArray(cause.causes) ? cause.causes : [];
  return [...own, ...children.flatMap((child) => adviceOf(child, seen))];
}

export function describeError(error: unknown): string {
  if (typeof error === "object" && error !== null && "cause" in error) {
    const causes: unknown[] = Array.isArray(error.cause) ? error.cause : [error.cause];
    const messages = Array.from(causes, (cause) => causeText(cause, new Set()));
    if (
      messages.length > 0 &&
      messages.every((message) => message !== undefined) &&
      messages.some((message) => message?.hasGuidance)
    ) {
      return messages.map((message) => message?.text ?? "").join("\n");
    }
  }
  if (error instanceof Error) {
    return error.message;
  }
  if (typeof error === "object" && error !== null && "message" in error) {
    return String(error.message);
  }
  return String(error);
}
