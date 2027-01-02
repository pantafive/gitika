package agentwire

import (
	"encoding/json"

	"github.com/pantafive/gitika/agentfeedback"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/watch"
)

// The app and each `gitika mcp` process talk over a local socket in JSON lines: the process sends
// Requests, the app answers each with a Message carrying a Response and pushes Messages carrying Events.
// Identified connections share a logical session; the app keeps its watches after the last connection closes, for the next one. The rule operations edit the same filter rules as the
// Rules tab; they need a hello but no watch.

type Op string

const (
	OpWatchAuthor        Op = "watch_author"
	OpPullAuthorSnapshot Op = "pull_author_snapshot"
	OpCancelAuthorWatch  Op = "cancel_author_watch"
	OpWatchRepository    Op = "watch_repository"
	OpUnwatchRepository  Op = "unwatch_repository"
	OpWatchAddressed     Op = "watch_addressed"
	OpUnwatchAddressed   Op = "unwatch_addressed"
	OpHello              Op = "hello"
	OpWatch              Op = "watch"
	OpWatchDiscovered    Op = "watch_discovered"
	OpUnwatch            Op = "unwatch"
	OpList               Op = "list"
	OpSetFilter          Op = "set_filter"
	OpSetSessionPaused   Op = "set_session_paused"
	OpListFilterAudit    Op = "list_filter_audit"
	OpListNotifications  Op = "list_notifications"
	OpListRules          Op = "list_rules"
	OpPreviewRule        Op = "preview_rule"
	OpAddRule            Op = "add_rule"
	OpUpdateRule         Op = "update_rule"
	OpDeleteRule         Op = "delete_rule"

	OpRecordEventFeedback Op = "record_event_feedback"
	OpMuteSimilarEvents   Op = "mute_similar_events"
	OpListEventMutes      Op = "list_event_mutes"
	OpListEventFeedback   Op = "list_event_feedback"
	OpResumeEventMute     Op = "resume_event_mute"
	OpAuditEventFeedback  Op = "audit_event_feedback"
)

type Request struct {
	ReceiptID      string                `json:"receiptId,omitempty"`
	Disposition    agentfeedback.Opinion `json:"disposition,omitempty"`
	MuteID         string                `json:"muteId,omitempty"`
	Repository     string                `json:"repository,omitempty"`
	FeedbackOffset int                   `json:"feedbackOffset,omitempty"`

	SessionSnapshot  *watch.SessionSnapshot `json:"sessionSnapshot,omitempty"`
	Reason           string                 `json:"reason,omitempty"`
	BroaderRelevance string                 `json:"broaderRelevance,omitempty"`
	AuditBeforeID    uint64                 `json:"auditBeforeId,omitempty"`
	AuditLimit       int                    `json:"auditLimit,omitempty"`
	AuthorScope      *watch.AuthorScope     `json:"authorScope,omitempty"`
	AuthorWatchID    string                 `json:"authorWatchId,omitempty"`
	RepositoryScope  *watch.RepositoryScope `json:"repositoryScope,omitempty"`
	// RepositoryMarks carry a subscription's marks into a new app run when an adapter restores it.
	RepositoryMarks   *watch.RepositoryMarks `json:"repositoryMarks,omitempty"`
	RepositoryWatchID string                 `json:"repositoryWatchId,omitempty"`
	AddressedScope    *watch.AddressedScope  `json:"addressedScope,omitempty"`
	// AddressedRead carries how far a subscription read into a new app run when an adapter restores it.
	AddressedRead    *watch.AddressedWatch `json:"addressedRead,omitempty"`
	AddressedWatchID string                `json:"addressedWatchId,omitempty"`
	WatchNew         bool                  `json:"watchNew,omitempty"`
	Paused           bool                  `json:"paused,omitempty"`
	ID               int                   `json:"id"`
	Op               Op                    `json:"op"`
	// Client and Session identify the logical agent session on hello; an empty Session remains connection-local.
	Client  string `json:"client,omitempty"`
	Session string `json:"session,omitempty"`
	// Stream asks hello for a sessionless connection that receives accepted events on its own socket.
	Stream bool `json:"stream,omitempty"`
	// Process is the Claude Code process that started the MCP server; its hooks find the session's mailbox by it.
	Process int `json:"process,omitempty"`
	// Host is the system the session runs on when it is not the app's own, such as a WSL distribution.
	Host string `json:"host,omitempty"`
	// Chat is the one whose own agent runs the session, when its host can start it again.
	Chat   string        `json:"chat,omitempty"`
	URL    string        `json:"url,omitempty"`
	Filter *watch.Filter `json:"filter,omitempty"`

	Account       forge.AccountID `json:"account,omitempty"`
	IncludeHidden bool            `json:"includeHidden,omitempty"`
	// Rule is one rule in the shape of the rules file, kept raw so the app reads it as the file's codec does.
	// update_rule replaces the named rule with it whole.
	Rule json.RawMessage `json:"rule,omitempty"`
	// Position is the zero-based place of a new or previewed rule; nil puts it first.
	Position *int `json:"position,omitempty"`
	// RuleName names the rule that update_rule and delete_rule act on; names are compared ignoring case.
	RuleName         string  `json:"ruleName,omitempty"`
	ExpectedRevision *uint64 `json:"expectedRevision,omitempty"`
}

