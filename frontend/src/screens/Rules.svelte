<script lang="ts">
  import { CircleAlert, FileText, GripVertical, Plus } from "@lucide/svelte";
  import { tick } from "svelte";
  import type { Rule } from "../lib/api";
  import { t } from "../lib/i18n";
  import {
    blankDraft,
    describeAuthor,
    describeMatches,
    describeThen,
    describeWhen,
    draftOf,
    type RuleDraft,
    ruleOf,
  } from "../lib/rules";
  import { useStore } from "../lib/store.svelte";
  import HelpPopover from "../ui/HelpPopover.svelte";
  import Switch from "../ui/Switch.svelte";
  import RuleEditor from "./RuleEditor.svelte";

  const store = useStore();

  let rules = $derived(store.state.rules);
  let matches = $derived(store.state.ruleMatches);
  let rulesFile = $derived(store.state.rulesFile);
  let isLocked = $derived(Boolean(rulesFile.error));
  let shownPath = $derived(rulesFile.path.replace(/^\/(Users|home)\/[^/]+/, "~"));
  let draft: RuleDraft | null = $state(null);
  // Position of the rule being edited; names are the identity, and the editor may rename it.
  let editing: number | null = $state(null);
  // The rules file revision the open editor started from, so a change on disk meanwhile refuses the save.
  let editRevision = 0;
  let dragged: number | null = $state(null);
  let target: number | null = $state(null);

  // A refused save (the file changed on disk, or it no longer parses) leaves the screen on the rules in state.
  async function save(next: Rule[], revision = rulesFile.revision): Promise<string> {
    try {
      await store.saveRules(next, revision);
      return "";
    } catch (failure) {
      await store.reload();
      return store.explain(t("problems.source.rules"), failure);
    }
  }

  // Changes made in the list, not in the editor, tell a refused save in a notice.
  async function saveInline(next: Rule[]) {
    const failure = await save(next);
    if (failure) {
      store.announce(failure);
    }
  }

  function update(index: number, patch: Partial<Rule>) {
    const rule = rules[index];
    if (rule) {
      void saveInline(rules.with(index, { ...rule, ...patch }));
    }
  }

  async function move(from: number, to: number) {
    const rule = rules[from];
    if (!rule || to < 0 || to >= rules.length || from === to) {
      return;
    }
    const next = rules.toSpliced(from, 1).toSpliced(to, 0, rule);
    await saveInline(next);
    await tick();
    document.querySelector<HTMLElement>(`[data-grip="${to}"]`)?.focus();
  }

  function gripKeys(event: KeyboardEvent, index: number) {
    const delta = { ArrowUp: -1, ArrowDown: 1 }[event.key];
    if (delta !== undefined) {
      event.preventDefault();
      void move(index, index + delta);
    }
  }

  function edit(rule: Rule, index: number) {
    draft = draftOf(rule);
    editing = index;
    editRevision = rulesFile.revision;
  }

  function create() {
    draft = blankDraft();
    editing = null;
    editRevision = rulesFile.revision;
  }

  function saveDraft(): Promise<string> {
    if (!draft) {
      return Promise.resolve("");
    }
    const edited = ruleOf(draft);
    return save(editing === null ? [...rules, edited] : rules.with(editing, edited), editRevision);
  }

  function deleteDraft(): Promise<string> {
    const index = editing;
    return save(
      rules.filter((_, position) => position !== index),
      editRevision,
    );
  }

  async function openFile() {
    try {
      await store.openRulesFile();
    } catch (failure) {
      store.report(t("problems.source.rules"), failure);
    }
  }

  function drop(event: DragEvent, index: number) {
    event.preventDefault();
    if (dragged !== null) {
      void move(dragged, index);
    }
    dragged = null;
    target = null;
  }
</script>

