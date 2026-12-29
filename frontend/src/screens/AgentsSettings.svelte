<script lang="ts">
  import { Check, ChevronRight, Copy } from "@lucide/svelte";
  import {
    type Client,
    clientName,
    clients,
    type IntegrationAction,
    integrationOf,
  } from "../lib/agents";
  import { CodexDeliveryMode, type Preferences } from "../lib/api";
  import { t } from "../lib/i18n";
  import { useStore } from "../lib/store.svelte";
  import HelpPopover from "../ui/HelpPopover.svelte";

  type Channel = NonNullable<Preferences["codexDeliveryChannel"]>;

  const store = useStore();
  const watchCommand = "/mcp__gitika__watch";
  // Below this share of the hourly GitHub API budget, watched topics may stop updating.
  const lowBudget = 0.1;
  const channelOf = {
    "claude-code": "claudeDeliveryChannel",
    codex: "codexDeliveryChannel",
  } as const;

  let advanced: Partial<Record<Client, boolean>> = $state({});
  let running: Partial<Record<Client, boolean>> = $state({});
  let copied = $state("");

  let agents = $derived(store.state.agents);
  // Each client's manual setup: what to register and where its hooks go.
  let manual = $derived({
    "claude-code": {
      server: agents.serverCommand,
      hooks: agents.hookSettings,
      hooksFile: "~/.claude/settings.json",
      otherCopy: agents.claudeCode.registeredCommand,
    },
    codex: {
      server: agents.codexServerCommand,
      hooks: agents.codexHookSettings,
      hooksFile: "~/.codex/hooks.json",
      otherCopy: agents.codex.registeredCommand,
    },
  });
  let isBudgetLow = $derived(
    agents.remaining != null && agents.remaining < agents.hourlyLimit * lowBudget,
  );

  async function run(client: Client, action: IntegrationAction) {
    running[client] = true;
    try {
      await store.runIntegration(client, action);
    } catch {
      // Go keeps a failed action in the client's status, which shows Failed and lists the error in Problems.
    } finally {
      running[client] = false;
    }
  }

  async function save(client: Client, patch: Parameters<typeof store.updatePreferences>[0]) {
    try {
      await store.updatePreferences(patch);
    } catch (failure) {
      store.report(clientName(client), failure);
    }
  }

  // Paths wrap after a slash or a space, never inside a word; each token is a flex item so markup whitespace is ignored.
  function breakPoints(command: string): string[] {
    return command.split(/(?<=[\s/])/);
  }

  function copy(text: string) {
    copied = text;
    store.copy(text).catch(() => {
      copied = "";
    });
  }
</script>

