// Only type imports: tests run this file under plain Node, which cannot load the generated bindings' enums.
import type { Forge } from "./api";
import type { Key } from "./i18n";

export type QuickLinkKind = "pulls" | "issues" | "notifications" | "todos";

export interface QuickLink {
  kind: QuickLinkKind;
  label: Key;
  url: string;
}

// The pages a forge's own navigation keeps one click away. GitHub Enterprise Server has no pull request inbox
// yet, so it gets the older list.
export function quickLinks(forge: Forge, home: string, login: string): QuickLink[] {
  if (forge === ("gitlab" as Forge)) {
    return [
      { kind: "pulls", label: "links.mergeRequests", url: `${home}/dashboard/merge_requests` },
      {
        kind: "issues",
        label: "links.issues",
        url: `${home}/dashboard/issues?assignee_username=${encodeURIComponent(login)}`,
      },
      { kind: "todos", label: "links.todos", url: `${home}/dashboard/todos` },
    ];
  }
  const pulls = home === "https://github.com" ? `${home}/pulls/inbox` : `${home}/pulls`;
  return [
    { kind: "pulls", label: "links.pullRequests", url: pulls },
    { kind: "issues", label: "links.issues", url: `${home}/issues` },
    { kind: "notifications", label: "links.notifications", url: `${home}/notifications` },
  ];
}
