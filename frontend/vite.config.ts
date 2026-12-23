import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { svelte } from "@sveltejs/vite-plugin-svelte";
import wails from "@wailsio/runtime/plugins/vite";
import { defineConfig, searchForWorkspaceRoot } from "vite";

const lib = fileURLToPath(new URL("./src/lib/", import.meta.url));
// What fills the demo backend: the module GITIKA_DEMO_CONTENT names, else one account and nothing else.
const demoContent = process.env.GITIKA_DEMO_CONTENT ?? join(lib, "demo-minimal.ts");
// Where renders go: the demo site in .site/, each engine's screenshots beside it.
const renderDir =
  process.env.RENDER_DIR ?? fileURLToPath(new URL("../screenshots/", import.meta.url));

export default defineConfig(({ mode }) => ({
  resolve: {
    alias: [
      { find: "$demo-content", replacement: demoContent },
      // Lets a content module outside the repository import the engine and its types.
      { find: /^@gitika\//, replacement: lib },
    ],
  },
  server: {
    host: "127.0.0.1",
    port: Number(process.env.WAILS_VITE_PORT) || 9245,
    strictPort: true,
    fs: { allow: [searchForWorkspaceRoot(process.cwd()), dirname(demoContent)] },
  },
  ...(mode === "demo" ? { build: { outDir: join(renderDir, ".site"), emptyOutDir: true } } : {}),
  plugins: [svelte(), wails("./bindings")],
}));
