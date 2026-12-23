// Replays a state's steps inside the page; each engine's runner calls window.render and snapshots afterwards.
(() => {
  const timeout = 5000;
  const settle = 120;

  const pause = (milliseconds) => new Promise((resolve) => setTimeout(resolve, milliseconds));
  const textOf = (element) =>
    (element.getAttribute("aria-label") ?? element.textContent ?? "").replace(/\s+/g, " ").trim();

  function scope(within) {
    if (!within) {
      return document;
    }
    const group = [...document.querySelectorAll("fieldset")].find(
      (element) => element.getAttribute("aria-label") === within,
    );
    if (group) return group;
    const rows = [...document.querySelectorAll("li")].filter((row) =>
      row.textContent.includes(within),
    );
    return rows.at(-1) ?? document;
  }

  function control(name, within) {
    const candidates = [
      ...scope(within).querySelectorAll(
        "button, label, summary, [role='switch'], [role='menuitem']",
      ),
    ];
    return (
      candidates.find((element) => textOf(element) === name) ??
      candidates.find((element) => textOf(element).endsWith(name))
    );
  }

  async function until(find, description) {
    const deadline = performance.now() + timeout;
    for (;;) {
      const found = find();
      if (found) {
        return found;
      }
      if (performance.now() > deadline) {
        throw new Error(`render step timed out: ${description}`);
      }
      await pause(50);
    }
  }

  const actions = {
    async click(step) {
      const element = await until(() => control(step.click, step.in), step.click);
      element.focus();
      element.dispatchEvent(
        new MouseEvent("click", { bubbles: true, cancelable: true, detail: 1, view: window }),
      );
    },
    async fill(step) {
      const input = await until(() => document.querySelector(step.fill), step.fill);
      input.value = step.value;
      input.dispatchEvent(new Event("input", { bubbles: true }));
      input.dispatchEvent(new Event("change", { bubbles: true }));
    },
    async key(step) {
      for (let press = 0; press < (step.times ?? 1); press += 1) {
        const element = await until(() => control(step.on), step.on);
        element.focus();
        element.dispatchEvent(new KeyboardEvent("keydown", { key: step.key, bubbles: true }));
        await pause(settle);
      }
    },

    async waitFor(step) {
      await until(() => document.body.textContent.includes(step.waitFor), step.waitFor);
    },
    async waitForAbsent(step) {
      await until(
        () => !document.body.textContent.includes(step.waitForAbsent),
        `${step.waitForAbsent} absent`,
      );
    },
    async waitForEnabled(step) {
      await until(() => {
        const element = control(step.waitForEnabled, step.in);
        return element && !element.disabled && element.getAttribute("aria-disabled") !== "true"
          ? element
          : null;
      }, `${step.waitForEnabled} enabled`);
    },
    async scrollTo(step) {
      const element = await until(
        () =>
          [...document.querySelectorAll("main span, main p, main h2, main label")].find(
            (candidate) =>
              candidate.textContent.includes(step.scrollTo) &&
              ![...candidate.querySelectorAll("span, p, label")].some((inner) =>
                inner.textContent.includes(step.scrollTo),
              ),
          ),
        step.scrollTo,
      );
      element.scrollIntoView({ block: "center" });
    },
  };

  window.render = async (steps) => {
    const root = document.documentElement;
    try {
      await until(() => document.querySelector("main > *"), "app mounted");
      for (const step of steps) {
        const [action] = Object.keys(step).filter((key) => key in actions);
        await actions[action](step);
        await pause(settle);
      }
      // A focus ring left over from replayed clicks and keys would differ per engine; a pending confirmation is
      // the state on show, and losing focus withdraws it.
      if (!document.activeElement?.classList.contains("confirming")) {
        document.activeElement?.blur();
      }
      await pause(settle);
      root.dataset.render = "done";
    } catch (error) {
      root.dataset.render = `error: ${error.message}`;
      throw error;
    }
  };
})();
