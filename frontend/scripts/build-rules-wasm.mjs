import { execFileSync } from "node:child_process";
import { mkdir, readFile, rename, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

// Only demo, test, and screenshot entry points invoke this helper. Native and
// production frontend builds neither require Go/Wasm artifacts nor bundle them.
const root = fileURLToPath(new URL("../../", import.meta.url));
const output = fileURLToPath(new URL("../.generated/rules/", import.meta.url));
const pins = await readFile(new URL("../../mise.toml", import.meta.url), "utf8");
const version = pins.match(/^go\s*=\s*"(\d+\.\d+\.\d+)"\s*$/m)?.[1];
if (!version) throw new Error("Cannot read the Go version from mise.toml");
const environment = { ...process.env, GOTOOLCHAIN: `go${version}` };
delete environment.GOROOT;
const goroot = execFileSync("go", ["env", "GOROOT"], {
  cwd: root,
  env: environment,
  encoding: "utf8",
}).trim();
const go = join(goroot, "bin", process.platform === "win32" ? "go.exe" : "go");

await mkdir(output, { recursive: true });
execFileSync(
  go,
  [
    "build",
    "-trimpath",
    "-buildvcs=false",
    "-ldflags=-s -w",
    "-o",
    join(output, "rules.wasm"),
    "./cmd/ruleswasm",
  ],
  {
    cwd: root,
    env: {
      ...process.env,
      GOROOT: goroot,
      GOTOOLCHAIN: "local",
      GOOS: "js",
      GOARCH: "wasm",
      CGO_ENABLED: "0",
    },
    stdio: "inherit",
  },
);
// Publish the matching SDK runtime without copying module-cache read-only permissions.
const runtime = join(output, "wasm_exec.js");
const pending = `${runtime}.${process.pid}.tmp`;
await writeFile(pending, await readFile(join(goroot, "lib", "wasm", "wasm_exec.js")));
await rename(pending, runtime);
