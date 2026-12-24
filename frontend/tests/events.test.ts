import assert from "node:assert/strict";
import { test } from "node:test";
import type { Cause, Cleared, Departure, Item, WorkItem, WorkReason } from "../src/lib/api.ts";
import {
  type Event,
  type EventFilter,
  filterEvents,
  isFiltered,
  noFilter,
  repositoriesOf,
  type Sources,
  streamOf,
} from "../src/lib/events.ts";

const jane = "github:api.github.com:jane-doe";
const work = "gitlab:gitlab.example.com:jane-doe";

function item(
  id: string,
  minute: number,
  change: Record<string, unknown> = {},
  account = jane,
): Item {
  return {
    notification: {
      id,
      account,
      repository: "octo-org/rocket",
      number: Number(id.replace(/\D/g, "")) || 1,
      title: `Notification ${id}`,
      subject: "pull_request",
      reason: "subscribed",
      rawReason: "",
      event: "other",
      actor: { login: "mary-major", isBot: false },
      author: { login: "richard-roe", isBot: false },
      url: `https://github.com/octo-org/rocket/pull/${id}`,
      updatedAt: at(minute),
      ...change,
    },
    verdict: { inbox: "show", banner: false, mark_read: false },
  } as unknown as Item;
}

function at(minute: number): string {
  return new Date(Date.UTC(2026, 11, 1, 12, minute)).toISOString();
}

function departure(number: number, minute: number, reasons: string[]): Departure {
  return {
    item: {
      account: jane,
      repository: "octo-org/rocket",
      subject: "pull_request",
      number,
      title: "Add a retry budget",
      author: "jane-doe",
      url: `https://github.com/octo-org/rocket/pull/${number}`,
      reasons: [],
      updatedAt: at(0),
    } as unknown as WorkItem,
    reasons: reasons as WorkReason[],
    at: at(minute),
  };
}

function sources(change: Partial<Sources> = {}): Sources {
  return {
    items: [],
    history: { items: [], next: {}, isLoaded: true },
    cleared: [],
    departures: [],
    ...change,
  };
}

const keys = (events: Event[]) =>
  events.map((event) =>
    event.type === "notification"
      ? event.item.notification.id
      : `left #${event.departure.item.number}`,
  );

test("one stream, newest first, across live rows, the archive, cleared rows and departures", () => {
  const events = streamOf(
    sources({
      items: [item("1", 30)],
      history: { items: [item("2", 20)], next: {}, isLoaded: true },
      cleared: [{ item: item("3", 10), cause: "merged" as Cause } as Cleared],
      departures: [departure(4, 40, ["ciFailed"])],
    }),
  );

  assert.deepEqual(keys(events), ["left #4", "1", "2", "3"]);
  assert.equal(events[3]?.type === "notification" && events[3].cause, "merged");
});

test("the same notification shows once: the newer copy, and on a tie the live one", () => {
  const live = item("1", 10, { title: "Live" });
  const archived = item("1", 10, { title: "Archived" });
  const newer = item("2", 30, { title: "Newer archive" });

  const events = streamOf(
    sources({
      items: [live, item("2", 20)],
      history: { items: [archived, newer], next: {}, isLoaded: true },
    }),
  );

  assert.deepEqual(
    events.map((event) => event.type === "notification" && event.item.notification.title),
    ["Newer archive", "Live"],
  );
});

test("a cleared notification keeps its cause only while it is the copy shown", () => {
  const record = { item: item("1", 10), cause: "newerRun" as Cause } as Cleared;

  const [same] = streamOf(
    sources({ cleared: [record], history: { items: [item("1", 10)], next: {}, isLoaded: true } }),
  );
  const [renewed] = streamOf(sources({ cleared: [record], items: [item("1", 50)] }));

  assert.equal(same?.type === "notification" && same.cause, "newerRun");
  assert.equal(renewed?.type === "notification" && renewed.cause, undefined);
});

test("an older stored notification paged in carries its own cause", () => {
  const stored = { ...item("1", 10), cause: "merged" as Cause };

  const [paged] = streamOf(sources({ history: { items: [stored], next: {}, isLoaded: true } }));

  assert.equal(paged?.type === "notification" && paged.cause, "merged");
});

test("rows older than the oldest archive row wait while the account has more pages", () => {
  const history = { items: [item("2", 20), item("3", 40)], next: { [jane]: "2" }, isLoaded: true };
  const waiting = sources({
    items: [item("1", 30), item("4", 10), item("5", 5, {}, work)],
    departures: [departure(6, 15, ["ciFailed"])],
    history,
  });

  assert.deepEqual(keys(streamOf(waiting)), ["3", "1", "2", "5"]);
  assert.deepEqual(keys(streamOf({ ...waiting, history: { ...history, next: {} } })), [
    "3",
    "1",
    "2",
    "left #6",
    "4",
    "5",
  ]);
});

