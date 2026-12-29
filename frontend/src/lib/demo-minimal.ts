// The demo content a fresh clone renders: one GitHub account and nothing else. GITIKA_DEMO_CONTENT
// replaces it with a module of the same shape, which imports the engine's types through `@gitika/*`.
import { type Account, CodexDeliveryMode, Forge } from "@gitika/api";
import { accountStatus, type DemoContent } from "@gitika/demo-content";

const gitlabAccount: Account = {
  id: "gitlab:gitlab.example.com:jdoe",
  forge: Forge.GitLab,
  baseUrl: "https://gitlab.example.com/api/v4",
  login: "jdoe",
};

// drawnPhoto is a face on a colour, the base64 PNG the app would send.
function drawnPhoto(background: string, hair: string): string {
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = 64;
  const context = canvas.getContext("2d");
  if (!context) {
    return "";
  }
  context.fillStyle = background;
  context.fillRect(0, 0, 64, 64);
  for (const [color, x, y, radius] of [
    [hair, 32, 25, 17],
    ["#3d5a80", 32, 68, 23],
    ["#f2c9a1", 32, 29, 13],
  ] as const) {
    context.fillStyle = color;
    context.beginPath();
    context.arc(x, y, radius, 0, 2 * Math.PI);
    context.fill();
  }
  return canvas.toDataURL("image/png").split(",")[1] ?? "";
}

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
  scenarios: {
    // Both services, each with a profile photo and without one.
    photos: (world, now) => {
      const status = { syncedAt: new Date(now).toISOString(), isSyncing: false };
      const maryOnGitHub = {
        ...account,
        id: "github:api.github.com:mary-major",
        login: "mary-major",
      };
      const maryOnGitLab = {
        ...gitlabAccount,
        id: "gitlab:gitlab.example.com:mmajor",
        login: "mmajor",
      };
      world.accounts = [
        accountStatus(account, { ...status, photo: drawnPhoto("#ffd166", "#5b3a29") }),
        accountStatus(gitlabAccount, { ...status, photo: drawnPhoto("#8ecae6", "#22223b") }),
        accountStatus(maryOnGitHub, status),
        accountStatus(maryOnGitLab, status),
      ];
    },
  },
} satisfies DemoContent;
