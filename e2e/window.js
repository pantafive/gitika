// Drives the app's window on Windows over the debugging port of WebView2. usage: node window.js <port> <step> <folder> [forge]
import { chromium } from "playwright-core";

const [port, step, folder, forge] = process.argv.slice(2);
const browser = await chromium.connectOverCDP(`http://127.0.0.1:${port}`);
const page = browser.contexts()[0].pages()[0];
page.setDefaultTimeout(20000);
const picture = (name) => page.screenshot({ path: `${folder}/${name}.png` });
const tab = (name) => page.getByRole("radio", { name }).check({ force: true });

const steps = {
  async account() {
    await picture("window-first-start");
    await tab("Settings");
    await page.getByRole("button", { name: "Add account" }).first().click();
    const disclosure = page.getByRole("button", { name: "Use a token instead" });
    if (await disclosure.isVisible()) await disclosure.click();
    await page.locator("#account-server").fill(forge);
    await page.locator("#account-token").fill("ghp-example");
    await picture("window-add-account");
    await page.getByRole("button", { name: "Add", exact: true }).click();
    await page.getByText("jane-doe").first().waitFor();
    await picture("window-account");
    await tab("Events");
    await page.getByText("Launch aborts at T-1").first().waitFor();
    await picture("window-events");
  },
  async connect(first = "Connect") {
    await tab("Events");
    await tab("Settings");
    for (const client of ["Claude Code", "Codex"]) {
      const row = page.locator("li.agent").filter({ hasText: client });
      const connect = async (button) => {
        await row.getByRole("button", { name: button, exact: true }).click({ timeout: 40000 });
        await row.getByText(/^(Connected|Needs approval)$/).waitFor({ timeout: 40000 });
      };
      await connect(first);
      await row.getByRole("button", { name: "Disconnect", exact: true }).click();
      await row.getByText("Not connected", { exact: true }).waitFor({ timeout: 40000 });
      await connect("Connect");
    }
    if (first === "Connect") await page.getByRole("switch", { name: "Open at login" }).click();
    await page.waitForTimeout(1000);
    await picture("window-agents");
  },
  // WSL has the agents too and started after they were connected on Windows.
  "found-later": () => steps.connect("Update"),
  async stopped() {
    await tab("Events");
    await tab("Settings");
    for (const client of ["Claude Code", "Codex"]) {
      const row = page.locator("li.agent").filter({ hasText: client });
      await row.getByText("Connected", { exact: true }).waitFor({ timeout: 40000 });
      await row.getByRole("button", { name: "Disconnect", exact: true }).waitFor();
    }
    await picture("window-agents-of-stopped-wsl");
  },
  // In WSL the agents look for their settings elsewhere than when they were connected.
  async moved() {
    await tab("Events");
    await tab("Settings");
    for (const client of ["Claude Code", "Codex"]) {
      const row = page.locator("li.agent").filter({ hasText: client });
      await row.getByRole("button", { name: "Update", exact: true }).click({ timeout: 40000 });
      await row.getByText(/^(Connected|Needs approval)$/).waitFor({ timeout: 60000 });
    }
  },
  async restarted() {
    await tab("Events");
    await page.getByText("Launch aborts at T-1").first().waitFor();
    await tab("Settings");
    await page.getByText("jane-doe").first().waitFor();
    await picture("window-after-restart");
  },
  async nothing() {},
  async "row-menu"() {
    await tab("Events");
    await page.locator(".row").first().hover();
    await page.getByRole("button", { name: "More actions" }).first().click();
    await page.getByRole("menu").waitFor();
  },
  async "quick-links"() {
    await page.locator(".quick-links").click();
    await page.getByRole("menu").waitFor();
  },
  async "rule-editor"() {
    await tab("Rules");
    await page.getByRole("button", { name: "New rule" }).click();
    await page.locator("dialog[open]").waitFor();
  },
  async "help-over-rule-editor"() {
    await steps["rule-editor"]();
    await page.locator("dialog[open] .help-trigger").first().click();
    await page.locator("dialog[open]").nth(1).waitFor();
  },
  async help() {
    await tab("Settings");
    await page.locator(".help-trigger").first().click();
    await page.locator("dialog[open]").waitFor();
  },
  // The app starts again as the next version, which ends this connection.
  async update() {
    await tab("Settings");
    const button = page.getByRole("button", { name: /^Update to / });
    await button.scrollIntoViewIfNeeded();
    await picture("window-a-new-version");
    await button.click();
    await page.waitForEvent("close", { timeout: 120000 });
  },
  async updated() {
    await tab("Settings");
    await page.getByText("jane-doe").first().waitFor();
    for (const client of ["Claude Code", "Codex"]) {
      const row = page.locator("li.agent").filter({ hasText: client });
      await row.getByText(/^(Connected|Needs approval)$/).waitFor({ timeout: 40000 });
    }
    const version = page.getByText("9.0.1", { exact: true });
    await version.scrollIntoViewIfNeeded();
    await picture("window-the-new-version");
  },
  async refresh() {
    await page.getByRole("button", { name: "Refresh" }).click();
    await page.keyboard.press("Escape");
  },
};
try {
  await steps[step]();
} catch (error) {
  await picture(`failed-${step}`).catch(() => {});
  throw error;
} finally {
  await browser.close();
}
