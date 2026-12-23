import { mkdir, readFile } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { type PreviewServer, preview } from "vite";

const render = new URL("./render/", import.meta.url);
const output =
  process.env.RENDER_OUT ??
  join(
    process.env.RENDER_DIR ?? fileURLToPath(new URL("../../screenshots/", import.meta.url)),
    "chromium",
  );
const channel = process.env.RENDER_CHANNEL;
const port = 9246;
const viewport = { width: 460, height: 620 };
const schemes = ["light", "dark"] as const;

interface State {
  name: string;
  hash: string;
  scenarios?: string[];
  steps?: object[];
}

// The states a demo content module defines, else the few the built-in content can show.
const states: State[] = JSON.parse(
  await readFile(process.env.GITIKA_DEMO_STATES ?? new URL("states.json", render), "utf8"),
);
const init = await readFile(new URL("init.js", render), "utf8");
const driver = await readFile(new URL("driver.js", render), "utf8");

function startDemoServer(): Promise<PreviewServer> {
  return preview({
    mode: "demo",
    preview: { host: "127.0.0.1", port, strictPort: true },
    logLevel: "warn",
  });
}

await mkdir(output, { recursive: true });
const server = process.env.RENDER_URL ? undefined : await startDemoServer();
const origin = process.env.RENDER_URL ?? `http://127.0.0.1:${port}`;
// Headless Chromium hides scrollbars by default; WebView2 on Windows shows them.
const browser = await chromium.launch({
  ...(channel ? { channel } : {}),
  ignoreDefaultArgs: ["--hide-scrollbars"],
});
try {
  for (const scheme of schemes) {
    const context = await browser.newContext({
      viewport,
      deviceScaleFactor: 2,
      colorScheme: scheme,
      reducedMotion: "reduce",
    });
    await context.addInitScript(init);
    const page = await context.newPage();
    const errors: string[] = [];
    page.on("pageerror", (error) => errors.push(error.message));
    for (const [index, state] of states.entries()) {
      const query = new URLSearchParams([
        ["state", state.name],
        ...(state.scenarios ?? []).map((scenario) => ["demo", scenario]),
      ]);
      await page.goto(`${origin}/?${query}#${state.hash}`);
      await page.evaluate(driver);
      await page.evaluate((steps) => window.render(steps), state.steps ?? []);
      const file = join(
        output,
        `${scheme}-${String(index + 1).padStart(2, "0")}-${state.name}.png`,
      );
      await page.screenshot({ path: file });
    }
    await context.close();
    if (errors.length > 0) {
      throw new Error(`browser errors in ${scheme} mode:\n${errors.join("\n")}`);
    }
  }
  console.log(`chromium${channel ? ` (${channel})` : ""}: ${output}`);
} finally {
  await browser.close();
  if (server) {
    const { promise, resolve, reject } = Promise.withResolvers<void>();
    server.httpServer.close((error) => (error ? reject(error) : resolve()));
    await promise;
  }
}

declare global {
  interface Window {
    render(steps: object[]): Promise<void>;
  }
}
