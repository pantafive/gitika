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
  async connect() {
    await tab("Settings");
    for (const client of ["Claude Code", "Codex"]) {
      const row = page.locator("li.agent").filter({ hasText: client });
      await row.getByRole("button", { name: "Connect", exact: true }).click();
      await row.getByText(/^(Connected|Needs approval)$/).waitFor({ timeout: 40000 });
    }
    await page.getByRole("switch", { name: "Open at login" }).click();
    await page.waitForTimeout(1000);
    await picture("window-agents");
  },
  async restarted() {
    await tab("Events");
    await page.getByText("Launch aborts at T-1").first().waitFor();
    await tab("Settings");
    await page.getByText("jane-doe").first().waitFor();
    await picture("window-after-restart");
  },
  async refresh() {
    await page.getByRole("button", { name: "Refresh" }).click();
    await page.keyboard.press("Escape");
  },
};
try {
  await steps[step]();
} catch (error) {
  await picture(`failed-${step}`);
  throw error;
} finally {
  await browser.close();
}
