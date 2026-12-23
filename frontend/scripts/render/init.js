// Injected before the app's own scripts in every engine, so all renders show the same instant and settle instantly.
(() => {
  const frozen = Date.parse("2026-10-14T10:00:00Z");
  const SystemDate = Date;
  globalThis.Date = class extends SystemDate {
    constructor(...parts) {
      if (parts.length === 0) {
        super(frozen);
      } else {
        super(...parts);
      }
    }

    static now() {
      return frozen;
    }
  };

  // Svelte transitions run as scripted animations the stylesheet below cannot stop; an engine rendering
  // offscreen may never advance them, so every engine is told the user prefers reduced motion.
  const systemMatchMedia = globalThis.matchMedia.bind(globalThis);
  globalThis.matchMedia = (query) => {
    const result = systemMatchMedia(query);
    if (!query.includes("prefers-reduced-motion")) {
      return result;
    }
    const matches = query.includes("reduce");
    return { ...result, media: query, matches, addEventListener() {}, removeEventListener() {} };
  };

  const style = `
    html { background: linear-gradient(160deg, #c9d6ea 0%, #e8dcef 55%, #f3e3d3 100%); }
    @media (prefers-color-scheme: dark) {
      html { background: linear-gradient(160deg, #1d2433 0%, #2b2136 55%, #33261f 100%); }
    }
    *, *::before, *::after { animation: none !important; transition: none !important; caret-color: transparent; }
  `;
  document.addEventListener("DOMContentLoaded", () => {
    const element = document.createElement("style");
    element.textContent = style;
    document.head.append(element);
  });
})();