type Response struct {
	EventEvidence *agentfeedback.Evidence    `json:"eventEvidence,omitempty"`
	EventMute     *agentfeedback.Mute        `json:"eventMute,omitempty"`
	EventMutes    *[]agentfeedback.Mute      `json:"eventMutes,omitempty"`
	EventAudit    *agentfeedback.AuditPage   `json:"eventAudit,omitempty"`
	EventOpinions *agentfeedback.OpinionPage `json:"eventOpinions,omitempty"`

	Paused        *bool                  `json:"paused,omitempty"`
	FilterAudit   *watch.FilterAuditPage `json:"filterAudit,omitempty"`
	Excluded      *[]watch.Topic         `json:"excluded,omitempty"`
	AuthorWatches []watch.AuthorWatch    `json:"authorWatches,omitempty"`
	AuthorWatch   *watch.AuthorWatch     `json:"authorWatch,omitempty"`
	// RepositoryWatches pushed without a request id report a subscription's new status or marks.
	RepositoryWatches []watch.RepositoryWatch `json:"repositoryWatches,omitempty"`
	RepositoryWatch   *watch.RepositoryWatch  `json:"repositoryWatch,omitempty"`
	// AddressedWatches pushed without a request id report a subscription's new since or its end.
	AddressedWatches []watch.AddressedWatch `json:"addressedWatches,omitempty"`
	AddressedWatch   *watch.AddressedWatch  `json:"addressedWatch,omitempty"`
	ID               int                    `json:"id"`
	Error            string                 `json:"error,omitempty"`
	// Topics holds the topic just watched, or every watched topic for list.
	Topics        []watch.WatchedTopic `json:"topics,omitempty"`
	Filters       *watch.Filters       `json:"filters,omitempty"`
	Notifications []InboxEntry         `json:"notifications,omitempty"`
	// Rules holds every rule in order; Rule the one just added or updated.
	Rules    []rules.Rule `json:"rules,omitempty"`
	Rule     *rules.Rule  `json:"rule,omitempty"`
	Preview  *RulePreview `json:"preview,omitempty"`
	Revision uint64       `json:"revision"`
}

type InboxEntry struct {
	inbox.Notification
	// Address names the notification's account the way when.account in a rule does.
	Address string        `json:"address"`
	Verdict rules.Verdict `json:"verdict"`
}

type RulePreview struct {
	EffectiveAgentChannels map[string]rules.DeliveryChannel `json:"effectiveAgentChannels,omitempty"`
	Revision               uint64                           `json:"revision"`
	Effects                rules.Effects                    `json:"then"`
	AgentMatches           int                              `json:"agentMatches"`
	AgentDecides           int                              `json:"agentDecides"`
	Basis                  string                           `json:"basis"`
	// Matches counts current notifications the rule matches on its own, hidden ones included.
	Matches int `json:"matches"`
	// Decides counts those it would decide at its position: matches minus the ones an earlier rule takes.
	Decides int                  `json:"decides"`
	Sample  []inbox.Notification `json:"sample"`
	// ShadowedBy lists the earlier enabled rules that take some of its matches, since the first match decides.
	ShadowedBy []ShadowingRule `json:"shadowedBy"`
}

type ShadowingRule struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type Message struct {
	SessionSnapshot *watch.SessionSnapshot `json:"sessionSnapshot,omitempty"`
	Response        *Response              `json:"response,omitempty"`
	Event           *watch.Event           `json:"event,omitempty"`
}
