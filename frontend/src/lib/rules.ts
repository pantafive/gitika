import {
  AgentDelivery,
  Audience,
  type EventKind,
  type Kind,
  type Notification,
  type PeopleEffect,
  PeopleOutcome,
  type Reason,
  type Rule,
  type RuleThen,
  type RuleWhen,
  type Subject,
} from "./api";
import { type Key, t } from "./i18n";
import { events, kinds, reasons, subjects } from "./vocabulary";

export {
  describeAuthor,
  describeMatches,
  describeThen,
  peopleOutcomeKeys,
  peopleOutcomes,
} from "./rule-summary";

export type BotChoice = "any" | "only" | "none";

export interface RuleDraft {
  name: string;
  enabled: boolean;
  audience: Audience;
  when: {
    account: string[];
    repository: string[];
    subject: Subject[];
    reason: Reason[];
    event: EventKind[];
    kind: Kind[];
    actor: string[];
    author: string[];
    bot: BotChoice;
    title: string;
    comment: string;
  };
  then: { people: PeopleEffect; agents: AgentDelivery };
}

export interface QuickRule {
  label: string;
  rule: Rule;
}

function botChoice(bot: boolean | null | undefined): BotChoice {
  if (bot === undefined || bot === null) {
    return "any";
  }
  return bot ? "only" : "none";
}

export function draftOf(rule: Rule): RuleDraft {
  const { when } = rule;
  return {
    name: rule.name,
    enabled: rule.enabled,
    audience: rule.then.people
      ? rule.then.agents
        ? Audience.AudienceBoth
        : Audience.AudiencePeople
      : Audience.AudienceAgents,
    when: {
      account: [...(when.account ?? [])],
      repository: [...(when.repository ?? [])],
      subject: [...(when.subject ?? [])],
      reason: [...(when.reason ?? [])],
      event: [...(when.event ?? [])],
      kind: [...(when.kind ?? [])],
      actor: [...(when.actor ?? [])],
      author: [...(when.author ?? [])],
      bot: botChoice(when.bot),
      title: when.title ?? "",
      comment: when.comment ?? "",
    },
    then: {
      people: rule.then.people
        ? { ...rule.then.people }
        : { outcome: PeopleOutcome.PeopleShow, mark_read: false },
      agents: rule.then.agents || AgentDelivery.AgentDefault,
    },
  };
}

export function blankDraft(): RuleDraft {
  return draftOf({
    name: "",
    enabled: true,
    when: {},
    then: {
      people: { outcome: PeopleOutcome.PeopleHide, mark_read: false },
      agents: AgentDelivery.AgentSkip,
    },
  });
}

export function ruleOf(draft: RuleDraft): Rule {
  const fields = draft.when;
  const when: RuleWhen = {};
  if (fields.account.length > 0) when.account = fields.account;
  if (fields.repository.length > 0) when.repository = fields.repository;
  if (fields.subject.length > 0) when.subject = fields.subject;
  if (fields.reason.length > 0) when.reason = fields.reason;
  if (fields.event.length > 0) when.event = fields.event;
  if (fields.kind.length > 0) when.kind = fields.kind;
  if (fields.actor.length > 0) when.actor = fields.actor;
  if (fields.author.length > 0) when.author = fields.author;
  if (fields.title.length > 0) when.title = fields.title;
  if (fields.comment.length > 0) when.comment = fields.comment;
  if (fields.bot !== "any") when.bot = fields.bot === "only";
  const then: RuleThen = {};
  if (draft.audience !== Audience.AudienceAgents) then.people = { ...draft.then.people };
  if (draft.audience !== Audience.AudiencePeople) then.agents = draft.then.agents;
  return { name: draft.name.trim(), enabled: draft.enabled, when, then };
}

export function uniqueName(name: string, rules: Rule[]): string {
  const taken = new Set(rules.map((rule) => rule.name.trim().toLowerCase()));
  let candidate = name;
  for (let copy = 2; taken.has(candidate.toLowerCase()); copy += 1) {
    candidate = `${name} ${copy}`;
  }
  return candidate;
}

// The menu label names the rule too, in the language it was made in.
function quickRule(label: string, when: RuleWhen, then: RuleThen): QuickRule {
  return { label, rule: { name: label, enabled: true, when, then } };
}

export function quickRules(notification: Notification, address: string): QuickRule[] {
  const account = [address];
  const repository = notification.repository;
  const kind = t(subjects[notification.subject].plural);
  const hide: RuleThen = {
    people: { outcome: PeopleOutcome.PeopleHide, mark_read: false },
    agents: AgentDelivery.AgentSkip,
  };
  const byRepository = [
    quickRule(
      t("quickRule.hideRepository", { repository }),
      { account, repository: [repository] },
      hide,
    ),
    quickRule(
      t("quickRule.hideKind", { kind, repository }),
      { account, repository: [repository], subject: [notification.subject] },
      hide,
    ),
  ];
  const login = notification.actor.login;
  if (login === "") {
    return byRepository;
  }
  const byPerson = notification.actor.isBot
    ? []
    : [
        quickRule(
          t("quickRule.notify", { login }),
          { account, actor: [login] },
          {
            people: { outcome: PeopleOutcome.PeopleShow, mark_read: false },
            agents: AgentDelivery.AgentDefault,
          },
        ),
      ];
  return [
    ...byPerson,
    quickRule(
      t("quickRule.mute", { login }),
      { account, actor: [login] },
      {
        people: { outcome: PeopleOutcome.PeopleQuiet, mark_read: false },
        agents: AgentDelivery.AgentSkip,
      },
    ),
    quickRule(t("quickRule.hide", { login }), { account, actor: [login] }, hide),
    ...byRepository,
  ];
}

const botWords: Record<Exclude<BotChoice, "any">, Key> = {
  only: "rule.when.botsOnly",
  none: "rule.when.noBots",
};

export function describeWhen(when: RuleWhen): string {
  const bot = botChoice(when.bot);
  const parts = [
    ...(when.account ?? []),
    ...(when.repository ?? []),
    ...(when.actor ?? []),
    ...(when.author ?? []).map((login) => t("rule.when.author", { login })),
    ...(when.subject ?? []).map((subject) => t(subjects[subject].plural)),
    ...(when.reason ?? []).map((reason) => t(reasons[reason]).toLowerCase()),
    ...(when.event ?? []).map((event) => t(events[event]).toLowerCase()),
    ...(when.kind ?? []).map((kind) => t(kinds[kind]).toLowerCase()),
    bot === "any" ? "" : t(botWords[bot]),
    when.title ? t("rule.when.title", { pattern: when.title }) : "",
    when.comment ? t("rule.when.comment", { pattern: when.comment }) : "",
  ].filter((part) => part !== "");
  return parts.length === 0 ? t("rule.when.everything") : parts.join(" · ");
}
