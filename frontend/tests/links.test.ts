import assert from "node:assert/strict";
import { test } from "node:test";
import type { Forge } from "../src/lib/api.ts";
import { quickLinks } from "../src/lib/links.ts";

const urls = (forge: string, home: string) =>
  quickLinks(forge as Forge, home, "jane-doe").map((link) => link.url);

test("github.com opens the pull request inbox", () => {
  assert.deepEqual(urls("github", "https://github.com"), [
    "https://github.com/pulls/inbox",
    "https://github.com/issues",
    "https://github.com/notifications",
  ]);
});

test("github enterprise opens the pull request list", () => {
  assert.equal(urls("github", "https://git.example.com")[0], "https://git.example.com/pulls");
});

test("gitlab opens its dashboards, issues filtered to the viewer", () => {
  assert.deepEqual(urls("gitlab", "https://gitlab.example.com"), [
    "https://gitlab.example.com/dashboard/merge_requests",
    "https://gitlab.example.com/dashboard/issues?assignee_username=jane-doe",
    "https://gitlab.example.com/dashboard/todos",
  ]);
});
