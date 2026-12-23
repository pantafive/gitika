// The demo content a fresh clone renders: one GitHub account and nothing else. GITIKA_DEMO_CONTENT
// replaces it with a module of the same shape, which imports the engine's types through `@gitika/*`.
import { type Account, CodexDeliveryMode, Forge } from "@gitika/api";
import { accountStatus, type DemoContent } from "@gitika/demo-content";

const account: Account = {
  id: "github:api.github.com:jane-doe",
  forge: Forge.GitHub,
  baseUrl: "https://api.github.com",
  login: "jane-doe",
};

export default {
  world: (now) => {
    const syncedAt = new Date(now).toISOString();
    return {
      accounts: [
        accountStatus(account, {
          syncedAt,
          isSyncing: false,
          workSyncedAt: syncedAt,
          conversationsSyncedAt: syncedAt,
        }),
      ],
      notifications: [],
      readNotifications: [],
      cleared: [],
      departures: [],
      work: [],
      discussions: [],
      threads: [],
      agentSessions: [],
      rules: [],
      ruleMatches: {},
      rulesFile: { path: "~/.config/gitika/rules.yaml", error: "" },
      preferences: {
        systemNotifications: true,
        codexDeliveryMode: CodexDeliveryMode.CodexDeliveryMessage,
      },
      claudeCode: { isInstalled: true, isConnected: false },
      codex: {
        isInstalled: true,
        isConnected: false,
        isHookInstalled: false,
        needsHookReview: false,
      },
      failures: {},
      agentSetup: {
        claudeServerCommand: "",
        claudeHookSettings: "",
        codexServerCommand: "",
        codexHookSettings: "",
      },
      agentBudget: 5000,
      gitHubCLILogins: [],
      signIn: { userCode: "ABCD-EFGH", login: "demo-user" },
      history: { pageSize: 12, errors: {}, isEmpty: false },
      update: { isInstalling: false },
      notificationsBlocked: false,
      isLoading: false,
      refresh: { error: "", passesChecks: false },
      resolveThreadError: "",
    };
  },
  scenarios: {},
} satisfies DemoContent;
