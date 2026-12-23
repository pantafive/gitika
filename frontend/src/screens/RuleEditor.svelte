<script lang="ts">
  import { untrack } from "svelte";
  import { AgentDelivery, Audience, PeopleOutcome } from "../lib/api";
  import { type Key, t } from "../lib/i18n";
  import { type BotChoice, peopleOutcomeKeys, peopleOutcomes, type RuleDraft } from "../lib/rules";
  import {
    eventChoices,
    events,
    kindChoices,
    kinds,
    reasonChoices,
    reasons,
    subjectChoices,
    subjects,
  } from "../lib/vocabulary";
  import ChipInput from "../ui/ChipInput.svelte";
  import ChoiceChips from "../ui/ChoiceChips.svelte";
  import HelpPopover from "../ui/HelpPopover.svelte";
  import Segmented from "../ui/Segmented.svelte";
  import Sheet from "../ui/Sheet.svelte";
  import Switch from "../ui/Switch.svelte";
  import SwitchRow from "../ui/SwitchRow.svelte";

  let {
    rule = $bindable(),
    isNew,
    addresses,
    onsave,
    ondelete,
    onclose,
  }: {
    rule: RuleDraft;
    isNew: boolean;
    addresses: string[];
    onsave: () => Promise<string>;
    ondelete: () => Promise<string>;
    onclose: () => void;
  } = $props();

  let error = $state("");
  let isBusy = $state(false);

  const audienceOptions = [
    { value: Audience.AudiencePeople, label: t("rule.audience.people") },
    { value: Audience.AudienceAgents, label: t("rule.audience.agents") },
    { value: Audience.AudienceBoth, label: t("rule.audience.both") },
  ];

  const botOptions: { value: BotChoice; label: string }[] = [
    { value: "any", label: t("ruleEditor.bots.any") },
    { value: "only", label: t("ruleEditor.bots.only") },
    { value: "none", label: t("ruleEditor.bots.none") },
  ];

  const peopleOptions = peopleOutcomes.map((value) => ({
    value,
    label: t(peopleOutcomeKeys[value] ?? "rule.outcome.notify"),
  }));
  const agentOptions = [
    { value: AgentDelivery.AgentDefault, label: t("rule.outcome.default") },
    { value: AgentDelivery.AgentVisible, label: t("rule.outcome.visible") },
    { value: AgentDelivery.AgentHidden, label: t("rule.outcome.agentHidden") },
    { value: AgentDelivery.AgentSkip, label: t("rule.outcome.skip") },
  ];

  const peopleHints: Readonly<Record<string, Key>> = {
    [PeopleOutcome.PeopleShow]: "ruleEditor.outcome.show",
    [PeopleOutcome.PeopleQuiet]: "ruleEditor.outcome.quiet",
    [PeopleOutcome.PeopleHide]: "ruleEditor.outcome.hide",
  };
  let advancedCount = $derived(
    [
      rule.when.reason.length > 0,
      rule.when.event.length > 0,
      rule.when.kind.length > 0,
      rule.when.title !== "",
      rule.when.comment !== "",
    ].filter(Boolean).length,
  );
  let advancedOpen = $state(
    untrack(
      () =>
        rule.when.reason.length > 0 ||
        rule.when.event.length > 0 ||
        rule.when.kind.length > 0 ||
        rule.when.title !== "" ||
        rule.when.comment !== "",
    ),
  );

  function save(event: SubmitEvent) {
    event.preventDefault();
    void submit(onsave);
  }

  async function submit(operation: () => Promise<string>) {
    isBusy = true;
    error = await operation();
    isBusy = false;
    if (error === "") {
      onclose();
    }
  }
</script>

