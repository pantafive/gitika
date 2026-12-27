<script lang="ts">
  import { Check, Copy, ExternalLink } from "@lucide/svelte";
  import { onMount } from "svelte";
  import type { SignInStatus } from "../lib/api";
  import { t } from "../lib/i18n";
  import { forgeNames } from "../lib/vocabulary";

  const second = 1000;

  let {
    signIn,
    isCopied,
    oncopy,
    onreopen,
  }: {
    signIn: SignInStatus;
    isCopied: boolean;
    oncopy: () => void;
    onreopen: () => void;
  } = $props();

  let now = $state(Date.now());

  let remaining = $derived(Math.max(0, Date.parse(signIn.expiresAt) - now));
  let countdown = $derived(
    `${Math.floor(remaining / 60_000)}:${String(Math.floor((remaining % 60_000) / second)).padStart(2, "0")}`,
  );

  onMount(() => {
    const clock = setInterval(() => {
      now = Date.now();
    }, second);
    return () => clearInterval(clock);
  });
</script>

<div class="code-screen">
  {#if signIn.userCode}
    <p class="lead">{t("signIn.lead")}</p>
    <output class="code" aria-label={t("signIn.code")}>{signIn.userCode}</output>
    <button type="button" class="button" onclick={oncopy}>
      {#if isCopied}
        <Check size={16} />
        {t("signIn.copied")}
      {:else}
        <Copy size={16} />
        {t("signIn.copy")}
      {/if}
    </button>
  {:else}
    <p class="lead">{t("signIn.lead.browser")}</p>
  {/if}

  <p class="waiting" role="status">
    <span class="pulse" aria-hidden="true"></span>
    {#if remaining > 0}
      {t("signIn.waiting", { forge: forgeNames[signIn.forge], countdown })}
    {:else}
      {t(signIn.userCode ? "signIn.expired" : "signIn.expired.browser")}
    {/if}
  </p>

  <button type="button" class="link" onclick={onreopen}>
    {t("signIn.reopen")}
    <ExternalLink size={13} />
  </button>
</div>

<style>
  .code-screen {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 12px;
    padding: 12px 0 8px;
    text-align: center;
  }

  .lead {
    margin: 0;
    color: var(--label-secondary);
  }

  .code {
    padding: 10px 18px;
    border-radius: 12px;
    background: var(--fill);
    font: var(--type-code);
    letter-spacing: 0.08em;
    user-select: all;
    -webkit-user-select: all;
  }

  .waiting {
    display: flex;
    align-items: center;
    gap: 7px;
    margin: 6px 0 0;
    color: var(--label-secondary);
    font: var(--type-callout);
    font-variant-numeric: tabular-nums;
  }

  .pulse {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--accent);
    animation: pulse 1.4s ease-in-out infinite;
  }

  .link {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    padding: 0;
    border: 0;
    background: none;
    color: var(--accent-text);
    font: var(--type-callout);
  }

  .link:hover {
    text-decoration: underline;
  }

  @media (prefers-reduced-motion: reduce) {
    .pulse {
      animation: none;
    }
  }

  @keyframes pulse {
    50% {
      opacity: 0.25;
      transform: scale(0.7);
    }
  }
</style>
