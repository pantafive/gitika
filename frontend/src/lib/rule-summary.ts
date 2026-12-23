// Only type imports from the bindings: tests run this file under plain Node, which cannot load their enums.
import type { AgentDelivery, PeopleOutcome, Rule, RuleThen } from "./api.ts";
import { type Key, t } from "./i18n.ts";

// The outcomes a person chooses from, in the order the editor offers them: Notify, Events only, Hidden.
export const peopleOutcomes = ["show", "show_quietly", "hide"].map(
  (value) => value as PeopleOutcome,
);

export const peopleOutcomeKeys: Readonly<Record<string, Key>> = {
  show: "rule.outcome.notify",
  show_quietly: "rule.outcome.eventsOnly",
  hide: "rule.outcome.hidden",
};

const peopleSummaries: Readonly<Record<string, Key>> = {
  show: "rules.you.notify",
  show_quietly: "rules.you.eventsOnly",
  hide: "rules.you.hidden",
};

const agentSummaries: Record<string, Key> = {
  default: "rules.agents.default",
  visible: "rules.agents.visible",
  hidden: "rules.agents.hidden",
  skip: "rules.agents.skip",
};

// The outcome in plain words, such as "You: hidden · Agents: skip".
export function describeThen(then: RuleThen): string {
  const parts: string[] = [];
  if (then.people) {
    const outcome = peopleSummaries[then.people.outcome] ?? "rules.you.notify";
    parts.push(t("rules.you", { outcome: t(outcome) }));
    if (then.people.mark_read) parts.push(t("rules.you.markRead"));
  }
  const agents: AgentDelivery | undefined = then.agents;
  if (agents) {
    parts.push(t("rules.agents", { outcome: t(agentSummaries[agents] ?? "rules.agents.default") }));
  }
  return parts.join(" · ");
}

const authorKeys: Record<string, Key> = {
  you: "rules.author.you",
  codex: "rules.author.codex",
  "claude-code": "rules.author.claude-code",
};

const minute = 60_000;
const hour = 60 * minute;
const day = 24 * hour;

// How long ago a rule changed, as short as the row needs: now, 5m, 3h, 2d, 3w, 4mo.
function age(elapsed: number): string {
  if (elapsed < minute) return t("time.now");
  if (elapsed < hour) return t("time.minutes", { count: Math.floor(elapsed / minute) });
  if (elapsed < day) return t("time.hours", { count: Math.floor(elapsed / hour) });
  if (elapsed < 7 * day) return t("time.days", { count: Math.floor(elapsed / day) });
  if (elapsed < 30 * day) return t("time.weeks", { count: Math.floor(elapsed / (7 * day)) });
  return t("time.months", { count: Math.floor(elapsed / (30 * day)) });
}

// Who last changed the rule and how long ago, such as "by Codex · 2d"; empty when the file does not say.
export function describeAuthor(rule: Rule, now: number): string {
  const key = rule.edited_by ? authorKeys[rule.edited_by] : undefined;
  if (!key) return "";
  const author = t(key);
  const at = rule.edited_at ? Date.parse(rule.edited_at) : Number.NaN;
  return Number.isNaN(at)
    ? t("rules.by", { author })
    : t("rules.byAgo", { author, age: age(Math.max(0, now - at)) });
}

// The events the rule decided this week, or off for a disabled rule.
export function describeMatches(rule: Rule, matches: Record<string, number | undefined>): string {
  if (!rule.enabled) return t("rules.off");
  const count = matches[rule.name] ?? 0;
  return count === 0 ? t("rules.matches.none") : t("rules.matches", { count });
}
