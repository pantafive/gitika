package i18n

func englishPlural(n int) string {
	if n == 1 {
		return "one"
	}
	return "other"
}

var english = map[string]string{
	"tray.open":          "Open",
	"tray.count.one":     "Gitika: %d needs you",
	"tray.count.other":   "Gitika: %d need you",
	"tray.refresh":       "Refresh",
	"tray.update":        "Update to %s",
	"tray.update.manual": "Get Version %s",
	"tray.update.active": "Updating to %s…",
	"tray.update.failed": "Update to %s Failed, Try Again",
	"tray.quit":          "Quit",

	"error.token_rejected":               "token rejected",
	"error.token_empty":                  "enter an access token",
	"error.token_scope":                  "this token lacks a scope Gitika needs; GitHub needs a classic token with the notifications and repo scopes, GitLab a token with the api scope",
	"error.server_url":                   "enter a server URL like https://git.example.com",
	"error.server_insecure":              "this server address starts with http://, which would send your token unencrypted; use https://",
	"error.duplicate_account":            "this account is already added",
	"error.unknown_account":              "account not found",
	"error.unsupported_link":             "only http and https links can be opened",
	"error.login_item_needs_approval":    "the system kept the login item off; allow Gitika in the login items of System Settings",
	"error.sign_in_unavailable":          "browser sign-in is not set up for this forge: %s",
	"error.sign_in_expired":              "sign-in expired, sign in again",
	"error.rules_file_broken":            "rules.yaml has an error; fix the file before changing rules here",
	"error.rules_changed":                "rules.yaml changed on disk; your edit was not saved, the screen now shows the file",
	"error.approval_cleanup_failed":      "approved, but its notifications stay",
	"error.account_token_cleanup_failed": "account removed, but its token stays in the keychain",
	"error.no_keychain":                  "no password store runs on this desktop, and Gitika keeps tokens nowhere else; install GNOME Keyring or KWallet, then try again",
	"error.update_location":              "Gitika cannot replace itself where it is now; move it to the Applications folder or reinstall it",
	"error.update_failed":                "the update was not installed; this version keeps working",

	"sign_in.done":        "Go back to Gitika",
	"sign_in.done.hint":   "Gitika is finishing the sign-in. You can close this tab.",
	"sign_in.failed":      "Not signed in",
	"sign_in.failed.hint": "Go back to Gitika to try again.",

	"alert.arrivals.one":   "%d new notification",
	"alert.arrivals.other": "%d new notifications",
	"alert.author":         "by %s",
	"alert.turn":           "Your turn on PR #%d",
	"alert.turn.issue":     "Your turn on issue #%d",
	"alert.turns.one":      "Your turn in %d discussion",
	"alert.turns.other":    "Your turn in %d discussions",
	"alert.need":           "%s on #%d",
	"alert.need.run":       "%s on %s · %s",
	"alert.needs.one":      "%d new item needs you",
	"alert.needs.other":    "%d new items need you",

	"need.review_requested":  "Review requested",
	"need.changes_requested": "Changes requested",
	"need.ci_failed":         "CI failed",
	"need.conflict":          "Merge conflict",
	"need.reply_needed":      "Reply needed",
	"need.deployment_review": "Deployment review",

	// The activity phrase: verb, then "your " on the viewer's own subject, then the subject and its reference.
	"activity.phrase":          "%s %s%s %s",
	"activity.owner":           "your ",
	"activity.reason":          "%s · %s",
	"activity.verb.commented":  "commented on",
	"activity.verb.reviewed":   "reviewed",
	"activity.verb.opened":     "opened",
	"activity.verb.merged":     "merged",
	"activity.verb.closed":     "closed",
	"activity.noun.pr":         "PR",
	"activity.noun.mr":         "MR",
	"activity.noun.issue":      "issue",
	"activity.noun.discussion": "discussion",

	"reason.review_requested": "Review requested",
	"reason.mention":          "Mentioned",
	"reason.assigned":         "Assigned",
	"reason.author":           "Author",
	"reason.comment":          "Comment",
	"reason.state_change":     "State changed",
	"reason.ci_activity":      "CI activity",
	"reason.approval":         "Approval requested",
	"reason.security":         "Security alert",
	"reason.subscribed":       "Subscribed",
	"reason.other":            "Other",
}
