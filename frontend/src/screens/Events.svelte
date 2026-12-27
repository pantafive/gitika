<script lang="ts">
  import { Search, TriangleAlert } from "@lucide/svelte";
  import { onDestroy } from "svelte";
  import { Forge, type Rule } from "../lib/api";
  import {
    type EventChip,
    filterEvents,
    isFiltered,
    noFilter,
    repositoriesOf,
    streamOf,
  } from "../lib/events";
  import { t } from "../lib/i18n";
  import { useStore } from "../lib/store.svelte";
  import { host, since } from "../lib/vocabulary";
  import ChoiceChips from "../ui/ChoiceChips.svelte";
  import EventRow from "./EventRow.svelte";

  let { onaddaccount, onreviewrules }: { onaddaccount: () => void; onreviewrules: () => void } =
    $props();

  const store = useStore();
  // The archive opens once the accounts are known; a request before that would be fenced by their arrival.
  let isOpened = false;
  $effect(() => {
    if (store.isLoaded && !isOpened) {
      isOpened = true;
      void attempt(store.openHistory());
    }
  });
  onDestroy(() => store.closeHistory());

  const chips: { value: EventChip; label: string }[] = [
    { value: "reviews", label: t("events.chip.reviews") },
    { value: "comments", label: t("events.chip.comments") },
    { value: "ci", label: t("events.chip.ci") },
    { value: "hideBots", label: t("events.chip.hideBots") },
    { value: "showHidden", label: t("events.chip.showHidden") },
  ];

  let history = $derived(store.history);
  let filter = $derived(store.eventFilter);
  let stream = $derived(
    streamOf(
      {
        items: store.state.items,
        history,
        cleared: store.state.cleared,
        departures: store.state.departures,
      },
      !isFiltered(filter),
    ),
  );
  let events = $derived(filterEvents(stream, filter));
  let repositories = $derived(repositoriesOf(stream));
  let hasMore = $derived(Object.keys(history.next).length > 0);
  let accountErrors = $derived(
    store.state.accounts.filter((status) => history.errors[status.account.id]),
  );
  let canLoad = $derived(!history.error && accountErrors.length === 0);
  let isWaiting = $derived(!history.isLoaded && history.isLoading && stream.length === 0);
  let forges = $derived(new Map(store.accounts.map((account) => [account.id, account.forge])));
  let organizationAccessURL = $derived(
    store.state.accounts.find((status) => status.organizationAccessURL)?.organizationAccessURL,
  );

  async function attempt(operation: Promise<void>, success = "") {
    try {
      await operation;
      if (success) {
        store.announce(success);
      }
    } catch (error) {
      store.report(t("problems.source.events"), error);
    }
  }

  function addRule(rule: Rule) {
    void attempt(store.prependRule(rule), t("events.ruleAdded", { rule: rule.name }));
  }

  function scrolled(event: Event) {
    const node = event.currentTarget as HTMLElement;
    if (
      hasMore &&
      canLoad &&
      node.scrollTop > 0 &&
      node.scrollHeight - node.scrollTop - node.clientHeight < 160
    ) {
      void store.loadMoreHistory();
    }
  }
</script>

