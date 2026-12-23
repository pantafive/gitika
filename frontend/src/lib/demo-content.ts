// The contract between the demo backend and the content that fills it. The engine in demo.ts only behaves;
// a content module, resolved through the `$demo-content` alias, says what the screens show.
import type { Client } from "./agents";
import {
  type Account,
  type AccountID,
  type AccountStatus,
  type AgentSession,
  type Capabilities,
  type Cause,
  type CodexStatus,
  type Departure,
  type Discussion,
  Forge,
  type Notification,
  type OpenThread,
  type Preferences,
  type Rule,
  type UpdateStatus,
  type WorkItem,
} from "./api";
import { host } from "./vocabulary";

// Everything the demo backend starts from; afterwards only the backend's own behaviour changes it.
export interface DemoWorld {
  accounts: AccountStatus[];
  notifications: Notification[];
  // Read or done notifications, which only the history shows.
  readNotifications: Notification[];
  cleared: { notification: Notification; cause: Cause }[];
  departures: Departure[];
  work: WorkItem[];
  discussions: Discussion[];
  threads: OpenThread[];
  agentSessions: AgentSession[];
  rules: Rule[];
  // How many events each rule decided this week, by rule name.
  ruleMatches: Record<string, number>;
  rulesFile: { path: string; error: string };
  preferences: Preferences;
  claudeCode: { isInstalled: boolean; isConnected: boolean; registeredCommand?: string };
  codex: CodexStatus;
  // A client's failed connect, which its retry repeats.
  failures: Partial<Record<Client, string>>;
  // What Settings shows for connecting each agent by hand.
  agentSetup: {
    claudeServerCommand: string;
    claudeHookSettings: string;
    codexServerCommand: string;
    codexHookSettings: string;
  };
  // The hourly forge budget left while agents watch anything.
  agentBudget: number;
  gitHubCLILogins: { host: string; login: string }[];
  // The code a device sign-in shows and the login a sign-in or a token adds.
  signIn: { userCode: string; login: string };
  history: {
    pageSize: number;
    errors: Record<AccountID, string>;
    isEmpty: boolean;
    // From this request on, counting from 1, history never answers, or fails with the error.
    outage?: { from: number; error?: string };
  };
  update: UpdateStatus;
  notificationsBlocked: boolean;
  // Startup reads the language and then waits forever.
  isLoading: boolean;
  // A refresh fails to start with error; with passesChecks it finds every failed check passing.
  refresh: { error: string; passesChecks: boolean };
  resolveThreadError: string;
}

// A change to the world that a `?demo=<name>` URL parameter selects.
export type Scenario = (world: DemoWorld, now: number) => void;

// A content module's default export.
export interface DemoContent {
  // The world at now, in milliseconds, before any scenario.
  world(now: number): DemoWorld;
  // Applied in the order listed here, whatever the order in the URL.
  scenarios: Record<string, Scenario>;
}

// Mirrors forge.Account.Address: login@host, lowercased, with the web host of github.com.
function addressOf(account: Account): string {
  return `${account.login}@${host(account)}`.toLowerCase();
}

function capabilities(forge: Forge): Capabilities {
  const isGitHub = forge === Forge.GitHub;
  return {
    hasReadState: isGitHub,
    hasHistory: true,
    hasConversations: isGitHub,
  };
}

export function accountStatus(
  account: Account,
  status: Omit<AccountStatus, "account" | "address" | "capabilities" | "conversationsSyncedAt"> & {
    conversationsSyncedAt?: string;
  },
): AccountStatus {
  return {
    account,
    address: addressOf(account),
    capabilities: capabilities(account.forge),
    conversationsSyncedAt: "",
    ...status,
  };
}
