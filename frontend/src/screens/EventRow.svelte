<script lang="ts">
  import {
    Archive,
    Bell,
    BellOff,
    CircleCheck,
    Ellipsis,
    ExternalLink,
    EyeOff,
  } from "@lucide/svelte";
  import { Forge, InboxAction, PeopleOutcome, type Rule, Subject } from "../lib/api";
  import type { Event } from "../lib/events";
  import { t } from "../lib/i18n";
  import { activityOf } from "../lib/inbox";
  import { isRun, workReference } from "../lib/needs";
  import { rowKeydown } from "../lib/rows";
  import { quickRules } from "../lib/rules";
  import { ago, subjects } from "../lib/vocabulary";
  import ChecksMark from "../ui/ChecksMark.svelte";
  import Menu, { type MenuSection } from "../ui/Menu.svelte";

  let {
    event,
    forge,
    address,
    now,
    onopen,
    onrule,
  }: {
    event: Event;
    forge: Forge;
    address: string;
    now: number;
    onopen: (url: string) => void;
    onrule: (rule: Rule) => void;
  } = $props();

  const ruleIcons: Partial<Record<PeopleOutcome, typeof BellOff>> = {
    [PeopleOutcome.PeopleShow]: Bell,
    [PeopleOutcome.PeopleHide]: EyeOff,
  };

  let more: HTMLButtonElement | undefined = $state();
  let isMenuOpen = $state(false);
  let isMenuFromKeyboard = $state(false);

  // A departure shows the card as it was when its reasons left Needs you.
  let row = $derived.by(() => {
    if (event.type === "departure") {
      const { item, reasons } = event.departure;
      return {
        repository: item.repository,
        subject: item.subject,
        number: item.number,
        title: item.title,
        url: item.url,
        actor: "",
        isBot: false,
        activity: reasons
          .flatMap((reason) => (reason ? [t(`work.reason.${reason}`)] : []))
          .join(", "),
        excerpt: "",
        note: event.departure.skipped ? t("events.skipped") : t("events.left"),
        noteIcon: undefined,
      };
    }
    const { notification } = event.item;
    const rule = event.item.verdict.rule ?? t("events.aRule");
    const isHidden = event.item.verdict.inbox === InboxAction.InboxHide;
    const isMuted = !isHidden && Boolean(event.item.verdict.rule) && !event.item.verdict.banner;
    return {
      repository: notification.repository,
      subject: notification.subject,
      number: notification.number,
      title: notification.title,
      url: notification.url,
      actor: notification.actor.login.replace(/\[bot\]$/, ""),
      isBot: notification.actor.isBot,
      activity: activityOf(notification, forge),
      excerpt: notification.excerpt ?? "",
      note: event.cause
        ? t(`events.cleared.${event.cause}`)
        : isHidden
          ? t("row.hiddenBy", { rule })
          : isMuted
            ? t("row.mutedBy", { rule })
            : "",
      noteIcon: event.cause ? undefined : isHidden ? EyeOff : isMuted ? BellOff : undefined,
    };
  });
  let words = $derived(subjects[row.subject]);
  let isHidden = $derived(
    event.type === "notification" && event.item.verdict.inbox === InboxAction.InboxHide,
  );
  // GitLab writes merge request references as !12.
  let reference = $derived(
    event.type === "departure" && isRun(event.departure.item)
      ? workReference(event.departure.item, "")
      : row.number
        ? `${row.repository}${forge === Forge.GitLab && row.subject === Subject.SubjectPullRequest ? "!" : "#"}${row.number}`
        : row.repository,
  );
  let sections: MenuSection[] = $derived(
    event.type === "notification"
      ? [
          {
            title: t("row.newRule"),
            items: quickRules(event.item.notification, address).map(({ label, rule }) => ({
              label,
              icon: rule.then.people ? (ruleIcons[rule.then.people.outcome] ?? BellOff) : BellOff,
              onselect: () => onrule(rule),
            })),
          },
        ]
      : [],
  );
</script>