<div class="rules">
  {#if rulesFile.error}
    <div class="file-error" role="alert">
      <CircleAlert size={16} />
      <p>{t("rules.fileError")}</p>
    </div>
  {/if}

  <div class="bar">
    {#if rulesFile.path}
      <FileText size={14} />
      <!-- The path is cut at its start, so the file name stays visible. -->
      <span class="path" title={rulesFile.path}><bdi dir="ltr">{shownPath}</bdi></span>
    {/if}
    <HelpPopover title={t("common.help", { subject: t("app.tab.rules") })}>
      <p>{t("rules.order")}</p>
    </HelpPopover>
    <span class="spacer"></span>
    {#if rulesFile.path}
      <button type="button" class="button" onclick={openFile}>{t("rules.openFile")}</button>
    {/if}
    <button type="button" class="button primary" disabled={isLocked} onclick={create}>
      <Plus size={16} />
      {t("row.newRule")}
    </button>
  </div>

  <div class="scroll scroller">
    {#if rules.length === 0}
      <div class="empty">
        <p class="headline">{t("rules.empty.headline")}</p>
        <p>{t("rules.empty.body")}</p>
      </div>
    {:else}
      <ul class="group">
        {#each rules as rule, index (rule.name)}
          {@const author = describeAuthor(rule, store.now)}
          <li
            class="rule"
            class:disabled={!rule.enabled}
            class:dragging={dragged === index}
            class:drop-above={target === index && dragged !== null && dragged > index}
            class:drop-below={target === index && dragged !== null && dragged < index}
            draggable={!isLocked}
            ondragstart={(event) => {
              dragged = index;
              event.dataTransfer?.setData("text/plain", rule.name);
            }}
            ondragover={(event) => {
              event.preventDefault();
              target = index;
            }}
            ondrop={(event) => drop(event, index)}
            ondragend={() => {
              dragged = null;
              target = null;
            }}
          >
            <button
              type="button"
              class="grip"
              data-grip={index}
              aria-label={t("rules.reorder", { rule: rule.name })}
              title={t("rules.reorder.hint")}
              disabled={isLocked}
              onkeydown={(event) => gripKeys(event, index)}
            >
              <GripVertical size={16} />
            </button>
            <div class="heading">
              <button
                type="button"
                class="name"
                aria-label={rule.name}
                disabled={isLocked}
                onclick={() => edit(rule, index)}
              >
                <span class="rule-name">{rule.name}</span>
              </button>
              {#if author}
                <span class="author">{author}</span>
              {/if}
            </div>
            <span class="effects"
              >{describeThen(rule.then)}
              · {describeMatches(rule, matches)}</span
            >
            <span class="match">{describeWhen(rule.when)}</span>
            <span class="switch">
              <Switch
                checked={rule.enabled}
                label={t("rules.enabled", { rule: rule.name })}
                disabled={isLocked}
                onchange={(enabled) => update(index, { enabled })}
              />
            </span>
          </li>
        {/each}
      </ul>
    {/if}
  </div>
</div>

{#if draft}
  <RuleEditor
    bind:rule={draft}
    isNew={editing === null}
    addresses={[...store.addresses.values()]}
    onsave={saveDraft}
    ondelete={deleteDraft}
    onclose={() => (draft = null)}
  />
{/if}

<style>
  .rules {
    display: flex;
    flex-direction: column;
    height: 100%;
  }

  .bar {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 12px var(--gutter);
    color: var(--label-secondary);
    font: var(--type-secondary);
  }

  .bar :global(svg) {
    flex: none;
  }

  .spacer {
    flex: 1;
    min-width: 4px;
  }

  .bar .button {
    flex: none;
  }

  .scroll {
    flex: 1;
    min-height: 0;
    padding: 0 var(--gutter) var(--gutter);
  }

  .rule {
    position: relative;
    display: grid;
    grid-template-areas:
      "grip heading switch"
      "grip effects switch"
      "grip match switch";
    grid-template-columns: 20px 1fr auto;
    align-items: center;
    column-gap: 8px;
    row-gap: 4px;
    padding: 11px 12px 11px 4px;
  }

  .rule:hover {
    background: var(--fill);
  }

  .rule:first-child {
    border-top-left-radius: inherit;
    border-top-right-radius: inherit;
  }

  .rule:last-child {
    border-bottom-left-radius: inherit;
    border-bottom-right-radius: inherit;
  }

  .rule.dragging {
    opacity: 0.4;
  }

  .drop-above {
    box-shadow: inset 0 2px 0 var(--accent);
  }

  .drop-below {
    box-shadow: inset 0 -2px 0 var(--accent);
  }

  .grip {
    position: relative;
    z-index: 1;
    display: grid;
    grid-area: grip;
    place-items: center;
    width: 20px;
    height: var(--control-height);
    padding: 0;
    border: 0;
    border-radius: 4px;
    background: transparent;
    color: var(--label-tertiary);
    cursor: grab;
  }

  .grip:hover,
  .grip:focus-visible {
    color: var(--label-secondary);
  }

  .heading {
    display: flex;
    grid-area: heading;
    align-items: baseline;
    gap: 8px;
    min-width: 0;
  }

  .author {
    flex: none;
    color: var(--label-secondary);
    font: var(--type-secondary);
    white-space: nowrap;
  }

  .name {
    display: flex;
    align-items: baseline;
    gap: 8px;
    min-width: 0;
    overflow: hidden;
    padding: 0;
    border: 0;
    background: transparent;
    font: var(--type-body);
    font-weight: 500;
    text-align: left;
    white-space: nowrap;
  }

  .rule-name {
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .name::after {
    position: absolute;
    inset: 0;
    border-radius: inherit;
    content: "";
  }

  .name:focus-visible {
    outline: 0;
  }

  .name:focus-visible::after {
    outline: var(--focus-ring);
    outline-offset: -3px;
  }

  .effects {
    grid-area: effects;
    color: var(--label);
    font: var(--type-secondary);
    overflow-wrap: anywhere;
  }

  .match {
    display: -webkit-box;
    grid-area: match;
    overflow: hidden;
    -webkit-box-orient: vertical;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    color: var(--label-secondary);
    font: var(--type-secondary);
    overflow-wrap: anywhere;
  }

  .switch {
    position: relative;
    z-index: 1;
    display: flex;
    justify-content: flex-end;
  }

  .switch {
    grid-area: switch;
  }

  .disabled .heading,
  .disabled .effects,
  .disabled .match {
    opacity: 0.45;
  }

  .file-error {
    display: flex;
    gap: 10px;
    margin: 12px var(--gutter) 0;
    padding: 10px 12px;
    border-radius: 10px;
    background: color-mix(in srgb, var(--red) 12%, transparent);
    box-shadow: inset 0 0 0 0.5px color-mix(in srgb, var(--red) 35%, transparent);
    color: var(--red);
    font: var(--type-callout);
  }

  .file-error p {
    margin: 0;
    overflow-wrap: anywhere;
    user-select: text;
    -webkit-user-select: text;
  }

  .file-error :global(svg) {
    flex: none;
    margin-top: 1px;
  }

  .path {
    min-width: 0;
    overflow: hidden;
    font-family: var(--mono);
    text-align: left;
    text-overflow: ellipsis;
    white-space: nowrap;
    direction: rtl;
  }

  .empty {
    padding: 112px 32px 0;
    color: var(--label-secondary);
    text-align: center;
  }

  .empty p {
    margin: 0;
  }

  .empty .headline {
    margin-bottom: 6px;
    color: var(--label);
    font: var(--type-title);
  }
</style>
