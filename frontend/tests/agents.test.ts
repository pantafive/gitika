import assert from "node:assert/strict";
import { test } from "node:test";
import { integrationOf, problemRecoveryOf, recoveryOf } from "../src/lib/agents.ts";
import type { State } from "../src/lib/api.ts";

const connected = {
  isInstalled: true,
  isConnected: true,
  isHookInstalled: true,
  needsHookReview: false,
};

type Setup = Partial<typeof connected> & { registeredCommand?: string; error?: string };

function stateWith(codex: Setup, claude: Setup = {}): State {
  return {
    agents: {
      codex: { ...connected, ...codex },
      claudeCode: { isInstalled: true, isConnected: false, isHookInstalled: false, ...claude },
    },
  } as unknown as State;
}

test("a client row shows one status word and at most one action", () => {
  const cases: [Setup, string, string | undefined][] = [
    [{}, "connected", "disconnect"],
    [{ needsHookReview: true }, "needsApproval", "disconnect"],
    [
      { isConnected: false, registeredCommand: "/Applications/Old.app/gitika mcp" },
      "update",
      "update",
    ],
    [{ isConnected: false, isPartlyConnected: true }, "update", "update"],
    [{ isConnected: false, isHookInstalled: false }, "notConnected", "connect"],
    [{ isConnected: false, isInstalled: false }, "notInstalled", undefined],
    [{ error: "Codex could not register Gitika." }, "failed", "retry"],
  ];
  for (const [codex, status, action] of cases) {
    const integration = integrationOf(stateWith(codex), "codex", true);
    assert.deepEqual(
      [integration.status, integration.action],
      [status, action],
      JSON.stringify(codex),
    );
  }
});

test("Claude Code registered with another executable needs an update", () => {
  const state = stateWith({}, { registeredCommand: "/Applications/Old.app/gitika mcp" });
  assert.equal(integrationOf(state, "claude-code", true).status, "update");
  assert.equal(integrationOf(state, "claude-code", false).status, "checking");
});

test("a session failure offers its client's action unless it is Disconnect", () => {
  const stale = stateWith({
    isConnected: false,
    registeredCommand: "/Applications/Old.app/gitika mcp",
  });
  assert.equal(recoveryOf(integrationOf(stateWith({}), "codex", true)), undefined);
  assert.equal(recoveryOf(integrationOf(stale, "codex", true)), "update");
  const integration = (client: Parameters<typeof integrationOf>[1]) =>
    integrationOf(stale, client, true);
  assert.equal(problemRecoveryOf({ client: "codex" }, integration), "update");
  assert.equal(problemRecoveryOf({ client: "unknown" }, integration), undefined);
});
