import {
  Bell,
  CircleDot,
  CircleX,
  GitCommitHorizontal,
  GitPullRequest,
  MessagesSquare,
  ShieldAlert,
  Tag,
} from "@lucide/svelte";
import type { Component } from "svelte";
import { type Account, EventKind, Forge, Kind, Reason, Subject } from "./api";
import { type Key, spoken, t } from "./i18n";

interface SubjectWords {
  label: Key;
  plural: Key;
  icon: Component;
  tone: string;
}

export const subjects: Record<Subject, SubjectWords> = {
  [Subject.$zero]: {
    label: "subject.other",
    plural: "subject.other.plural",
    icon: Bell,
    tone: "secondary",
  },
  [Subject.SubjectPullRequest]: {
    label: "subject.pullRequest",
    plural: "subject.pullRequest.plural",
    icon: GitPullRequest,
    tone: "green",
  },
  [Subject.SubjectIssue]: {
    label: "subject.issue",
    plural: "subject.issue.plural",
    icon: CircleDot,
    tone: "green",
  },
  [Subject.SubjectCI]: {
    label: "subject.ci",
    plural: "subject.ci.plural",
    icon: CircleX,
    tone: "orange",
  },
  [Subject.SubjectRelease]: {
    label: "subject.release",
    plural: "subject.release.plural",
    icon: Tag,
    tone: "accent",
  },
  [Subject.SubjectDiscussion]: {
    label: "subject.discussion",
    plural: "subject.discussion.plural",
    icon: MessagesSquare,
    tone: "purple",
  },
  [Subject.SubjectCommit]: {
    label: "subject.commit",
    plural: "subject.commit.plural",
    icon: GitCommitHorizontal,
    tone: "secondary",
  },
  [Subject.SubjectSecurity]: {
    label: "subject.security",
    plural: "subject.security.plural",
    icon: ShieldAlert,
    tone: "orange",
  },
  [Subject.SubjectOther]: {
    label: "subject.other",
    plural: "subject.other.plural",
    icon: Bell,
    tone: "secondary",
  },
};

export const subjectChoices = Object.values(Subject).filter((value) => value !== Subject.$zero);

export const reasons: Record<Reason, Key> = {
  [Reason.$zero]: "reason.other",
  [Reason.ReasonReviewRequested]: "reason.reviewRequested",
  [Reason.ReasonMention]: "reason.mention",
  [Reason.ReasonAssigned]: "reason.assigned",
  [Reason.ReasonAuthor]: "reason.author",
  [Reason.ReasonComment]: "reason.comment",
  [Reason.ReasonStateChange]: "reason.stateChange",
  [Reason.ReasonCIActivity]: "reason.ciActivity",
  [Reason.ReasonApproval]: "reason.approval",
  [Reason.ReasonSecurity]: "reason.security",
  [Reason.ReasonSubscribed]: "reason.subscribed",
  [Reason.ReasonOther]: "reason.other",
};

export const reasonChoices = Object.values(Reason).filter((value) => value !== Reason.$zero);

export const events: Record<EventKind, Key> = {
  [EventKind.$zero]: "event.other",
  [EventKind.EventCommented]: "event.commented",
  [EventKind.EventReviewed]: "event.reviewed",
  [EventKind.EventOpened]: "event.opened",
  [EventKind.EventMerged]: "event.merged",
  [EventKind.EventClosed]: "event.closed",
  [EventKind.EventOther]: "event.other",
};

export const eventChoices = Object.values(EventKind).filter((value) => value !== EventKind.$zero);

export const kinds: Record<Kind, Key> = {
  [Kind.KindRevisionChanged]: "kind.revisionChanged",
  [Kind.KindReviewDismissed]: "kind.reviewDismissed",
  [Kind.KindDiscovered]: "kind.discovered",
  [Kind.KindOpened]: "kind.opened",
  [Kind.KindMentioned]: "kind.mentioned",
  [Kind.$zero]: "kind.unknown",
  [Kind.KindComment]: "kind.comment",
  [Kind.KindReview]: "kind.review",
  [Kind.KindReviewComment]: "kind.reviewComment",
  [Kind.KindReviewRequested]: "kind.reviewRequested",
  [Kind.KindCheckFailed]: "kind.checkFailed",
  [Kind.KindChecksPassed]: "kind.checksPassed",
  [Kind.KindCommits]: "kind.commits",
  [Kind.KindConflict]: "kind.conflict",
  [Kind.KindReadyForReview]: "kind.readyForReview",
  [Kind.KindMerged]: "kind.merged",
  [Kind.KindClosed]: "kind.closed",
  [Kind.KindReopened]: "kind.reopened",
  [Kind.KindLabeled]: "kind.labeled",
  [Kind.KindUnlabeled]: "kind.unlabeled",
  [Kind.KindAssigned]: "kind.assigned",
  [Kind.KindReferenced]: "kind.referenced",
  [Kind.KindLinked]: "kind.linked",
};

export const kindChoices = Object.values(Kind).filter((value) => value !== Kind.$zero);

const forgeDefaults: Record<Forge, string> = {
  [Forge.$zero]: "https://github.com",
  [Forge.GitHub]: "https://github.com",
  [Forge.GitLab]: "https://gitlab.com",
};

export const forgeNames: Record<Forge, string> = {
  [Forge.$zero]: "Unknown",
  [Forge.GitHub]: "GitHub",
  [Forge.GitLab]: "GitLab",
};

const apiPath = /\/api\/v[34]$/;

// Accounts store the API root (https://api.github.com, https://git.example.com/api/v4); people think in web hosts.
export function webHome(forge: Forge, baseUrl: string): string {
  const trimmed = baseUrl.trim().replace(/\/+$/, "").replace(apiPath, "");
  if (trimmed === "") {
    return forgeDefaults[forge];
  }
  const home = /^https?:\/\//.test(trimmed) ? trimmed : `https://${trimmed}`;
  return home.replace(/^https:\/\/api\.github\.com$/, forgeDefaults[Forge.GitHub]);
}

export function hostOf(home: string): string {
  try {
    return new URL(home).host;
  } catch {
    return home.replace(/^https?:\/\//, "");
  }
}

export function host(account: Account): string {
  return hostOf(webHome(account.forge, account.baseUrl));
}

export function tokenPage(forge: Forge, baseUrl: string): string {
  const home = webHome(forge, baseUrl);
  if (forge === Forge.GitLab) {
    return `${home}/-/user_settings/personal_access_tokens?name=Gitika&scopes=api`;
  }
  return `${home}/settings/tokens/new?scopes=notifications,repo&description=Gitika`;
}

const minute = 60_000;
const hour = 60 * minute;
const day = 24 * hour;
const week = 7 * day;

export function ago(time: number, now: number): string {
  const elapsed = now - time;
  if (elapsed < minute) {
    return t("time.now");
  }
  if (elapsed < hour) {
    return t("time.minutes", { count: Math.floor(elapsed / minute) });
  }
  if (elapsed < day) {
    return t("time.hours", { count: Math.floor(elapsed / hour) });
  }
  if (elapsed < week) {
    return t("time.days", { count: Math.floor(elapsed / day) });
  }
  return new Date(time).toLocaleDateString(spoken(), { month: "short", day: "numeric" });
}

export function since(time: number, now: number): string {
  const elapsed = now - time;
  if (elapsed < minute) {
    return t("time.justNow");
  }
  return t(elapsed < week ? "time.ago" : "time.on", { time: ago(time, now) });
}
