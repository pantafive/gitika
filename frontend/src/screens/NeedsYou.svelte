<script lang="ts">
  import {
    Archive,
    Bot,
    Check,
    ChevronRight,
    CircleAlert,
    CircleCheck,
    CircleDot,
    Clock,
    ExternalLink,
    GitPullRequest,
    Lock,
    MessagesSquare,
    Rocket,
  } from "@lucide/svelte";
  import { cubicOut } from "svelte/easing";
  import { prefersReducedMotion } from "svelte/motion";
  import { slide } from "svelte/transition";
  import { clientName, integrationOf, isClient, problemRecoveryOf } from "../lib/agents";
  import {
    type AccountID,
    type AccountStatus,
    AgentFailure,
    type AgentProblem,
    type Discussion,
    Subject,
    type WorkItem,
    WorkReason,
  } from "../lib/api";
  import { t } from "../lib/i18n";
  import {
    isListUnread,
    isRun,
    isUnread,
    needsOf,
    needsSignIn,
    numberReference,
    staleSince,
    type Waiting,
    workReference,
  } from "../lib/needs";
  import { useStore } from "../lib/store.svelte";
  import { ago, since } from "../lib/vocabulary";
  import ConfirmButton from "../ui/ConfirmButton.svelte";
  import UnansweredThreads from "./UnansweredThreads.svelte";

  let { onaddaccount }: { onaddaccount: () => void } = $props();
  const store = useStore();

  let showsWaiting = $state(false);
  let showsWithAgent = $state(false);
  let expanded: Record<string, boolean> = $state({});
  let duration = $derived(prefersReducedMotion.current ? 0 : 200);

  // GitLab numbers issues and merge requests separately.
  const keyOf = (entry: Pick<WorkItem, "account" | "repository" | "number" | "subject">) =>
    `${entry.account}/${entry.repository}/${entry.number}/${entry.subject}`;

  let isMultiAccount = $derived(store.state.accounts.length > 1);
  let discussions = $derived(
    new Map(store.state.discussions.map((discussion) => [keyOf(discussion), discussion])),
  );
  let needs = $derived(needsOf(store.state.work, store.state.threads));
  let waiting = $derived(needs.waiting.map((entry) => ({ ...entry, account: entry.item.account })));
  let signIns = $derived(store.state.accounts.filter(needsSignIn));
  let stale = $derived(staleSince(store.state.accounts));
  let agentProblems = $derived(
    store.state.agentProblems.map((problem) => ({
      problem,
      recovery:
        problem.failure === AgentFailure.FailureHookReview
          ? undefined
          : problemRecoveryOf(problem, (client) =>
              integrationOf(store.state, client, store.isLoaded),
            ),
    })),
  );
  let isLocked = $derived(store.state.accounts.some((status) => status.isKeychainLocked));
  let hasProblems = $derived(
    signIns.length + agentProblems.length > 0 || isLocked || stale !== undefined,
  );
  let isLoading = $derived(!store.isLoaded || store.state.accounts.some(isUnread));

  // With one account its address would only repeat itself, so groups go without a heading.
  function byAccount<Entry extends { account: AccountID }>(entries: Entry[]) {
    return store.state.accounts
      .map((status) => ({
        status,
        entries: entries.filter((entry) => entry.account === status.account.id),
      }))
      .filter((group) => group.entries.length > 0);
  }

  async function attempt(operation: Promise<void>, success = "") {
    try {
      await operation;
      if (success) {
        store.announce(success);
      }
    } catch (failure) {
      store.report(t("problems.source.needsYou"), failure);
    }
  }

  function open(url: string) {
    void attempt(store.open(url));
  }

  function agentProblemText(problem: AgentProblem): string {
    const client = clientName(problem.client);
    if (problem.failure === AgentFailure.FailureHookReview) {
      return t("work.agent.hookReview", { client });
    }
    if (problem.dropped) {
      return t("work.agent.dropped", { client, count: problem.dropped });
    }
    return t("work.agent.delivery", { client });
  }
</script>