test("a filtered stream holds nothing back, so a search finds every row in memory", () => {
  const history = { items: [item("2", 20)], next: { [jane]: "2" }, isLoaded: true };

  assert.deepEqual(keys(streamOf(sources({ items: [item("1", 10)], history }), false)), ["2", "1"]);
});

test("an archive not loaded yet holds nothing back", () => {
  const events = streamOf(
    sources({
      items: [item("1", 10)],
      history: { items: [], next: { [jane]: "" }, isLoaded: false },
    }),
  );

  assert.deepEqual(keys(events), ["1"]);
});

function filtered(change: Partial<EventFilter>, events: Event[]): string[] {
  return keys(filterEvents(events, { ...noFilter(), ...change }));
}

test("kind chips pass an event of any chosen kind", () => {
  const events = streamOf(
    sources({
      items: [
        item("1", 1, { reason: "review_requested" }),
        item("2", 2, { event: "reviewed" }),
        item("3", 3, { event: "commented" }),
        item("4", 4, { reason: "mention" }),
        item("5", 5, { subject: "ci" }),
        item("6", 6, { reason: "ci_activity" }),
        item("7", 7, { reason: "approval" }),
      ],
      departures: [departure(8, 8, ["ciFailed"]), departure(9, 9, ["changesRequested"])],
    }),
  );

  assert.deepEqual(filtered({ chips: ["reviews"] }, events), ["left #9", "2", "1"]);
  assert.deepEqual(filtered({ chips: ["comments"] }, events), ["4", "3"]);
  assert.deepEqual(filtered({ chips: ["ci"] }, events), ["left #8", "6", "5"]);
  assert.deepEqual(filtered({ chips: ["reviews", "ci"] }, events), [
    "left #9",
    "left #8",
    "6",
    "5",
    "2",
    "1",
  ]);
  assert.equal(filtered({}, events).length, 9);
  assert.deepEqual(filtered({ chips: ["ci", "hideBots"] }, events), ["left #8", "6", "5"]);
});

test("hidden rows show only on request, bots go on request", () => {
  const hidden = item("1", 1);
  hidden.verdict.inbox = "hide" as Item["verdict"]["inbox"];
  const events = streamOf(
    sources({
      items: [
        hidden,
        item("2", 2, { actor: { login: "dependabot[bot]", isBot: true } }),
        item("3", 3),
      ],
    }),
  );

  assert.deepEqual(filtered({}, events), ["3", "2"]);
  assert.deepEqual(filtered({ chips: ["showHidden"] }, events), ["3", "2", "1"]);
  assert.deepEqual(filtered({ chips: ["hideBots"] }, events), ["3"]);
});

test("search matches title, repository, actor and author; the menu keeps one repository", () => {
  const events = streamOf(
    sources({
      items: [
        item("1", 1, { title: "Stabilize launch checks" }),
        item("2", 2, { repository: "octo-org/lander" }),
        item("3", 3, { actor: { login: "Sam-Example", isBot: false } }),
        item("4", 4, { author: { login: "john-doe", isBot: false } }),
      ],
      departures: [departure(5, 5, ["ciFailed"])],
    }),
  );

  assert.deepEqual(filtered({ query: " LAUNCH " }, events), ["1"]);
  assert.deepEqual(filtered({ query: "lander" }, events), ["2"]);
  assert.deepEqual(filtered({ query: "sam-ex" }, events), ["3"]);
  assert.deepEqual(filtered({ query: "john" }, events), ["4"]);
  assert.deepEqual(filtered({ query: "retry budget" }, events), ["left #5"]);
  assert.deepEqual(filtered({ repository: "octo-org/lander" }, events), ["2"]);
  assert.deepEqual(repositoriesOf(events), ["octo-org/lander", "octo-org/rocket"]);
});

test("a filter counts as set once any part of it narrows the stream", () => {
  assert.equal(isFiltered(noFilter()), false);
  assert.equal(isFiltered({ ...noFilter(), query: "  " }), false);
  assert.equal(isFiltered({ ...noFilter(), chips: ["hideBots"] }), true);
  assert.equal(isFiltered({ ...noFilter(), repository: "octo-org/rocket" }), true);
});

test("an issue and a merge request of one number leave as two rows", () => {
  const change = departure(5, 5, ["ciFailed"]);
  const issue = { ...change, item: { ...change.item, subject: "issue" as WorkItem["subject"] } };

  const events = streamOf(sources({ departures: [change, issue] }));

  assert.equal(new Set(events.map((event) => event.key)).size, 2);
});
