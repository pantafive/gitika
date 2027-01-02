// Only type imports from api: tests run this file under plain Node, which cannot load the generated bindings' enums.
import type { State } from "./api";
import { type Key, t } from "./i18n.ts";

// Settings lists the clients in this order; the same order picks the label of a card several clients watch.
export const clients = ["claude-code", "codex"] as const;
export type Client = (typeof clients)[number];

export type IntegrationStatus =
  | "checking"
  | "connected"
  | "needsApproval"
  | "notConnected"
  | "update"
  | "notInstalled"
  | "failed";
export type IntegrationAction = "connect" | "disconnect" | "update" | "retry";

export interface Integration {
  status: IntegrationStatus;
  action?: IntegrationAction;
  error?: string;
}

// A client's setup as Go reports it for Claude Code and Codex alike.
interface Setup {
  isInstalled: boolean;
  isConnected: boolean;
  needsHookReview?: boolean;
  registeredCommand?: string;
  isPartlyConnected?: boolean;
  error?: string;
}

// integrationOf is one client's row in Settings: a status word and at most one action.
export function integrationOf(state: State, client: Client, isLoaded: boolean): Integration {
  if (!isLoaded) {
    return { status: "checking" };
  }
  const setup: Setup = client === "codex" ? state.agents.codex : state.agents.claudeCode;
  if (setup.error) {
    return { status: "failed", action: "retry", error: setup.error };
  }
  if (setup.isConnected) {
    return { status: setup.needsHookReview ? "needsApproval" : "connected", action: "disconnect" };
  }
  if (setup.registeredCommand || setup.isPartlyConnected) {
    return { status: "update", action: "update" };
  }
  if (!setup.isInstalled) {
    return { status: "notInstalled" };
  }
  return { status: "notConnected", action: "connect" };
}

// recoveryOf is the client's own action a session problem line offers: anything but Disconnect.
export function recoveryOf(integration: Integration): IntegrationAction | undefined {
  return integration.action === "disconnect" ? undefined : integration.action;
}

// problemRecoveryOf is the action a Needs you line offers for a session's failure: its client's own action.
export function problemRecoveryOf(
  problem: { client: string },
  integration: (client: Client) => Integration,
): IntegrationAction | undefined {
  return isClient(problem.client) ? recoveryOf(integration(problem.client)) : undefined;
}

export const isClient = (client: string): client is Client =>
  (clients as readonly string[]).includes(client);

const names: Record<Client, Key> = {
  "claude-code": "agents.claude.title",
  codex: "agents.codex.title",
};

export const clientName = (client: string): string =>
  isClient(client) ? t(names[client]) : client;
