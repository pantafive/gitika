interface GoRules {
  patternError(pattern: string): string;
  search(pattern: string, text: string): boolean;
  glob(pattern: string, text: string): boolean;
  validateRules(rulesJSON: string): string;
}

interface GoRuntime {
  importObject: WebAssembly.Imports;
  run(instance: WebAssembly.Instance): Promise<void>;
}

declare global {
  var Go: (new () => GoRuntime) | undefined;
  var gitikaRules: unknown;
  var gitikaRulesReady: (() => void) | undefined;
}

// Plain Node tests need only this built-in filesystem API; browser builds never enter the file branch.
declare const process: {
  getBuiltinModule(name: "node:fs"): {
    readFileSync(path: URL): Uint8Array<ArrayBuffer>;
  };
};

function isGoRules(value: unknown): value is GoRules {
  return (
    typeof value === "object" &&
    value !== null &&
    "patternError" in value &&
    typeof value.patternError === "function" &&
    "search" in value &&
    typeof value.search === "function" &&
    "glob" in value &&
    typeof value.glob === "function" &&
    "validateRules" in value &&
    typeof value.validateRules === "function"
  );
}

async function loadRules(): Promise<GoRules> {
  const runtimeURL = new URL("../../.generated/rules/wasm_exec.js", import.meta.url);
  const wasmURL = new URL("../../.generated/rules/rules.wasm", import.meta.url);
  if (runtimeURL.protocol === "file:") {
    // The generated SDK is a platform-specific asset, not an application module.
    await import(/* @vite-ignore */ runtimeURL.href);
  } else {
    const { promise, resolve, reject } = Promise.withResolvers<void>();
    const script = document.createElement("script");
    script.src = runtimeURL.href;
    script.onload = () => resolve();
    script.onerror = () => reject(new Error("Cannot load the Go rules runtime"));
    document.head.append(script);
    await promise;
  }
  if (!globalThis.Go) throw new Error("The Go rules runtime did not initialize");
  const go = new globalThis.Go();
  let bytes: ArrayBuffer | Uint8Array<ArrayBuffer>;
  if (wasmURL.protocol === "file:") {
    bytes = process.getBuiltinModule("node:fs").readFileSync(wasmURL);
  } else {
    const response = await fetch(wasmURL);
    if (!response.ok) throw new Error(`Cannot load Go rules: HTTP ${response.status}`);
    bytes = await response.arrayBuffer();
  }
  const { instance } = await WebAssembly.instantiate(bytes, go.importObject);
  const { promise: ready, resolve } = Promise.withResolvers<void>();
  globalThis.gitikaRulesReady = resolve;
  try {
    await Promise.race([
      ready,
      go.run(instance).then(() => {
        throw new Error("The Go rules runtime exited before becoming ready");
      }),
    ]);
  } finally {
    delete globalThis.gitikaRulesReady;
  }
  if (!isGoRules(globalThis.gitikaRules)) throw new Error("The Go rules API did not initialize");
  return globalThis.gitikaRules;
}

export const goRules = await loadRules();