{#snippet copyButton(text: string, label: string)}
  <button
    type="button"
    class="icon-button"
    aria-label={label}
    title={t("common.copy")}
    onclick={() => copy(text)}
  >
    {#if copied === text}
      <Check size={16} />
    {:else}
      <Copy size={16} />
    {/if}
  </button>
{/snippet}

{#snippet setupHelp(client: Client)}
  {@const setup = manual[client]}
  {#if client === "claude-code"}
    <p>{t("agents.connect.hint")}</p>
    <p>{t("agents.connected.hint")}</p>
    <p>{t("agents.watch.before")} <code>{watchCommand}</code> {t("agents.watch.after")}</p>
  {:else}
    <p>{t("agents.codex.connect.hint")}</p>
    <p>{t("agents.codex.review.hint")}</p>
    {#if !agents.codex.isInstalled}
      <p>{t("agents.codex.integration.cliMissingHint")}</p>
    {/if}
  {/if}
  {#if setup.otherCopy}
    <p>{t("agents.otherCopy")} <code>{setup.otherCopy}</code></p>
  {/if}
  {#if setup.server}
    <h3>{t("agents.manual")}</h3>
    <div class="setup">
      <p>{t("agents.manual.server")}</p>
      <div class="command">
        <code>
          {#each breakPoints(setup.server) as token, index (index)}
            <span>{token}</span>
          {/each}
        </code>
        {@render copyButton(setup.server, t("agents.manual.server.copy"))}
      </div>
      {#if setup.hooks}
        <p>{t("agents.hook")} <code>{setup.hooksFile}</code>{t("agents.hook.end")}</p>
        <div class="command">
          <pre>{setup.hooks}</pre>
          {@render copyButton(setup.hooks, t("agents.manual.hook.copy"))}
        </div>
      {/if}
    </div>
  {/if}
{/snippet}

{#snippet deliveryHelp(client: Client)}
  <p>{t(client === "codex" ? "agents.codex.channel.hint" : "agents.claude.channel.hint")}</p>
  <p>{t("agents.delivery.help.change")}</p>
  <h3>{t("rule.outcome.visible")}</h3>
  <p>{t("agents.delivery.help.visible")}</p>
  <h3>{t("rule.outcome.agentHidden")}</h3>
  <p>
    {t(
      client === "codex"
        ? "agents.codex.delivery.help.hidden"
        : "agents.claude.delivery.help.hidden",
    )}
  </p>
{/snippet}

<section aria-labelledby="agents-heading">
  <div class="section-heading">
    <h2 id="agents-heading">{t("settings.agents")}</h2>
  </div>
  {#if isBudgetLow}
    <p class="warning" role="status">
      {t("settings.agents.budgetLow", { remaining: agents.remaining ?? 0 })}
    </p>
  {/if}
  <ul class="group">
    {#each clients as client (client)}
      {@const integration = integrationOf(store.state, client, store.isLoaded)}
      {@const isAdvanced = advanced[client] === true}
      {@const channel = store.state.preferences[channelOf[client]] || "visible"}
      <li class="agent">
        <div class="row">
          <span class="name">{clientName(client)}</span>
          <HelpPopover title={t("common.help", { subject: clientName(client) })}>
            {@render setupHelp(client)}
          </HelpPopover>
          <span class="status" class:failed={integration.status === "failed"}>
            {t(`settings.agents.status.${integration.status}`)}
          </span>
          {#if integration.action}
            {@const action = integration.action}
            <button
              type="button"
              class="button"
              disabled={running[client] === true}
              onclick={() => void run(client, action)}
            >
              {t(`settings.agents.action.${action}`)}
            </button>
          {/if}
        </div>
        <button
          type="button"
          class="disclosure"
          aria-expanded={isAdvanced}
          aria-label={t("settings.agents.advanced.label", { client: clientName(client) })}
          onclick={() => (advanced[client] = !isAdvanced)}
        >
          <span class="chevron" class:expanded={isAdvanced}><ChevronRight size={12} /></span>
          {t("settings.agents.advanced")}
        </button>
        {#if isAdvanced}
          <div class="option">
            <label for={`${client}-channel`}>{t("agents.codex.channel")}</label>
            <HelpPopover title={t("agents.delivery.help", { client: clientName(client) })}>
              {@render deliveryHelp(client)}
            </HelpPopover>
            <select
              id={`${client}-channel`}
              value={channel}
              onchange={(event) =>
                void save(client, { [channelOf[client]]: event.currentTarget.value as Channel })}
            >
              <option value="visible">{t("rule.outcome.visible")}</option>
              <option value="hidden">{t("rule.outcome.agentHidden")}</option>
            </select>
          </div>
          {#if client === "codex"}
            <div class="option">
              <label for="codex-delivery-mode">{t("agents.codex.delivery")}</label>
              <HelpPopover title={t("agents.codex.delivery.help")}>
                <p>{t("agents.codex.delivery.hint")}</p>
                <p>{t("agents.codex.delivery.reconnect")}</p>
              </HelpPopover>
              <select
                id="codex-delivery-mode"
                value={store.state.preferences.codexDeliveryMode ||
                  CodexDeliveryMode.CodexDeliveryMessage}
                onchange={(event) =>
                  void save(client, {
                    codexDeliveryMode: event.currentTarget.value as CodexDeliveryMode,
                  })}
              >
                <option value={CodexDeliveryMode.CodexDeliveryMessage}>
                  {t("agents.codex.delivery.message")}
                </option>
                <option value={CodexDeliveryMode.CodexDeliveryCompact}>
                  {t("agents.codex.delivery.compact")}
                </option>
              </select>
            </div>
          {/if}
        {/if}
      </li>
    {/each}
  </ul>
</section>

<style>
  .warning {
    margin: 0 14px 8px;
    color: var(--accent-text);
    font: var(--type-secondary);
  }

  .agent {
    padding: var(--setting-padding-block) var(--setting-padding-inline);
  }

  .row,
  .option {
    display: flex;
    align-items: center;
    gap: 6px;
    min-height: var(--control-height);
  }

  .name {
    font: var(--type-callout);
    font-weight: 500;
  }

  .status {
    margin-left: auto;
    color: var(--label-secondary);
    font: var(--type-secondary);
    white-space: nowrap;
  }

  .status.failed {
    color: var(--red);
  }

  .disclosure {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    margin-top: 2px;
    padding: 2px 0;
    border: 0;
    background: none;
    color: var(--label-secondary);
    font: var(--type-secondary);
  }

  .chevron {
    display: inline-flex;
    transition: transform 150ms ease;
  }

  .chevron.expanded {
    transform: rotate(90deg);
  }

  select {
    height: var(--control-height);
    padding: 0 6px;
    border: 0;
    border-radius: 6px;
    background: var(--control);
    box-shadow: var(--shadow);
    font: var(--type-callout);
  }

  .option select {
    margin-left: auto;
  }

  option:disabled {
    color: var(--label-tertiary);
  }

  code {
    color: var(--label-secondary);
    font: var(--type-secondary);
    font-family: var(--mono);
  }

  pre {
    flex: 1;
    min-width: 0;
    margin: 0;
    padding-top: 5px;
    color: var(--label);
    font: var(--type-secondary);
    font-family: var(--mono);
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    user-select: all;
    -webkit-user-select: all;
  }

  .setup p {
    margin: 10px 0 6px;
  }

  .command {
    display: flex;
    align-items: flex-start;
    gap: 6px;
    padding: 8px 6px 8px 10px;
    border-radius: 8px;
    background: var(--fill);
  }

  .command code {
    display: flex;
    flex: 1;
    flex-wrap: wrap;
    min-width: 0;
    padding-top: 5px;
    color: var(--label);
    user-select: all;
    -webkit-user-select: all;
  }

  .command code span {
    white-space: pre;
  }
</style>