{#snippet heading(status: AccountStatus)}
  {#if isMultiAccount}
    <h3>{status.address}</h3>
  {/if}
{/snippet}

{#snippet reference(text: string, updatedAt: string)}
  <div class="reference">
    <span>{text}</span>
    <time datetime={updatedAt}>{ago(Date.parse(updatedAt), store.now)}</time>
  </div>
{/snippet}

{#snippet titleLink(title: string, url: string)}
  <button class="item-title" type="button" onclick={() => open(url)}>
    {title}
    <ExternalLink size={12} />
  </button>
{/snippet}

{#snippet card(status: AccountStatus, item: WorkItem, isWithAgent = false)}
  {@const key = keyOf(item)}
  {@const discussion = discussions.get(keyOf(item))}
  {@const isExpanded = expanded[key] === true}
  <li class="work-row">
    <div class="subject-icon">
      {#if item.subject === Subject.SubjectIssue}
        <CircleDot size={16} />
      {:else if isRun(item)}
        <Rocket size={16} />
      {:else}
        <GitPullRequest size={16} />
      {/if}
    </div>
    <div class="details">
      {@render reference(workReference(item, status.account.forge), item.updatedAt)}
      {@render titleLink(item.title, item.url)}
      <div class="reasons">
        {#each item.reasons as reason (reason)}
          {#if reason}
            {@const label = t(`work.reason.${reason}`)}
            {#if reason === WorkReason.CIFailed && item.checksUrl}
              <button
                type="button"
                class="reason critical"
                aria-label={t("work.openChecks", { title: item.title })}
                onclick={() => item.checksUrl && open(item.checksUrl)}
              >
                {label}
              </button>
            {:else if reason === WorkReason.ReplyNeeded && discussion}
              <button
                type="button"
                class="reason attention"
                aria-expanded={isExpanded}
                onclick={() => (expanded[key] = !isExpanded)}
              >
                {t("work.replyThreads", { count: discussion.unanswered.length })}
                <span class="chevron" class:expanded={isExpanded}><ChevronRight size={12} /></span>
              </button>
            {:else if reason === WorkReason.ReplyNeeded && item.replyUrl}
              <button
                type="button"
                class="reason attention"
                aria-label={t("work.openReply", { title: item.title })}
                onclick={() => item.replyUrl && open(item.replyUrl)}
              >
                {label}
              </button>
            {:else}
              <span
                class="reason"
                class:critical={reason === WorkReason.CIFailed || reason === WorkReason.Conflict}
                class:attention={reason === WorkReason.ReviewRequested ||
                  reason === WorkReason.ChangesRequested ||
                  reason === WorkReason.DeploymentReview}
                >{label}</span
              >
            {/if}
            {#if reason === WorkReason.ReviewRequested}
              {#if item.author}
                <span class="by">{t("work.reviewBy", { author: item.author })}</span>
              {/if}
              <ConfirmButton
                icon={Check}
                label={t("approve")}
                question={t("approve.question")}
                onconfirm={() =>
                  void attempt(
                    store.approve(item.account, item.repository, item.number),
                    t("work.approved", {
                      reference: numberReference(item.subject, item.number, status.account.forge),
                    }),
                  )}
              />
            {/if}
          {/if}
        {/each}
        {#if !isWithAgent}
          <button
            type="button"
            class="icon-button skip"
            title={t("work.skip")}
            aria-label={t("work.skip.label", { title: item.title })}
            onclick={() =>
              void attempt(
                store.skip(item),
                isRun(item)
                  ? t("work.skipped.run", {
                      workflow: item.workflow ?? "",
                      branch: item.branch ?? "",
                    })
                  : t("work.skipped", {
                      reference: numberReference(item.subject, item.number, status.account.forge),
                    }),
              )}
          >
            <Archive size={16} />
          </button>
        {/if}
      </div>
      {#if isWithAgent && item.agent}
        <p class="note agent">
          <Bot size={12} /> {t("work.withAgent.by", { client: clientName(item.agent) })}
        </p>
      {/if}
      {#if isExpanded && discussion}
        {@render threads(discussion)}
      {/if}
    </div>
  </li>
{/snippet}

{#snippet threads(discussion: Discussion)}
  <div class="threads" transition:slide={{ duration, easing: cubicOut }}>
    <UnansweredThreads
      {discussion}
      now={store.now}
      onopen={open}
      onresolve={(threadId) =>
        void attempt(store.resolveThread(discussion, threadId), t("work.resolved"))}
    />
  </div>
{/snippet}

{#snippet waitingRow(status: AccountStatus, entry: Waiting)}
  {@const item = entry.item}
  <li class="work-row">
    <div class="subject-icon">
      {#if item.subject === Subject.SubjectIssue}
        <CircleDot size={16} />
      {:else if item.reasons.length === 0}
        <MessagesSquare size={16} />
      {:else}
        <GitPullRequest size={16} />
      {/if}
    </div>
    <div class="details">
      {@render reference(workReference(item, status.account.forge), item.updatedAt)}
      {@render titleLink(item.title, item.url)}
      {#if item.reasons.length > 0}
        <div class="reasons">
          {#each item.reasons as reason (reason)}
            {#if reason}
              <span class="reason">{t(`work.reason.${reason}`)}</span>
            {/if}
          {/each}
        </div>
      {/if}
      {#if entry.wroteLast > 0}
        <p class="note">{t("work.wroteLast", { count: entry.wroteLast })}</p>
      {/if}
    </div>
  </li>
{/snippet}

<section class="scroller work" aria-label={t("app.tab.work")}>
  {#each signIns as status (status.account.id)}
    <div class="problem" role="status">
      <CircleAlert size={16} />
      <p>{t("work.refreshError", { account: status.address })}</p>
      <button type="button" class="button" onclick={onaddaccount}>{t("work.signIn")}</button>
    </div>
  {/each}
  {#each agentProblems as { problem, recovery } (`${problem.client}/${problem.session}`)}
    <div class="problem" role="status">
      <CircleAlert size={16} />
      <p>
        {agentProblemText(problem)}
        {#if problem.topic}
          <span class="topic">· {problem.topic}</span>
        {/if}
      </p>
      {#if problem.failure === AgentFailure.FailureHookReview}
        <button
          type="button"
          class="button"
          onclick={() => void attempt(store.checkIntegrations())}
        >
          {t("work.agent.checkAgain")}
        </button>
      {:else if recovery && isClient(problem.client)}
        {@const client = problem.client}
        <button
          type="button"
          class="button"
          onclick={() => void attempt(store.runIntegration(client, recovery))}
        >
          {t(`settings.agents.action.${recovery}`)}
        </button>
      {:else}
        <button
          type="button"
          class="button"
          onclick={() => void attempt(store.dismissAgentProblem(problem.client, problem.session))}
        >
          {t("work.agent.dismiss")}
        </button>
      {/if}
    </div>
  {/each}

  {#if isLocked}
    <div class="problem calm" role="status">
      <Lock size={16} />
      <p>{t("work.locked")}</p>
      <button type="button" class="button" onclick={() => void attempt(store.refresh())}>
        {t("work.unlock")}
      </button>
    </div>
  {/if}

  {#if stale !== undefined}
    <div class="problem calm" role="status">
      <Clock size={16} />
      <p>
        {stale > 0
          ? t("work.stale", { time: since(stale, store.now) })
          : t(isListUnread(store.state.accounts) ? "work.stale.never" : "work.stale.partly")}
      </p>
      <button type="button" class="button" onclick={() => void attempt(store.refresh())}>
        {t("work.retry")}
      </button>
    </div>
  {/if}

  {#if store.isLoaded && store.state.accounts.length === 0}
    <div class="empty">
      <p>{t("work.noAccounts")}</p>
      <button type="button" class="button" onclick={onaddaccount}>{t("work.addAccount")}</button>
    </div>
  {:else}
    {#if isLoading && needs.yourTurn.length === 0}
      <p class="empty" role="status">{t("work.loading")}</p>
    {:else if needs.yourTurn.length > 0 || !hasProblems}
      <section aria-label={t("work.yourTurn")}>
        {#if needs.yourTurn.length > 0}
          <h2>{t("work.yourTurn")}</h2>
        {:else}
          <div class="empty">
            <CircleCheck size={24} />
            <p>{t("work.empty")}</p>
          </div>
        {/if}
        {#each byAccount(needs.yourTurn) as { status, entries } (status.account.id)}
          {@render heading(status)}
          <ul class="group">
            {#each entries as item (keyOf(item))}
              {@render card(status, item)}
            {/each}
          </ul>
        {/each}
      </section>
    {/if}

    {#if needs.withAgent.length > 0}
      <details class="collapsed" bind:open={showsWithAgent}>
        <summary>{t("work.withAgent", { count: needs.withAgent.length })}</summary>
        {#if showsWithAgent}
          {#each byAccount(needs.withAgent) as { status, entries } (status.account.id)}
            {@render heading(status)}
            <ul class="group">
              {#each entries as item (keyOf(item))}
                {@render card(status, item, true)}
              {/each}
            </ul>
          {/each}
        {/if}
      </details>
    {/if}

    {#if needs.waiting.length > 0}
      <details class="collapsed" bind:open={showsWaiting}>
        <summary>{t("work.waiting", { count: needs.waiting.length })}</summary>
        {#if showsWaiting}
          {#each byAccount(waiting) as { status, entries } (status.account.id)}
            {@render heading(status)}
            <ul class="group">
              {#each entries as entry (keyOf(entry.item))}
                {@render waitingRow(status, entry)}
              {/each}
            </ul>
          {/each}
        {/if}
      </details>
    {/if}
  {/if}
</section>

<style>
  .work {
    height: 100%;
    padding: var(--gutter);
  }

  .problem {
    display: flex;
    align-items: center;
    gap: 8px;
    margin-bottom: var(--gutter);
    padding: 8px 10px 8px 12px;
    border-radius: 10px;
    background: var(--fill);
  }

  .problem > :global(svg) {
    flex: none;
    color: var(--tone, var(--red));
  }

  .calm {
    --tone: var(--label-secondary);
  }

  .problem p {
    flex: 1;
    min-width: 0;
    margin: 0;
    color: var(--label);
    font: var(--type-secondary);
    overflow-wrap: anywhere;
  }

  .problem .button {
    flex: none;
  }

  h2,
  summary {
    margin: 0 0 8px;
    color: var(--label-secondary);
    font: var(--type-secondary);
    font-weight: 600;
  }

  h3 {
    margin: 12px 0 6px;
    color: var(--label-secondary);
    font: var(--type-secondary);
  }

  ul + h3 {
    margin-top: var(--gutter);
  }

  .collapsed {
    margin-top: var(--gutter);
  }

  summary {
    padding: 4px 0;
    cursor: pointer;
  }

  ul {
    margin: 0;
    padding: 0;
    list-style: none;
  }

  .work-row {
    display: flex;
    gap: 10px;
    align-items: flex-start;
    padding: 10px 12px;
  }

  .subject-icon {
    color: var(--label-secondary);
    padding-top: 2px;
  }

  .details {
    flex: 1;
    min-width: 0;
  }

  .reference {
    display: flex;
    justify-content: space-between;
    gap: 8px;
    color: var(--label-secondary);
    font: var(--type-secondary);
    overflow-wrap: anywhere;
  }

  .reference time {
    flex: none;
    font-variant-numeric: tabular-nums;
  }

  .item-title {
    display: inline;
    max-width: 100%;
    padding: 2px 0;
    border: 0;
    border-radius: 4px;
    background: transparent;
    color: var(--label);
    font: var(--type-callout);
    font-weight: 600;
    text-align: start;
    overflow-wrap: anywhere;
  }

  .item-title:hover,
  button.reason:hover {
    text-decoration: underline;
  }

  .item-title :global(svg) {
    display: inline;
    color: var(--label-secondary);
    vertical-align: middle;
  }

  .reasons {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 4px;
    margin-top: 4px;
  }

  .skip {
    margin-inline-start: auto;
  }

  .reason {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    padding: 2px 6px;
    border: 0;
    border-radius: 5px;
    color: var(--label-secondary);
    background: var(--fill-strong);
    font: var(--type-secondary);
  }

  .attention {
    color: var(--accent);
    background: var(--accent-soft);
    font-weight: 600;
  }

  .critical {
    color: var(--red);
  }

  .by,
  .note {
    margin: 0;
    color: var(--label-secondary);
    font: var(--type-secondary);
  }

  .note {
    margin-top: 4px;
  }

  .note.agent {
    display: flex;
    align-items: center;
    gap: 4px;
  }

  .topic {
    color: var(--label-secondary);
  }

  .chevron {
    display: grid;
    transition: transform 0.2s ease;
  }

  .chevron.expanded {
    transform: rotate(90deg);
  }

  .threads {
    display: grid;
    justify-items: start;
    gap: 10px;
    margin-top: 10px;
  }

  .threads > :global(ul) {
    width: 100%;
  }

  .empty {
    display: grid;
    justify-items: center;
    gap: 9px;
    margin: 1.5rem 0;
    color: var(--label-secondary);
    text-align: center;
  }

  .empty p {
    margin: 0;
  }
</style>
