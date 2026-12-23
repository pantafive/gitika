import assert from "node:assert/strict";
import { test } from "node:test";
import type { HistoryPage, Item } from "../src/lib/api.ts";
import { HistoryLoader } from "../src/lib/history.ts";

function row(
  id: string,
  account = "github:example.test:jane-doe",
  updatedAt = "2026-01-01T00:00:00Z",
): Item {
  return { notification: { id, account, updatedAt, read: false } } as Item;
}
const page = (items: Item[], next = {}, errors = {}): HistoryPage => ({ items, next, errors });
function pending<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<T>((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { promise, resolve, reject };
}

test("large archive loads only one bounded page until requested, merges overlaps and ties", async () => {
  const archive = Array.from({ length: 100_000 }, (_, i) => row(String(i).padStart(6, "0")));
  const calls: unknown[] = [];
  const loader = new HistoryLoader(
    async (cursor) => {
      calls.push(cursor);
      const offset = Number(cursor.account ?? 0);
      return page(archive.slice(offset, offset + 20).reverse(), { account: String(offset + 19) });
    },
    () => {},
  );
  await loader.open();
  assert.equal(loader.value.items.length, 20);
  assert.deepEqual(calls, [{}]);
  await loader.more();
  assert.equal(loader.value.items.length, 39);
  assert.deepEqual(
    loader.value.items.map((i) => i.notification.id),
    archive.slice(0, 39).map((i) => i.notification.id),
  );
  assert.deepEqual(calls, [{}, { account: "19" }]);
});

test("concurrent scrolls share a page", async () => {
  const next = pending<HistoryPage>();
  let calls = 0;
  const loader = new HistoryLoader(
    async () => (++calls === 1 ? page([row("a")], { account: "2" }) : next.promise),
    () => {},
  );
  await loader.open();
  const loading = loader.more();
  await loader.more();
  next.resolve(page([row("a"), row("b")]));
  await loading;
  assert.equal(calls, 2);
  assert.equal(loader.value.items.length, 2);
  await loader.more();
  assert.equal(calls, 2);
});

test("reset rejects an old success or rejection after tab/account/rules changes", async () => {
  for (const reject of [false, true]) {
    const old = pending<HistoryPage>();
    let calls = 0;
    const loader = new HistoryLoader(
      async () => (++calls === 1 ? old.promise : page([row("new")])),
      () => {},
    );
    const loading = loader.open();
    loader.invalidate();
    await loader.open();
    if (reject) old.reject(new Error("obsolete"));
    else old.resolve(page([row("old")], { account: "2" }));
    await loading;
    assert.deepEqual(
      loader.value.items.map((i) => i.notification.id),
      ["new"],
    );
    assert.equal(loader.value.error, "");
    assert.equal(loader.value.isLoading, false);
  }
});

test("transport failures release loading and retry the same cursor without losing rows", async () => {
  const calls: unknown[] = [];
  const loader = new HistoryLoader(
    async (cursor) => {
      calls.push(cursor);
      if (calls.length === 1) return page([row("a")], { account: "2" });
      if (calls.length === 2) throw new Error("offline");
      return page([row("b")]);
    },
    () => {},
  );
  await loader.open();
  await loader.more();
  assert.equal(loader.value.error, "offline");
  assert.equal(loader.value.isLoading, false);
  assert.equal(loader.value.items.length, 1);
  await loader.more();
  assert.deepEqual(calls, [{}, { account: "2" }, { account: "2" }]);
  assert.equal(loader.value.error, "");
  assert.equal(loader.value.items.length, 2);
});

test("initial failure retries the first page and recovered account errors disappear", async () => {
  let calls = 0;
  const loader = new HistoryLoader(
    async () => {
      calls++;
      if (calls === 1) throw new Error("offline");
      if (calls === 2) return page([], { account: "" }, { account: "rate limited" });
      return page([row("a")]);
    },
    () => {},
  );
  await loader.open();
  assert.equal(loader.value.isLoaded, false);
  assert.equal(loader.value.isLoading, false);
  await loader.more();
  assert.deepEqual(loader.value.errors, { account: "rate limited" });
  await loader.more();
  assert.deepEqual(loader.value.errors, {});
  assert.deepEqual(loader.value.next, {});
});

test("blocked enrichment never gates basic rows and updates only the same loaded rows", async () => {
  const details = pending<HistoryPage>();
  const loader = new HistoryLoader(
    async () => ({ ...page([row("a")]), details: { account: "loaded-page" } }),
    () => {},
    async () => details.promise,
  );
  await loader.open();
  assert.equal(loader.value.isLoading, false);
  assert.equal(loader.value.isLoaded, true);
  assert.deepEqual(
    loader.value.items.map((r) => r.notification.id),
    ["a"],
  );
  details.resolve(
    page([
      { ...row("a"), notification: { ...row("a").notification, title: "Enriched" } },
      row("not-loaded"),
    ]),
  );
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(loader.value.items.length, 1);
  assert.equal(loader.value.items[0].notification.title, "Enriched");
});

test("obsolete details cannot alter a fresh traversal and failures preserve basic rows", async () => {
  const details = pending<HistoryPage>();
  let calls = 0;
  const loader = new HistoryLoader(
    async () => ({ ...page([row(++calls === 1 ? "old" : "new")]), details: { account: "page" } }),
    () => {},
    async () => {
      if (calls === 1) return details.promise;
      throw new Error("details unavailable");
    },
  );
  await loader.open();
  await new Promise((resolve) => setImmediate(resolve));
  loader.invalidate();
  await loader.open();
  details.resolve(page([row("old")]));
  await new Promise((resolve) => setImmediate(resolve));
  assert.deepEqual(
    loader.value.items.map((r) => r.notification.id),
    ["new"],
  );
  assert.equal(loader.value.detailError, "details unavailable");
  assert.equal(loader.value.error, "");
  assert.equal(loader.value.isLoading, false);
});

test("warm first page opens synchronously without another fetch or waiting for details", async (t) => {
  const details = pending<HistoryPage>();
  let calls = 0;
  const loader = new HistoryLoader(
    async () => {
      calls++;
      return { ...page([row("cached")], { account: "2" }), details: { account: "first" } };
    },
    () => {},
    async () => details.promise,
  );
  await loader.warm();
  const started = performance.now();
  const opened = loader.open();
  assert.deepEqual(
    loader.value.items.map((r) => r.notification.id),
    ["cached"],
  );
  assert.equal(loader.value.isLoading, false);
  await opened;
  assert.equal(calls, 1);
  t.diagnostic(
    `warm open=${(performance.now() - started).toFixed(3)}ms, list requests=${calls}, optional details still blocked`,
  );
  loader.close();
  details.resolve(
    page([
      { ...row("cached"), notification: { ...row("cached").notification, title: "Warm details" } },
    ]),
  );
  await new Promise((resolve) => setImmediate(resolve));
  await loader.open();
  assert.equal(loader.value.items[0].notification.title, "Warm details");
  assert.equal(calls, 1);
});

test("only the first page stays cached on exit and repeated warming never follows next", async () => {
  const calls: unknown[] = [];
  const loader = new HistoryLoader(
    async (cursor) => {
      calls.push(cursor);
      return cursor.account ? page([row("older")]) : page([row("newest")], { account: "2" });
    },
    () => {},
  );
  await loader.warm();
  await loader.warm();
  await loader.open();
  assert.deepEqual(calls, [{}]);
  await loader.more();
  assert.equal(loader.value.items.length, 2);
  loader.close();
  await loader.open();
  assert.deepEqual(
    loader.value.items.map((r) => r.notification.id),
    ["newest"],
  );
  assert.deepEqual(loader.value.next, { account: "2" });
  assert.equal(calls.length, 2);
});

test("stale cache opens immediately, shares one revalidation and never clears visible rows", async (t) => {
  t.mock.timers.enable({ apis: ["Date"], now: new Date("2026-01-01T12:00:00Z") });
  const update = pending<HistoryPage>();
  let calls = 0;
  const sizes: number[] = [];
  const loader = new HistoryLoader(
    async () => (++calls === 1 ? page([row("old")]) : update.promise),
    (state) => sizes.push(state.items.length),
  );
  await loader.warm();
  sizes.length = 0;
  t.mock.timers.tick(60_000);
  await loader.open();
  assert.equal(loader.value.items[0].notification.id, "old");
  assert.equal(loader.value.isRefreshing, true);
  assert.equal(loader.value.isStale, true);
  loader.close();
  await loader.open();
  const refresh = loader.warm();
  assert.equal(calls, 2);
  update.resolve(page([row("fresh")]));
  await refresh;
  assert.equal(loader.value.items[0].notification.id, "fresh");
  assert.equal(loader.value.isStale, false);
  assert.equal(loader.value.isRefreshing, false);
  assert.ok(sizes.every((size) => size === 1));
});

test("offline cache retains freshness time, backs off automatic retries and permits explicit retry", async (t) => {
  t.mock.timers.enable({ apis: ["Date"], now: new Date("2026-01-01T12:00:00Z") });
  let calls = 0;
  const loader = new HistoryLoader(
    async () => {
      if (++calls === 1) return page([row("cached")]);
      if (calls < 4) throw new Error("offline");
      return page([row("recovered")]);
    },
    () => {},
  );
  await loader.warm();
  const updatedAt = loader.value.updatedAt;
  t.mock.timers.tick(60_000);
  await loader.warm();
  assert.equal(loader.value.updatedAt, updatedAt);
  assert.equal(loader.value.error, "offline");
  assert.equal(loader.value.items[0].notification.id, "cached");
  for (let i = 0; i < 10; i++) {
    loader.close();
    await loader.open();
    await loader.warm();
  }
  assert.equal(calls, 2);
  t.mock.timers.tick(30_000);
  await loader.warm();
  assert.equal(calls, 3);
  t.mock.timers.tick(30_000);
  await loader.warm();
  assert.equal(calls, 3);
  await loader.more();
  assert.equal(calls, 4);
  assert.equal(loader.value.error, "");
  assert.equal(loader.value.items[0].notification.id, "recovered");
});

test("closing fences later pages but an in-flight first-page warm-up remains reusable", async () => {
  const first = pending<HistoryPage>();
  const later = pending<HistoryPage>();
  let calls = 0;
  const loader = new HistoryLoader(
    async () => (++calls === 1 ? first.promise : later.promise),
    () => {},
  );
  const warm = loader.warm();
  const opening = loader.open();
  loader.close();
  first.resolve(page([row("first")], { account: "2" }));
  await warm;
  await opening;
  await loader.open();
  const loadingMore = loader.more();
  loader.close();
  later.resolve(page([row("obsolete")], { account: "3" }));
  await loadingMore;
  await loader.open();
  assert.deepEqual(
    loader.value.items.map((r) => r.notification.id),
    ["first"],
  );
  assert.deepEqual(loader.value.next, { account: "2" });
  assert.equal(calls, 2);
});

test("account/context invalidation cannot leak the previous warm response", async () => {
  const old = pending<HistoryPage>();
  let calls = 0;
  const loader = new HistoryLoader(
    async () => (++calls === 1 ? old.promise : page([row("new", "account-b")])),
    () => {},
  );
  const warming = loader.warm();
  loader.invalidate();
  await loader.warm();
  old.resolve(page([row("private-old", "account-a")]));
  await warming;
  await loader.open();
  assert.deepEqual(
    loader.value.items.map((r) => r.notification.account),
    ["account-b"],
  );
  assert.equal(calls, 2);
});

test("partial refresh preserves failed account rows while updating successful accounts", async () => {
  let calls = 0;
  const loader = new HistoryLoader(
    async () => {
      calls++;
      if (calls === 1)
        return page([row("a-old", "account-a"), row("b-old", "account-b")], {
          "account-a": "2",
          "account-b": "2",
        });
      if (calls === 2)
        return page([row("b-new", "account-b")], { "account-a": "" }, { "account-a": "offline" });
      return page([row("a-new", "account-a"), row("b-new", "account-b")]);
    },
    () => {},
  );
  await loader.warm();
  const updatedAt = loader.value.updatedAt;
  await loader.refresh();
  assert.deepEqual(
    loader.value.items.map((r) => r.notification.id),
    ["a-old", "b-new"],
  );
  assert.deepEqual(loader.value.next, { "account-a": "2" });
  assert.equal(loader.value.updatedAt, updatedAt);
  assert.equal(loader.value.isStale, true);
  await loader.more();
  assert.deepEqual(
    loader.value.items.map((r) => r.notification.id),
    ["a-new", "b-new"],
  );
  assert.deepEqual(loader.value.errors, {});
});
