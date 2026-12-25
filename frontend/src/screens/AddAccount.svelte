<script lang="ts">
  import { ChevronRight, ExternalLink } from "@lucide/svelte";
  import { untrack } from "svelte";
  import { Forge } from "../lib/api";
  import { type Key, t } from "../lib/i18n";
  import { useStore } from "../lib/store.svelte";
  import { forgeNames, hostOf, tokenPage, webHome } from "../lib/vocabulary";
  import ForgeBadge from "../ui/ForgeBadge.svelte";
  import HelpPopover from "../ui/HelpPopover.svelte";
  import Segmented from "../ui/Segmented.svelte";
  import Sheet from "../ui/Sheet.svelte";
  import GitHubCLILogins from "./GitHubCLILogins.svelte";
  import SignInCode from "./SignInCode.svelte";

  let { onclose }: { onclose: () => void } = $props();

  const store = useStore();

  const forges = [
    { value: Forge.GitHub, label: "GitHub" },
    { value: Forge.GitLab, label: t("addAccount.gitlab") },
  ];

  const scopes: Record<Forge, Key> = {
    [Forge.$zero]: "addAccount.scopes.github",
    [Forge.GitHub]: "addAccount.scopes.github",
    [Forge.GitLab]: "addAccount.scopes.gitlab",
  };

  let forge = $state(Forge.GitHub);
  let baseUrl = $state("");
  let token = $state("");
  let error = $state("");
  let signInFailure = $state("");
  let isBusy = $state(false);
  let isUsingToken = $state(false);
  let copiedCode = $state("");
  // Accounts present when this sheet first saw a sign-in running, to tell a new account from one signed in again.
  let accountsBeforeSignIn: Set<string> | null = null;

  let signIn = $derived(store.state.signIn);
  // Until the forge answers there is nothing to show but the button that was pressed.
  let isAwaitingBrowser = $derived(signIn.isActive && signIn.verificationUrl !== "");
  let canSignIn = $derived(store.state.signInForges.includes(forge));
  let isShowingTokenForm = $derived(!canSignIn || isUsingToken);
  let signInError = $derived(
    signInFailure ||
      (!signIn.isActive && signIn.forge === forge && signIn.error
        ? signIn.guidance || t("problems.failed", { source: t("addAccount.title") })
        : ""),
  );
  let tokenHost = $derived(hostOf(webHome(forge, baseUrl)));

  $effect(() => {
    if (signIn.isActive) {
      accountsBeforeSignIn ??= new Set(store.accounts.map((account) => account.id));
      if (signIn.userCode && untrack(() => copiedCode) !== signIn.userCode) {
        untrack(copyCode);
      }
      return;
    }
    if (accountsBeforeSignIn === null) {
      return;
    }
    const known = accountsBeforeSignIn;
    accountsBeforeSignIn = null;
    if (!signIn.signedIn) {
      return;
    }
    const isNew = store.accounts.some((account) => !known.has(account.id));
    store.announceOnReturn(
      t(isNew ? "addAccount.signedIn" : "addAccount.signedInAgain", { login: signIn.signedIn }),
    );
    onclose();
  });

  function signInStep(operation: Promise<void>) {
    signInFailure = "";
    operation.catch((failure) => {
      signInFailure = store.explain(t("addAccount.title"), failure);
    });
  }

  function openTokenPage() {
    error = "";
    store.open(tokenPage(forge, baseUrl)).catch((failure) => {
      error = store.explain(t("problems.source.openLink"), failure);
    });
  }

  function copyCode() {
    const code = signIn.userCode;
    copiedCode = code;
    store.copy(code).catch(() => {
      copiedCode = "";
    });
  }

  function close() {
    if (signIn.isActive || signIn.error) {
      void store.cancelSignIn();
    }
    onclose();
  }

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    isBusy = true;
    error = "";
    try {
      const added = await store.addAccount({ forge, baseUrl: baseUrl.trim(), token: token.trim() });
      if (added.isReplaced) {
        store.announce(t("addAccount.tokenReplaced", { login: added.login }));
      }
      onclose();
    } catch (failure) {
      error = store.explain(t("addAccount.title"), failure);
    }
    isBusy = false;
  }
</script>

