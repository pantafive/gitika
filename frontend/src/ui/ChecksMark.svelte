<script lang="ts">
  import { CircleCheck, CircleDashed, CircleX } from "@lucide/svelte";
  import { Checks } from "../lib/api";
  import { type Key, t } from "../lib/i18n";

  let { checks }: { checks: Checks | undefined } = $props();

  const marks: Partial<Record<Checks, { icon: typeof CircleCheck; tone: string; label: Key }>> = {
    [Checks.ChecksPassing]: { icon: CircleCheck, tone: "passing", label: "row.checks.passing" },
    [Checks.ChecksFailing]: { icon: CircleX, tone: "failing", label: "row.checks.failing" },
    [Checks.ChecksRunning]: { icon: CircleDashed, tone: "running", label: "row.checks.running" },
  };
  let mark = $derived(checks ? marks[checks] : undefined);
</script>

{#if mark}
  <span class="checks {mark.tone}" role="img" title={t(mark.label)} aria-label={t(mark.label)}>
    <mark.icon size={13} />
  </span>
{/if}

<style>
  .checks {
    display: grid;
  }

  .passing {
    color: var(--green);
  }

  .failing {
    color: var(--red);
  }

  .running {
    color: var(--orange);
  }
</style>
