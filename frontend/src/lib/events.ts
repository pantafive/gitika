// Only type imports: tests run this file under plain Node, which cannot load the generated bindings' enums.
import type { AccountID, Cause, Cleared, Departure, Item, WorkReason } from "./api";
import type { History } from "./history";

export type EventKind = "reviews" | "comments" | "ci";
export type EventChip = EventKind | "hideBots" | "showHidden";

const kinds: readonly EventChip[] = ["reviews", "comments", "ci"];

export interface EventFilter {
  query: string;
  // Kind chips pass an event of any chosen kind, none chosen passes every kind; the other chips narrow or widen.
  chips: EventChip[];
  repository: string;
}

export const noFilter = (): EventFilter => ({ query: "", chips: [], repository: "" });

export const isFiltered = (filter: EventFilter) =>
  filter.query.trim() !== "" || filter.chips.length > 0 || filter.repository !== "";

// A notification row carries the cause when Gitika cleared it; a departure row is a reason that left Needs you.
export type Event =
  | { type: "notification"; key: string; account: AccountID; at: string; item: Item; cause?: Cause }
  | { type: "departure"; key: string; account: AccountID; at: string; departure: Departure };

export interface Sources {
  items: Item[];
  history: Pick<History, "items" | "next" | "isLoaded">;
  cleared: Cleared[];
  departures: Departure[];
}

const identity = (item: Item) => JSON.stringify([item.notification.account, item.notification.id]);
const time = (at: string) => Date.parse(at);
const compareText = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);

// The same notification shows once: the newer copy wins, and on equal times the current one, which carries the
// poller's details. While an account has older archive pages, its other rows older than the oldest archive row
// wait, so a later page never inserts rows mid-list; a search or filter sees them all, since it reorders anyway.
export function streamOf(
  { items, history, cleared, departures }: Sources,
  isHoldingBack = true,
): Event[] {
  const copies = new Map<string, Item>();
  const offer = (item: Item) => {
    const kept = copies.get(identity(item));
    if (!kept || time(item.notification.updatedAt) >= time(kept.notification.updatedAt)) {
      copies.set(identity(item), item);
    }
  };
  for (const item of history.items) offer(item);
  for (const record of cleared) offer(record.item);
  for (const item of items) offer(item);
  const causes = new Map(cleared.map((record) => [identity(record.item), record]));

  const oldest = new Map<AccountID, number>();
  if (history.isLoaded && isHoldingBack) {
    for (const item of history.items) {
      const { account, updatedAt } = item.notification;
      if (history.next[account] === undefined) continue;
      oldest.set(
        account,
        Math.min(oldest.get(account) ?? Number.POSITIVE_INFINITY, time(updatedAt)),
      );
    }
  }
  const isWaiting = (account: AccountID, at: string) => time(at) < (oldest.get(account) ?? 0);

  const events: Event[] = [];
  for (const [key, item] of copies) {
    const { account, updatedAt } = item.notification;
    const record = causes.get(key);
    // A page of older stored notifications carries the cause on the item itself.
    const cause =
      record && record.item.notification.updatedAt === updatedAt ? record.cause : item.cause;
    events.push({ type: "notification", key, account, at: updatedAt, item, cause });
  }
  for (const departure of departures) {
    const { account, repository, subject, number } = departure.item;
    events.push({
      type: "departure",
      key: JSON.stringify([account, repository, subject, number, departure.at]),
      account,
      at: departure.at,
      departure,
    });
  }
  return events
    .filter((event) => !isWaiting(event.account, event.at))
    .sort(
      (a, b) =>
        time(b.at) - time(a.at) || compareText(a.account, b.account) || compareText(a.key, b.key),
    );
}

const reviewReasons: ReadonlySet<string> = new Set(["reviewRequested", "changesRequested"]);

function kindsOf(event: Event): EventKind[] {
  if (event.type === "departure") {
    const reasons: WorkReason[] = event.departure.reasons;
    return [
      ...(reasons.some((reason) => reviewReasons.has(reason)) ? ["reviews" as const] : []),
      ...(reasons.some((reason) => reason === "ciFailed") ? ["ci" as const] : []),
    ];
  }
  const { reason, event: happened, subject } = event.item.notification;
  return [
    ...(reason === "review_requested" || happened === "reviewed" ? ["reviews" as const] : []),
    ...(happened === "commented" || reason === "comment" || reason === "mention"
      ? ["comments" as const]
      : []),
    ...(subject === "ci" || reason === "ci_activity" ? ["ci" as const] : []),
  ];
}

export const isHidden = (event: Event) =>
  event.type === "notification" && event.item.verdict.inbox === "hide";

function repositoryOf(event: Event): string {
  return event.type === "notification"
    ? event.item.notification.repository
    : event.departure.item.repository;
}

function wordsOf(event: Event): string[] {
  if (event.type === "departure") {
    const { title, repository, author } = event.departure.item;
    return [title, repository, author ?? ""];
  }
  const { title, repository, actor, author } = event.item.notification;
  return [title, repository, actor.login, author.login];
}

export function filterEvents(events: Event[], filter: EventFilter): Event[] {
  const query = filter.query.trim().toLowerCase();
  const chosen = filter.chips.filter((chip) => kinds.includes(chip));
  const showHidden = filter.chips.includes("showHidden");
  const hideBots = filter.chips.includes("hideBots");
  return events.filter(
    (event) =>
      (showHidden || !isHidden(event)) &&
      (!hideBots || event.type !== "notification" || !event.item.notification.actor.isBot) &&
      (chosen.length === 0 || kindsOf(event).some((kind) => chosen.includes(kind))) &&
      (filter.repository === "" || repositoryOf(event) === filter.repository) &&
      (query === "" || wordsOf(event).some((word) => word.toLowerCase().includes(query))),
  );
}

export function repositoriesOf(events: Event[]): string[] {
  return [...new Set(events.map(repositoryOf))].sort(compareText);
}