<li class="row" class:hidden={isHidden} class:menu-open={isMenuOpen}>
  <button
    type="button"
    class="main"
    data-row
    tabindex="0"
    title="{t(words.label)} · {row.repository}"
    onclick={() => onopen(row.url)}
    onkeydown={(keyboard) => rowKeydown(keyboard, {})}
  >
    {#if event.type === "departure" && event.departure.skipped}
      <span class="icon tone-secondary"><Archive size={16} /></span>
    {:else if event.type === "departure"}
      <span class="icon tone-green"><CircleCheck size={16} /></span>
    {:else}
      <span class="icon tone-{words.tone}"><words.icon size={16} /></span>
    {/if}
    <span class="text">
      <span class="reference">{reference}</span>
      <span class="title">{row.title}</span>
      <span class="meta">
        {#if row.actor}
          <span class="actor">{row.actor}</span>
          {#if row.isBot}
            <span class="bot">{t("row.bot")}</span>
          {/if}
        {/if}
        <span class="activity">{row.activity}</span>
        {#if row.note}
          <span aria-hidden="true">·</span>
          <span class="note">
            {#if row.noteIcon}
              <row.noteIcon size={12} />
            {/if}
            {row.note}
          </span>
        {/if}
      </span>
      {#if row.excerpt}
        <span class="excerpt">{row.excerpt}</span>
      {/if}
    </span>
    <span class="trailing">
      <time datetime={event.at}>{ago(Date.parse(event.at), now)}</time>
      {#if event.type === "notification"}
        <ChecksMark checks={event.item.notification.checks} />
      {/if}
    </span>
  </button>
  <div class="actions">
    <button
      type="button"
      class="icon-button"
      tabindex="0"
      title={t("row.open")}
      aria-label={t("row.open")}
      onclick={() => onopen(row.url)}
    >
      <ExternalLink size={16} />
    </button>
    {#if sections.length > 0}
      <button
        bind:this={more}
        type="button"
        class="icon-button"
        tabindex="0"
        title={t("row.more")}
        aria-label={t("row.more.label")}
        aria-haspopup="menu"
        aria-expanded={isMenuOpen}
        onclick={(click) => {
          isMenuFromKeyboard = click.detail === 0;
          isMenuOpen = !isMenuOpen;
        }}
      >
        <Ellipsis size={17} />
      </button>
    {/if}
  </div>
  {#if isMenuOpen && more}
    <Menu
      anchor={more}
      {sections}
      focusFirst={isMenuFromKeyboard}
      onclose={() => (isMenuOpen = false)}
    />
  {/if}
</li>

<style>
  .row {
    position: relative;
  }

  .main {
    display: grid;
    grid-template-columns: 16px 1fr auto;
    gap: 10px;
    width: 100%;
    min-height: 52px;
    padding: 10px 14px;
    border: 0;
    border-radius: inherit;
    background: transparent;
    text-align: left;
  }

  .row:hover .main,
  .row.menu-open .main,
  .main:focus-visible {
    background: var(--fill);
  }

  .main:focus-visible {
    outline-offset: -3px;
  }

  .hidden .main > * {
    opacity: 0.5;
  }

  .icon {
    display: grid;
    padding-top: 2px;
  }

  .tone-green {
    color: var(--green);
  }

  .tone-orange {
    color: var(--orange);
  }

  .tone-purple {
    color: var(--purple);
  }

  .tone-accent {
    color: var(--accent-text);
  }

  .tone-secondary {
    color: var(--label-secondary);
  }

  .text {
    display: grid;
    gap: 2px;
    min-width: 0;
  }

  .reference {
    overflow: hidden;
    color: var(--label-secondary);
    font: var(--type-secondary);
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .title {
    display: -webkit-box;
    overflow: hidden;
    -webkit-box-orient: vertical;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    overflow-wrap: anywhere;
  }

  /* Plain inline text so a long verb phrase wraps back to the left edge. */
  .meta {
    color: var(--label-secondary);
    font: var(--type-secondary);
  }

  .actor {
    margin-right: 4px;
    color: var(--label);
    font-weight: 500;
    overflow-wrap: anywhere;
  }

  .bot {
    display: inline-block;
    margin-right: 4px;
    padding: 0 5px;
    border-radius: 4px;
    background: var(--fill-strong);
    font: var(--type-caption);
    font-weight: 500;
    line-height: 16px;
  }

  .note {
    font-style: italic;
  }

  .note :global(svg) {
    vertical-align: -2px;
  }

  .excerpt {
    min-width: 0;
    overflow: hidden;
    color: var(--label-tertiary);
    font: var(--type-secondary);
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .trailing {
    display: flex;
    flex-direction: column;
    align-items: flex-end;
    gap: 4px;
    color: var(--label-secondary);
    font: var(--type-secondary);
    font-variant-numeric: tabular-nums;
    line-height: 19px;
  }

  .actions {
    position: absolute;
    top: 8px;
    right: 8px;
    display: none;
    gap: 2px;
    padding: 2px;
    border-radius: 9px;
    background: var(--surface-raised);
    box-shadow: var(--shadow);
  }

  .row:hover .actions,
  .row:focus-within .actions,
  .row.menu-open .actions {
    display: flex;
  }
</style>
