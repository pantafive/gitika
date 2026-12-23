import type { HistoryCursors, HistoryPage, Item } from "./api.ts";

export interface History {
  items: Item[];
  next: HistoryCursors;
  errors: Record<string, string>;
  error: string;
  detailError: string;
  isLoading: boolean;
  isLoaded: boolean;
  updatedAt: number;
  isRefreshing: boolean;
  isStale: boolean;
}

const empty = (): History => ({
  items: [],
  next: {},
  errors: {},
  error: "",
  detailError: "",
  isLoading: false,
  isLoaded: false,
  updatedAt: 0,
  isRefreshing: false,
  isStale: false,
});

function key(item: Item): string {
  return JSON.stringify([item.notification.account, item.notification.id]);
}

function merge(earlier: Item[], page: Item[]): Item[] {
  const rows = new Map([...earlier, ...page].map((item) => [key(item), item]));
  return [...rows.values()].sort(
    (a, b) =>
      Date.parse(b.notification.updatedAt) - Date.parse(a.notification.updatedAt) ||
      (a.notification.account < b.notification.account
        ? -1
        : a.notification.account > b.notification.account
          ? 1
          : 0) ||
      (a.notification.id < b.notification.id ? -1 : a.notification.id > b.notification.id ? 1 : 0),
  );
}

// One first page per current account context survives view exits; traversal pages do not.
export class HistoryLoader {
  value: History = empty();
  #generation = 0;
  #viewGeneration = 0;
  #firstVersion = 0;
  #first: History | null = null;
  #firstRequest: Promise<void> | null = null;
  #isOpen = false;
  #dirty = false;
  #failures = 0;
  #retryAt = 0;
  #failedFirst = false;
  #enrichment: Promise<void> = Promise.resolve();
  readonly #enrich?: (cursors: HistoryCursors) => Promise<HistoryPage>;
  readonly #fetch: (cursors: HistoryCursors) => Promise<HistoryPage>;
  readonly #changed: (value: History) => void;

  constructor(
    fetch: (cursors: HistoryCursors) => Promise<HistoryPage>,
    changed: (value: History) => void,
    enrich?: (cursors: HistoryCursors) => Promise<HistoryPage>,
  ) {
    this.#fetch = fetch;
    this.#changed = changed;
    this.#enrich = enrich;
  }

