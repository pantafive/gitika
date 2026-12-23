// Mirrors rules/filter.go for the demo backend; rules/testdata/filter_cases.json holds the cases both must pass.
// Bindings stay type-only so plain Node tests do not load the desktop runtime.
import type { Notification, Reactions, Rule, Verdict } from "./api";
import { goRules } from "./go-rules.ts";

// A literal, not InboxAction.InboxShow: the enum is a runtime value from the bindings.
const defaultThen = { inbox: "show", banner: true, mark_read: false } as Reactions;

function anyGlob(globs: string[] | null | undefined, value: string): boolean {
  return !globs?.length || globs.some((glob) => goRules.glob(glob, value));
}

function oneOf<T>(choices: T[] | null | undefined, value: T): boolean {
  return !choices?.length || choices.includes(value);
}

function search(pattern: string | undefined, text: string): boolean {
  return goRules.search(pattern ?? "", text);
}

export function patternError(rule: Rule): string {
  for (const field of ["title", "comment"] as const) {
    const error = goRules.patternError(rule.when[field] ?? "");
    if (error !== "") return `rule "${rule.name}": when.${field} ${error}`;
  }
  return "";
}

// address is the login@host of the notification's account, empty when that account is unknown.
export function matches(rule: Rule, n: Notification, address: string): boolean {
  const { when } = rule;
  const isBot = n.actor.login !== "" && n.actor.isBot;
  const accounts = (when.account ?? []).map((candidate) => candidate.trim().toLowerCase());
  return (
    rule.enabled &&
    !!rule.then.people &&
    patternError(rule) === "" &&
    (accounts.length === 0 || (address !== "" && accounts.includes(address))) &&
    anyGlob(when.repository, n.repository) &&
    oneOf(when.subject, n.subject) &&
    oneOf(when.reason, n.reason) &&
    oneOf(when.event, n.event) &&
    (!when.kind?.length || (!!n.kind && when.kind.includes(n.kind))) &&
    (!when.actor?.length || (n.actor.login !== "" && anyGlob(when.actor, n.actor.login))) &&
    (!when.author?.length || (!!n.author?.login && anyGlob(when.author, n.author.login))) &&
    (when.bot === undefined || when.bot === isBot) &&
    (!when.title || (!!n.title && search(when.title, n.title))) &&
    (!when.comment || (!!n.body && search(when.comment, n.body)))
  );
}

export function decide(rules: Rule[], n: Notification, address: string): Verdict {
  const rule = rules.find((candidate) => matches(candidate, n, address));
  if (!rule?.then.people) return { ...defaultThen };
  const p = rule.then.people;
  return {
    rule: rule.name,
    // Mirrors PeopleEffect.Verdict.
    inbox: p.outcome === "hide" ? "hide" : "show",
    banner: p.outcome === "show",
    mark_read: p.mark_read,
  } as Verdict;
}
