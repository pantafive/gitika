<script lang="ts">
  import type { Discussion, Unanswered } from "../lib/api";
  import { t } from "../lib/i18n";
  import { ago } from "../lib/vocabulary";

  let {
    discussion,
    now,
    onopen,
    onresolve,
  }: {
    discussion: Discussion;
    now: number;
    onopen: (url: string) => void;
    onresolve: (threadId: string) => void;
  } = $props();

  function placeOf(waiting: Unanswered): string {
    if (!waiting.path) {
      return t("discussion.conversation");
    }
    return waiting.line ? `${waiting.path}:${waiting.line}` : waiting.path;
  }
</script>

<ul class="unanswered">
  {#each discussion.unanswered as waiting (waiting.threadId || waiting.remarks[0]?.id)}
    <li>
      <span class="thread-head">
        <span class="place" class:path={waiting.path}>{placeOf(waiting)}</span>
        {#if waiting.threadId}
          <button
            type="button"
            class="resolve"
            tabindex="0"
            aria-label={t("discussion.resolve.label", { place: placeOf(waiting) })}
            onclick={() => onresolve(waiting.threadId ?? "")}
          >
            {t("discussion.resolve")}
          </button>
        {/if}
      </span>
      {#each waiting.remarks as remark (remark.id)}
        <button
          type="button"
          class="remark"
          tabindex="0"
          title={t("discussion.remark.open")}
          onclick={() => onopen(remark.url)}
        >
          <span class="remark-head">
            <span class="author">{remark.author.login}</span>
            <time datetime={remark.createdAt}>{ago(Date.parse(remark.createdAt), now)}</time>
          </span>
          <span class="gist">{remark.gist || t("discussion.remark.changes")}</span>
        </button>
      {/each}
    </li>
  {/each}
</ul>

<style>
  .unanswered {
    display: grid;
    gap: 10px;
    margin: 0;
    padding: 0;
    list-style: none;
  }

  .unanswered li {
    display: grid;
    gap: 2px;
    min-width: 0;
  }

  .thread-head {
    display: flex;
    align-items: baseline;
    gap: 8px;
    min-width: 0;
  }

  .resolve {
    flex: none;
    margin-left: auto;
    padding: 1px 6px;
    border: 0;
    border-radius: 5px;
    background: transparent;
    color: var(--accent-text);
    font: var(--type-caption);
  }

  .resolve:hover,
  .resolve:focus-visible {
    background: var(--fill-strong);
  }

  .place {
    min-width: 0;
    overflow: hidden;
    color: var(--label-tertiary);
    font: var(--type-caption);
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .place.path {
    font-family: var(--mono);
  }

  .remark {
    display: grid;
    gap: 1px;
    min-width: 0;
    margin: 0 -8px;
    padding: 4px 8px;
    border: 0;
    border-radius: 6px;
    background: transparent;
    font: var(--type-secondary);
    text-align: left;
  }

  .remark:hover,
  .remark:focus-visible {
    background: var(--fill);
  }

  .author {
    color: var(--label-secondary);
    font-weight: 500;
  }

  .remark-head {
    display: flex;
    justify-content: space-between;
    gap: 8px;
    color: var(--label-tertiary);
  }

  .gist {
    color: var(--label);
    overflow-wrap: anywhere;
    user-select: text;
    -webkit-user-select: text;
  }
</style>