  #publish(value: History): void {
    this.value = value;
    this.#changed(value);
  }

  #stale(): boolean {
    return this.#dirty || (!!this.#first && Date.now() - this.#first.updatedAt >= 60_000);
  }

  invalidate(): void {
    this.#generation += 1;
    this.#viewGeneration += 1;
    this.#firstVersion += 1;
    this.#first = null;
    this.#firstRequest = null;
    this.#dirty = false;
    this.#failures = 0;
    this.#retryAt = 0;
    this.#failedFirst = false;
    this.#publish(empty());
  }

  close(): void {
    this.#isOpen = false;
    this.#viewGeneration += 1;
    if (this.#first) {
      this.#publish({ ...this.#first, isStale: this.#stale() });
    } else {
      this.#publish({ ...empty(), error: this.value.error });
    }
  }

  // Called after account initialization and on the app clock, never for subsequent pages.
  warm(force = false): Promise<void> {
    if (this.#firstRequest) return this.#firstRequest;
    if (!force && (Date.now() < this.#retryAt || (this.#first && !this.#stale()))) {
      return Promise.resolve();
    }
    const generation = this.#generation;
    const request = this.#loadFirst(generation).finally(() => {
      if (generation === this.#generation) this.#firstRequest = null;
    });
    this.#firstRequest = request;
    return request;
  }

  async open(): Promise<void> {
    this.#isOpen = true;
    this.#viewGeneration += 1;
    if (this.#first) {
      this.#publish({ ...this.#first, isStale: this.#stale(), isRefreshing: !!this.#firstRequest });
      void this.warm();
      return;
    }
    if (this.#firstRequest) this.#publish({ ...this.value, isLoading: true });
    await this.warm();
  }

  refresh(): Promise<void> {
    return this.warm(true);
  }

  async more(): Promise<void> {
    if (this.value.isLoading || this.value.isRefreshing) return;
    if (this.#failedFirst || !this.#first) {
      await this.refresh();
      return;
    }
    if (!Object.keys(this.value.next).length) return;
    const generation = this.#generation;
    const view = this.#viewGeneration;
    this.#publish({ ...this.value, isLoading: true, error: "" });
    try {
      const page = await this.#fetch(this.value.next);
      if (generation !== this.#generation || view !== this.#viewGeneration) return;
      this.#publish({
        ...this.value,
        items: merge(this.value.items, page.items),
        next: page.next,
        errors: page.errors,
        error: "",
        isLoading: false,
      });
      this.#details(page, generation, view);
    } catch (error) {
      if (generation !== this.#generation || view !== this.#viewGeneration) return;
      this.#publish({ ...this.value, error: message(error), isLoading: false });
    }
  }

  async #loadFirst(generation: number): Promise<void> {
    this.#publish({
      ...this.value,
      isLoading: !this.#first && this.#isOpen,
      isRefreshing: !!this.#first,
      isStale: this.#stale(),
    });
    try {
      const page = await this.#fetch({});
      if (generation !== this.#generation) return;
      const failed = new Set(Object.keys(page.errors));
      const retained =
        this.#first?.items.filter((row) => failed.has(row.notification.account)) ?? [];
      const next = { ...page.next };
      for (const account of failed) {
        if (this.#first?.next[account] !== undefined) next[account] = this.#first.next[account];
      }
      this.#failedFirst = failed.size > 0;
      this.#dirty = this.#failedFirst;
      this.#backoff(this.#failedFirst);
      this.#first = {
        ...empty(),
        items: merge(retained, page.items),
        next,
        errors: page.errors,
        isLoaded: true,
        isStale: this.#dirty,
        updatedAt: failed.size ? (this.#first?.updatedAt ?? 0) : Date.now(),
      };
      this.#firstVersion += 1;
      this.#viewGeneration += 1;
      this.#publish(this.#first);
      this.#details(page, generation);
    } catch (error) {
      if (generation !== this.#generation) return;
      this.#failedFirst = true;
      this.#dirty = true;
      this.#backoff(true);
      if (this.#first) this.#first = { ...this.#first, error: message(error), isStale: true };
      this.#publish({
        ...this.value,
        error: message(error),
        isStale: !!this.#first,
        isLoading: false,
        isRefreshing: false,
      });
    }
  }

  #backoff(failed: boolean): void {
    this.#failures = failed ? this.#failures + 1 : 0;
    this.#retryAt = failed ? Date.now() + Math.min(30_000 * 2 ** (this.#failures - 1), 300_000) : 0;
  }

  #details(page: HistoryPage, generation: number, view?: number): void {
    if (!page.details || !Object.keys(page.details).length || !this.#enrich) return;
    const details = page.details;
    const firstVersion = this.#firstVersion;
    const current = () =>
      generation === this.#generation &&
      (view === undefined ? firstVersion === this.#firstVersion : view === this.#viewGeneration);
    this.#enrichment = this.#enrichment
      .then(async () => {
        if (!current()) return;
        const enriched = await this.#enrich?.(details);
        if (!current() || !enriched) return;
        const updates = new Map(enriched.items.map((row) => [key(row), row]));
        const update = (rows: Item[]) => rows.map((row) => updates.get(key(row)) ?? row);
        const detailError = Object.values(enriched.errors).join("; ");
        if (view === undefined && this.#first)
          this.#first = { ...this.#first, items: update(this.#first.items), detailError };
        this.#publish({ ...this.value, items: update(this.value.items), detailError });
      })
      .catch((error) => {
        if (!current()) return;
        if (view === undefined && this.#first)
          this.#first = { ...this.#first, detailError: message(error) };
        this.#publish({ ...this.value, detailError: message(error) });
      });
  }
}

function message(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}