<Sheet title={t("addAccount.title")} onclose={close}>
  {#if isAwaitingBrowser}
    <SignInCode
      {signIn}
      isCopied={copiedCode === signIn.userCode}
      oncopy={copyCode}
      onreopen={() => signInStep(store.open(signIn.verificationUrl))}
    />
    {#if signInFailure}
      <p class="error-text centered" role="alert">{signInFailure}</p>
    {/if}
  {:else}
    <GitHubCLILogins onadded={onclose} />
    <Segmented stretch label={t("addAccount.forge")} options={forges} bind:value={forge} />

    {#if canSignIn}
      <div class="help-label sign-in-row">
        <button
          type="button"
          class="button primary sign-in"
          disabled={signIn.isActive}
          onclick={() => signInStep(store.startSignIn(forge))}
        >
          <ForgeBadge {forge} size={20} />
          {#if signIn.isActive}
            {t("addAccount.connecting")}
          {:else if signInError}
            {t("addAccount.retry")}
          {:else}
            {t("addAccount.signIn", { forge: forgeNames[forge] })}
          {/if}
        </button>
        <HelpPopover
          title={t("common.help", {
            subject: t("addAccount.signIn", { forge: forgeNames[forge] }),
          })}
        >
          <p>{t("addAccount.signIn.hint")}</p>
          <p>
            {t(forge === Forge.GitHub ? "addAccount.signIn.repo" : "addAccount.signIn.gitlab")}
          </p>
        </HelpPopover>
      </div>
      {#if signInError}
        <p class="error-text" role="alert">{signInError}</p>
      {/if}

      <button
        type="button"
        class="disclosure"
        aria-expanded={isUsingToken}
        aria-controls="account-form"
        onclick={() => (isUsingToken = !isUsingToken)}
      >
        <ChevronRight size={14} />
        {t("addAccount.useToken")}
      </button>
    {/if}

    {#if isShowingTokenForm}
      <form id="account-form" onsubmit={submit}>
        <div class="help-label field-label">
          <label for="account-server"
            >{t("addAccount.server")}
            <span class="optional">{t("addAccount.optional")}</span></label
          >
          <HelpPopover title={t("common.help", { subject: t("addAccount.server") })}>
            <p>
              {t(forge === Forge.GitHub ? "addAccount.server.github" : "addAccount.server.gitlab")}
            </p>
          </HelpPopover>
        </div>
        <input
          id="account-server"
          class="text-field"
          bind:value={baseUrl}
          placeholder={hostOf(webHome(forge, ""))}
          autocomplete="off"
          autocapitalize="off"
          spellcheck="false"
        >
        <div class="help-label field-label">
          <label for="account-token">{t("addAccount.token")}</label>
          <HelpPopover title={t("common.help", { subject: t("addAccount.token") })}>
            <p>{t(scopes[forge])} {t("addAccount.token.keychain")}</p>
          </HelpPopover>
        </div>
        <input
          id="account-token"
          class="text-field"
          type="password"
          bind:value={token}
          autocomplete="off"
          spellcheck="false"
        >
        <button type="button" class="link" onclick={openTokenPage}>
          {t("addAccount.token.create", { host: tokenHost })}
          <ExternalLink size={13} />
        </button>
      </form>
    {/if}
  {/if}

  {#snippet footer()}
    {#if error && isShowingTokenForm && !isAwaitingBrowser}
      <p class="error-text" role="alert">{error}</p>
    {/if}
    <div class="buttons">
      {#if isAwaitingBrowser}
        <button type="button" class="button" onclick={() => signInStep(store.cancelSignIn())}>
          {t("common.cancel")}
        </button>
      {:else}
        <button type="button" class="button" onclick={close}>{t("common.cancel")}</button>
        {#if isShowingTokenForm}
          <button
            type="submit"
            form="account-form"
            class="button primary"
            disabled={isBusy || signIn.isActive || token.trim() === ""}
          >
            {isBusy ? t("addAccount.checking") : t("common.add")}
          </button>
        {/if}
      {/if}
    </div>
  {/snippet}
</Sheet>

<style>
  form {
    display: flex;
    flex-direction: column;
    padding-top: 2px;
  }

  .field-label {
    margin: 16px 0 6px;
    font: var(--type-callout);
    font-weight: 500;
  }

  label {
    margin: 0;
  }

  .optional {
    color: var(--label-secondary);
    font-weight: 400;
  }

  .sign-in {
    width: 100%;
    min-height: 40px;
    border-radius: 10px;
    font: var(--type-body);
    font-weight: 500;
    gap: 8px;
  }

  .sign-in-row {
    margin-top: 20px;
  }

  .centered {
    margin-top: 8px;
    text-align: center;
  }

  .error-text {
    margin: 0 0 8px;
  }

  .sign-in-row + .error-text {
    margin: 8px 0 0;
    text-align: center;
  }

  .disclosure {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    margin: 20px 0 0;
    padding: 0;
    border: 0;
    background: none;
    color: var(--label-secondary);
    font: var(--type-callout);
  }

  .disclosure:hover {
    color: var(--label);
  }

  .disclosure :global(svg) {
    transition: transform 200ms var(--spring);
  }

  .disclosure[aria-expanded="true"] :global(svg) {
    transform: rotate(90deg);
  }

  .link {
    display: inline-flex;
    align-self: flex-start;
    align-items: center;
    gap: 3px;
    margin-top: 8px;
    padding: 0;
    border: 0;
    background: none;
    color: var(--accent-text);
    font: var(--type-callout);
  }

  .link:hover {
    text-decoration: underline;
  }

  .buttons {
    display: flex;
    justify-content: flex-end;
    gap: 8px;
    width: 100%;
  }
</style>