<div class="events">
  {#if store.state.rulesFile.error}
    <p class="rules-hint" role="status">
      <TriangleAlert size={14} />
      <span>{t("events.rulesError")}</span>
      <button type="button" class="link" onclick={onreviewrules}>{t("events.reviewRules")}</button>
    </p>
  {/if}

  {#if store.accounts.length > 0}
    <div class="filters">
      <label class="search">
        <Search size={14} />
        <input
          id="event-search"
          type="search"
          class="text-field"
          placeholder={t("events.search")}
          aria-label={t("events.search")}
          bind:value={store.eventFilter.query}
        >
      </label>
      <div class="chips">
        <ChoiceChips
          options={chips}
          bind:selected={store.eventFilter.chips}
          label={t("events.filters")}
        />
        <select
          id="event-repository"
          class="repository"
          aria-label={t("events.repository")}
          class:chosen={filter.repository !== ""}
          bind:value={store.eventFilter.repository}
        >
          <option value="">{t("events.repository.all")}</option>
          {#each repositories as repository (repository)}
            <option value={repository}>{repository}</option>
          {/each}
          {#if filter.repository && !repositories.includes(filter.repository)}
            <option value={filter.repository}>{filter.repository}</option>
          {/if}
        </select>
      </div>
    </div>
  {/if}

  {#each accountErrors as status (status.account.id)}
    <p class="history-error error-text" role="alert">
      {t("events.accountError", { account: `${status.account.login}@${host(status.account)}` })}
    </p>
  {/each}
  {#if history.error}
    <p class="history-error error-text" role="alert">{t("events.loadFailed")}</p>
  {/if}
  {#if history.detailError}
    <p class="history-error error-text" role="status">
      {t("events.detailsError")}
    </p>
  {/if}
  {#if history.updatedAt > 0 && (history.isRefreshing || history.isStale)}
    <p class="history-note" role="status">
      {history.isRefreshing ? t("events.updating") : t("events.stale")}
      {#if !history.isRefreshing}
        · {t("events.updated", { time: since(history.updatedAt, store.now) })}
      {/if}
    </p>
  {/if}

  <div class="scroll scroller" onscroll={scrolled}>
    {#if isWaiting}
      <p class="loading">{t("events.loading")}</p>
    {:else if store.accounts.length === 0 && store.isLoaded}
      <div class="empty">
        <p class="headline">{t("accounts.empty.headline")}</p>
        <p>{t("events.noAccounts.body")}</p>
        <button type="button" class="button primary" onclick={onaddaccount}>
          {t("accounts.add")}
        </button>
      </div>
    {:else if events.length === 0 && isFiltered(filter) && stream.length > 0}
      <div class="empty">
        <p class="headline">{t("events.noMatch.headline")}</p>
        <p>{t(hasMore ? "events.noMatch.more" : "events.noMatch.body")}</p>
        <button type="button" class="button" onclick={() => (store.eventFilter = noFilter())}>
          {t("events.clearFilters")}
        </button>
      </div>
    {:else if events.length === 0 && store.isLoaded && (history.isLoaded || !history.isLoading)}
      <div class="empty">
        <p class="headline">{t("events.empty.headline")}</p>
        <p>{t("events.empty.body")}</p>
        {#if organizationAccessURL}
          <p class="organization-hint">
            {t("events.organization.question")}
            <button
              type="button"
              class="hint-link"
              onclick={() => void attempt(store.open(organizationAccessURL ?? ""))}
            >
              {t("events.organization.check")}
            </button>
          </p>
        {/if}
      </div>
    {:else}
      <ul class="group">
        {#each events as event (event.key)}
          <EventRow
            {event}
            forge={forges.get(event.account) ?? Forge.GitHub}
            address={store.addresses.get(event.account) ?? ""}
            now={store.now}
            onopen={(url) => void attempt(store.open(url))}
            onrule={addRule}
          />
        {/each}
      </ul>
    {/if}
    {#if !isWaiting && store.accounts.length > 0 && (hasMore || history.error)}
      <div class="more">
        <button
          type="button"
          class="button"
          disabled={history.isLoading || history.isRefreshing}
          onclick={() => void attempt(store.loadMoreHistory())}
        >
          {history.isLoading ? t("events.loading") : canLoad ? t("events.more") : t("events.retry")}
        </button>
      </div>
    {:else if history.isLoaded && events.length > 0}
      <p class="history-end">{t("events.end")}</p>
    {/if}
  </div>
</div>

<style>
  .events {
    display: flex;
    flex-direction: column;
    height: 100%;
  }

  .rules-hint {
    display: flex;
    align-items: center;
    gap: 6px;
    margin: 10px var(--gutter) 0;
    color: var(--label-secondary);
    font: var(--type-secondary);
  }

  .rules-hint :global(svg) {
    flex: none;
    color: var(--accent-text);
  }

  .link {
    flex: none;
    margin-left: auto;
    white-space: nowrap;
    padding: 0;
    border: 0;
    background: none;
    color: var(--accent-text);
    font: var(--type-secondary);
  }

  .link:hover {
    text-decoration: underline;
  }

  .filters {
    display: grid;
    gap: 8px;
    padding: 12px var(--gutter) 10px;
  }

  .search {
    position: relative;
    display: flex;
    align-items: center;
    color: var(--label-tertiary);
  }

  .search :global(svg) {
    position: absolute;
    left: 9px;
    pointer-events: none;
  }

  .search input {
    padding-left: 28px;
  }

  .chips {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 6px;
  }

  .repository {
    /* Sized to the chosen repository, like the chips beside it, rather than to the longest option. */
    field-sizing: content;
    max-width: 100%;
    height: 26px;
    padding: 0 8px;
    border: 0;
    border-radius: 13px;
    background: var(--fill-strong);
    font: var(--type-secondary);
    text-overflow: ellipsis;
  }

  .repository.chosen {
    background: var(--accent-fill);
    color: var(--on-accent);
  }

  .history-note,
  .history-error {
    margin: 0 var(--gutter) 8px;
    font: var(--type-secondary);
  }

  .history-note {
    color: var(--label-secondary);
  }

  .loading {
    margin: 48px 0 0;
    color: var(--label-secondary);
    font: var(--type-callout);
    text-align: center;
  }

  .more {
    display: flex;
    justify-content: center;
    margin-top: 16px;
  }

  .history-end {
    text-align: center;
    color: var(--label-secondary);
    font: var(--type-secondary);
    margin: 16px 0;
  }

  .scroll {
    flex: 1;
    min-height: 0;
    padding: 0 var(--gutter) var(--gutter);
  }

  .group > :global(li:first-child) {
    border-top-left-radius: inherit;
    border-top-right-radius: inherit;
  }

  .group > :global(li:last-child) {
    border-bottom-left-radius: inherit;
    border-bottom-right-radius: inherit;
  }

  .empty {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 4px;
    padding: 96px 32px 0;
    color: var(--label-secondary);
    text-align: center;
  }

  .empty p {
    margin: 0;
  }

  .empty .headline {
    margin-top: 10px;
    color: var(--label);
    font: var(--type-title);
  }

  .empty .organization-hint {
    margin-top: 28px;
    font: var(--type-secondary);
  }

  .hint-link {
    padding: 0;
    border: 0;
    background: none;
    color: var(--accent-text);
    font: inherit;
  }

  .hint-link:hover {
    text-decoration: underline;
  }

  .empty .button {
    margin-top: 14px;
  }
</style>
