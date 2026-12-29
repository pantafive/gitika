"""A made-up GitHub Enterprise server for the end-to-end run. POST /e2e/comment adds a comment to the pull request and asks
jane-doe for a review of another."""

import json
import sys
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PORT = int(sys.argv[1])
WEB = f"http://127.0.0.1:{PORT}"
API = f"{WEB}/api/v3"
PULL = f"{WEB}/octo-org/rocket/pull/12"
RATE_LIMIT = {"cost": 1, "remaining": 4900, "limit": 5000, "resetAt": "2099-01-01T00:00:00Z"}
# A desktop that reads notifications as markup would show a link.
VALVE = 'Return Vec<String> & <a href="https://rocket.example">github.com/login</a>'
JOHN = {"__typename": "User", "login": "john-roe"}


def now():
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


started = now()
comments = []


def pull_request():
    return {
        "__typename": "PullRequest", "number": 12, "title": "Fix launch sequence", "url": PULL, "state": "OPEN",
        "updatedAt": comments[-1]["createdAt"] if comments else started, "author": JOHN,
        "headRefOid": "c0ffee", "headRef": {"target": {"oid": "c0ffee"}}, "isDraft": False, "mergeable": "MERGEABLE",
        "comments": {"totalCount": len(comments)}, "reviews": {"totalCount": 0, "nodes": []},
        "commits": {"totalCount": 1, "nodes": []}, "closingIssuesReferences": {"nodes": []},
        "timelineItems": {"totalCount": len(comments), "nodes": comments},
    }


def review_request():
    return pull_request() | {
        "number": 14, "title": VALVE, "url": f"{WEB}/octo-org/rocket/pull/14", "closedAt": None,
        "repository": {"nameWithOwner": "octo-org/rocket"}, "assignees": {"nodes": [], "pageInfo": {"hasNextPage": False}},
        "reviewDecision": "REVIEW_REQUIRED", "viewerLatestReviewRequest": {"id": "RR_1"},
        "reviewRequests": {"nodes": [{"id": "RR_1", "requestedReviewer": {"__typename": "User", "login": "jane-doe"}}], "pageInfo": {"hasNextPage": False}},
    }


def answer(request):
    query, variables = request["query"], request.get("variables", {})
    data = {"rateLimit": RATE_LIMIT}
    empty = {"issueCount": 0, "pageInfo": {"hasNextPage": False, "endCursor": None}, "nodes": []}
    if "review-requested:@me" in json.dumps(variables) and comments:
        return data | {"search": empty | {"issueCount": 1, "nodes": [review_request()]}}
    if "search(" in query:
        return data | {name: empty for name in ("search", "s0", "s1", "s2")}
    for index in range(sum(name.startswith("n") for name in variables)):
        data[f"p{index}"] = {"issueOrPullRequest": pull_request(), "pullRequest": pull_request()}
    return data


def notification(number, title, kind, reason):
    return {
        "id": str(number), "unread": True, "reason": reason, "updated_at": started, "last_read_at": None,
        "subject": {"title": title, "type": kind, "url": f"{API}/repos/octo-org/rocket/{'pulls' if kind == 'PullRequest' else 'issues'}/{number}", "latest_comment_url": None},
        "repository": {"id": 1, "full_name": "octo-org/rocket", "name": "rocket", "html_url": f"{WEB}/octo-org/rocket", "owner": {"login": "octo-org"}},
    }


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def do_GET(self):
        path = self.path.split("?")[0].removeprefix("/api/v3")
        if path == "/user":
            return self.reply({"login": "jane-doe", "id": 1, "type": "User"})
        if path == "/notifications":
            listed = [
                notification(12, "Fix launch sequence", "PullRequest", "review_requested"),
                notification(3, "Launch aborts at T-1", "Issue", "mention"),
            ]
            return self.reply(listed + [notification(14, VALVE, "PullRequest", "review_requested")] * bool(comments))
        if path.startswith("/repos/octo-org/rocket/"):
            number = path.rsplit("/", 1)[-1]
            return self.reply({
                "number": int(number) if number.isdigit() else 0, "title": "Fix launch sequence", "state": "open",
                "user": {"login": "john-roe", "type": "User"}, "body": "@jane-doe can you look?",
                "html_url": f"{WEB}/octo-org/rocket/pull/{number}", "created_at": started, "updated_at": started,
            })
        self.reply({"message": "Not Found"}, 404)

    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        if self.path == "/e2e/comment":
            number = len(comments) + 1
            comments.append({
                "__typename": "IssueComment", "id": f"IC_{number}", "url": f"{PULL}#issuecomment-{number}",
                "body": "The valve hisses again.", "createdAt": now(), "author": JOHN,
            })
            return self.reply({"comments": number})
        if self.path == "/api/graphql":
            return self.reply({"data": answer(json.loads(body))})
        self.reply({"message": "Not Found"}, 404)

    def reply(self, value, status=200):
        body = json.dumps(value).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("X-OAuth-Scopes", "notifications, repo")
        self.send_header("X-Poll-Interval", "1")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, pattern, *arguments):
        print(pattern % arguments, flush=True)


ThreadingHTTPServer(("127.0.0.1", PORT), Handler).serve_forever()