<Sheet title={isNew ? t("row.newRule") : t("ruleEditor.edit")} {onclose}>
  <form id="rule-form" onsubmit={save}>
    <div class="row">
      <label for="rule-name">{t("ruleEditor.name")}</label>
      <Switch bind:checked={rule.enabled} label={t("ruleEditor.enabled")} />
    </div>
    <input
      id="rule-name"
      class="text-field"
      bind:value={rule.name}
      placeholder={t("ruleEditor.name.placeholder")}
      autocomplete="off"
    >

    <h3 class="section">{t("ruleEditor.then")}</h3>
    <div class="help-label field-label">
      <span class="label">{t("ruleEditor.audience")}</span>
      <HelpPopover title={t("common.help", { subject: t("ruleEditor.audience") })}>
        <p>{t("ruleEditor.audience.hint")}</p>
      </HelpPopover>
    </div>
    <Segmented
      stretch
      label={t("ruleEditor.audience")}
      options={audienceOptions}
      bind:value={rule.audience}
    />

    {#if rule.audience !== Audience.AudienceAgents}
      <div class="help-label field-label">
        <span class="label">{t("ruleEditor.peopleOutcome")}</span>
        <HelpPopover title={t("common.help", { subject: t("ruleEditor.peopleOutcome") })}>
          <p>{t(peopleHints[rule.then.people.outcome] ?? "ruleEditor.outcome.show")}</p>
        </HelpPopover>
      </div>
      <Segmented
        stretch
        label={t("ruleEditor.peopleOutcome")}
        options={peopleOptions}
        bind:value={rule.then.people.outcome}
      />

      <div class="read-option">
        <SwitchRow bind:checked={rule.then.people.mark_read} label={t("ruleEditor.markRead")} />
      </div>
    {/if}
    {#if rule.audience !== Audience.AudiencePeople}
      <div class="help-label field-label">
        <label for="agent-outcome">{t("ruleEditor.agentDelivery")}</label>
        <HelpPopover title={t("common.help", { subject: t("ruleEditor.agentDelivery") })}>
          <p>
            {t(
              rule.then.agents === AgentDelivery.AgentSkip
                ? "ruleEditor.agentSkip.hint"
                : rule.then.agents === AgentDelivery.AgentHidden
                  ? "ruleEditor.agentHidden.hint"
                  : rule.then.agents === AgentDelivery.AgentVisible
                    ? "ruleEditor.agentVisible.hint"
                    : "ruleEditor.agentDefault.hint",
            )}
          </p>
        </HelpPopover>
      </div>
      <select id="agent-outcome" class="text-field" bind:value={rule.then.agents}>
        {#each agentOptions as option (option.value)}
          <option value={option.value}>
            {option.label}
          </option>
        {/each}
      </select>
    {/if}

    <div class="section help-label">
      <h3>{t("ruleEditor.when")}</h3>
      <HelpPopover title={t("common.help", { subject: t("ruleEditor.when") })}>
        <p>{t("ruleEditor.when.hint")}</p>
      </HelpPopover>
    </div>

    {#if addresses.length > 1}
      <span class="label">{t("ruleEditor.accounts")}</span>
      <ChoiceChips
        label={t("ruleEditor.accounts")}
        options={addresses.map((address) => ({ value: address, label: address }))}
        bind:selected={rule.when.account}
      />
    {/if}

    <div class="help-label field-label">
      <label for="rule-repositories">{t("ruleEditor.repositories")}</label>
      <HelpPopover title={t("common.help", { subject: t("ruleEditor.repositories") })}>
        {@render wildcardsHelp()}
      </HelpPopover>
    </div>
    <ChipInput
      id="rule-repositories"
      bind:values={rule.when.repository}
      placeholder={t("ruleEditor.repositories.placeholder")}
    />

    <div class="help-label field-label">
      <span class="label">{t("ruleEditor.bots")}</span>
      <HelpPopover title={t("common.help", { subject: t("ruleEditor.bots") })}>
        <p>{t("ruleEditor.bots.hint")}</p>
      </HelpPopover>
    </div>
    <Segmented
      stretch
      label={t("ruleEditor.bots")}
      options={botOptions}
      bind:value={rule.when.bot}
    />

    <div class="help-label field-label">
      <label for="rule-actors">{t("ruleEditor.actors")}</label>
      <HelpPopover title={t("common.help", { subject: t("ruleEditor.actors") })}>
        {@render wildcardsHelp()}
      </HelpPopover>
    </div>
    <ChipInput
      id="rule-actors"
      bind:values={rule.when.actor}
      placeholder={t("ruleEditor.actors.placeholder")}
    />

    <div class="help-label field-label">
      <label for="rule-authors">{t("ruleEditor.authors")}</label>
      <HelpPopover title={t("common.help", { subject: t("ruleEditor.authors") })}>
        <p>{t("ruleEditor.authors.hint")}</p>
      </HelpPopover>
    </div>
    <ChipInput
      id="rule-authors"
      bind:values={rule.when.author}
      placeholder={t("ruleEditor.authors.placeholder")}
    />

    <span class="label">{t("ruleEditor.kinds")}</span>
    <ChoiceChips
      label={t("ruleEditor.kinds")}
      options={subjectChoices.map((value) => ({ value, label: t(subjects[value].label) }))}
      bind:selected={rule.when.subject}
    />

    <details bind:open={advancedOpen}>
      <summary>{t("ruleEditor.advanced", { count: advancedCount })}</summary>
      <div class="advanced-fields">
        <span class="label">{t("ruleEditor.reasons")}</span>
        <ChoiceChips
          label={t("ruleEditor.reasons")}
          options={reasonChoices.map((value) => ({ value, label: t(reasons[value]) }))}
          bind:selected={rule.when.reason}
        />
        {#if rule.audience !== Audience.AudiencePeople && rule.when.reason.length > 0}
          <p class="hint">{t("ruleEditor.reasons.agentsHint")}</p>
        {/if}

        <span class="label">{t("ruleEditor.events")}</span>
        <ChoiceChips
          label={t("ruleEditor.events")}
          options={eventChoices.map((value) => ({ value, label: t(events[value]) }))}
          bind:selected={rule.when.event}
        />

        {#if rule.audience !== Audience.AudiencePeople || rule.when.kind.length > 0}
          <div class="help-label field-label">
            <span class="label">{t("ruleEditor.eventKinds")}</span>
            <HelpPopover title={t("common.help", { subject: t("ruleEditor.eventKinds") })}>
              <p>{t("ruleEditor.eventKinds.hint")}</p>
            </HelpPopover>
          </div>
          <ChoiceChips
            label={t("ruleEditor.eventKinds")}
            options={kindChoices.map((value) => ({ value, label: t(kinds[value]) }))}
            bind:selected={rule.when.kind}
          />
        {/if}

        <div class="help-label field-label">
          <label for="rule-title">{t("ruleEditor.title")}</label>
          <HelpPopover title={t("common.help", { subject: t("ruleEditor.title") })}>
            {@render patternsHelp()}
          </HelpPopover>
        </div>
        <input
          id="rule-title"
          class="text-field mono"
          bind:value={rule.when.title}
          placeholder="^chore\(deps\)"
          autocomplete="off"
          spellcheck="false"
        >

        <div class="help-label field-label">
          <label for="rule-comment">{t("ruleEditor.comment")}</label>
          <HelpPopover title={t("common.help", { subject: t("ruleEditor.comment") })}>
            {@render patternsHelp()}
          </HelpPopover>
        </div>
        <input
          id="rule-comment"
          class="text-field mono"
          bind:value={rule.when.comment}
          placeholder="^Full-stack preview"
          autocomplete="off"
          spellcheck="false"
        >
      </div>
    </details>
  </form>

  {#snippet footer()}
    {#if error}
      <p class="error-text" role="alert">{error}</p>
    {/if}
    <div class="buttons">
      {#if !isNew}
        <button
          type="button"
          class="button destructive"
          disabled={isBusy}
          onclick={() => submit(ondelete)}
        >
          {t("ruleEditor.delete")}
        </button>
      {/if}
      <span class="spacer"></span>
      <button type="button" class="button" onclick={onclose}>{t("common.cancel")}</button>
      <button
        type="submit"
        form="rule-form"
        class="button primary"
        disabled={isBusy || rule.name.trim() === ""}
      >
        {t("common.save")}
      </button>
    </div>
  {/snippet}
</Sheet>

{#snippet wildcardsHelp()}
  <p>
    {t("ruleEditor.wildcards.before")} <code>*</code> {t("ruleEditor.wildcards.middle")}
    <code>?</code> {t("ruleEditor.wildcards.after")}
  </p>
{/snippet}

{#snippet patternsHelp()}
  <p>
    {t("ruleEditor.patterns.before")} <code>^(wip|draft)</code>
    {t("ruleEditor.patterns.after")}
  </p>
{/snippet}

<style>
  option:disabled {
    color: var(--label-tertiary);
  }

  form {
    display: flex;
    flex-direction: column;
  }

  label,
  .label,
  .field-label {
    margin: 16px 0 6px;
    font: var(--type-callout);
    font-weight: 500;
  }

  .field-label label,
  .field-label .label {
    margin: 0;
  }

  .section h3 {
    margin: 0;
    font: inherit;
  }

  .row {
    display: flex;
    align-items: center;
    justify-content: space-between;
  }

  .row label {
    margin-top: 4px;
  }

  .hint {
    margin: 6px 0 0;
    color: var(--label-secondary);
    font: var(--type-secondary);
  }

  .section {
    margin: 22px 0 0;
    padding-top: 16px;
    border-top: 0.5px solid var(--separator);
    color: var(--label-secondary);
    font: var(--type-headline);
  }

  .read-option {
    margin-top: 8px;
  }

  details {
    margin-top: 20px;
  }
  summary {
    color: var(--label-secondary);
    font: var(--type-headline);
    cursor: pointer;
  }
  .advanced-fields {
    display: flex;
    flex-direction: column;
  }

  .buttons {
    display: flex;
    gap: 8px;
    width: 100%;
  }

  .spacer {
    flex: 1;
  }

  .error-text {
    margin: 0 0 8px;
  }
</style>
