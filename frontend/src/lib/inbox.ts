import { EventKind, Forge, type Notification, Reason, Subject } from "./api";
import { type Key, t } from "./i18n";
import { reasons } from "./vocabulary";

const verbs: Partial<Record<EventKind, Key>> = {
  [EventKind.EventCommented]: "activity.verb.commented",
  [EventKind.EventReviewed]: "activity.verb.reviewed",
  [EventKind.EventOpened]: "activity.verb.opened",
  [EventKind.EventMerged]: "activity.verb.merged",
  [EventKind.EventClosed]: "activity.verb.closed",
};

// Reasons the verb phrase does not already say: "your" covers author, the verb covers the rest.
const telling = new Set([
  Reason.ReasonReviewRequested,
  Reason.ReasonMention,
  Reason.ReasonAssigned,
  Reason.ReasonApproval,
  Reason.ReasonSecurity,
]);

function nounOf(subject: Subject, forge: Forge): Key | undefined {
  if (subject === Subject.SubjectPullRequest) {
    return forge === Forge.GitLab ? "activity.noun.mr" : "activity.noun.pr";
  }
  if (subject === Subject.SubjectIssue) {
    return "activity.noun.issue";
  }
  return subject === Subject.SubjectDiscussion ? "activity.noun.discussion" : undefined;
}

export function reasonOf(notification: Notification): string {
  if (notification.reason === Reason.ReasonOther && notification.rawReason) {
    return notification.rawReason.replaceAll("_", " ");
  }
  return t(reasons[notification.reason]);
}

export function activityOf(notification: Notification, forge: Forge): string {
  const verb = verbs[notification.event];
  const noun = nounOf(notification.subject, forge);
  if (!verb || !noun || !notification.number) {
    return reasonOf(notification);
  }
  // GitLab writes merge request references as !12.
  const sigil = noun === "activity.noun.mr" ? "!" : "#";
  const phrase = t("activity.phrase", {
    verb: t(verb),
    owner: notification.reason === Reason.ReasonAuthor ? t("activity.owner") : "",
    noun: t(noun),
    reference: `${sigil}${notification.number}`,
  });
  return telling.has(notification.reason)
    ? t("activity.reason", { phrase, reason: t(reasons[notification.reason]) })
    : phrase;
}
