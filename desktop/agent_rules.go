package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/rulesfile"
)

const previewSampleSize = 10

var ruleOps = map[agentwire.Op]bool{
	agentwire.OpListNotifications: true,
	agentwire.OpListRules:         true,
	agentwire.OpPreviewRule:       true,
	agentwire.OpAddRule:           true,
	agentwire.OpUpdateRule:        true,
	agentwire.OpDeleteRule:        true,
}

var (
	errRuleRequired     = errors.New("rule is required")
	errRuleNameRequired = errors.New("ruleName is required")
	errNegativePosition = errors.New("position must be 0 or more")
	errHidesEverything  = errors.New("this rule has no condition, so it would hide every notification or mark it read; add a condition to when, or let the user make such a rule in Gitika")
)

// agentRules serves the rule operations of agent sessions through the same save path as the Rules tab, so a rule
// made by an agent differs from one made in the app only by the author it records.
type agentDelivery struct {
	verdict rules.Verdict
	format  string
}

type agentRules struct {
	state  func() State
	edit   func(editor string, edit func(current []rules.Rule) ([]rules.Rule, error)) error
	decide func(inbox.Notification, string) agentDelivery
	// editor is the client that asks, recorded as the author of the rules it changes.
	editor string
}

func (r agentRules) handle(request agentwire.Request, client string) agentwire.Response {
	r.editor = client
	response := agentwire.Response{ID: request.ID}
	var err error
	if request.Op != agentwire.OpListNotifications && r.state().RulesFile.Error != "" {
		response.Error = errRulesFileBroken.Error() + ": " + r.state().RulesFile.Error
		return response
	}
	switch request.Op {
	case agentwire.OpListNotifications:
		response.Notifications = r.notifications(request.Account, request.IncludeHidden)
	case agentwire.OpListRules:
		state := r.state()
		response.Rules, response.Revision = state.Rules, state.RulesFile.Revision
		return response
	case agentwire.OpPreviewRule:
		response.Preview, err = r.preview(request.Rule, request.Position)
		if err == nil {
			response.Revision = response.Preview.Revision
			return response
		}
	case agentwire.OpAddRule:
		response.Rule, err = r.add(request.Rule, request.Position, request.ExpectedRevision)
	case agentwire.OpUpdateRule:
		response.Rule, err = r.update(request.RuleName, request.Rule, request.ExpectedRevision)
	case agentwire.OpDeleteRule:
		err = r.delete(request.RuleName, request.ExpectedRevision)
	default:
		err = fmt.Errorf("unknown rule operation %q", request.Op)
	}
	if err != nil {
		response.Error = err.Error()
	}
	response.Revision = r.state().RulesFile.Revision
	return response
}

func (r agentRules) notifications(account forge.AccountID, includeHidden bool) []agentwire.InboxEntry {
	state := r.state()
	addresses := map[forge.AccountID]string{}
	for _, status := range state.Accounts {
		addresses[status.Account.ID] = status.Address
	}
	entries := []agentwire.InboxEntry{}
	for _, item := range state.Items {
		isHidden := item.Verdict.Inbox == rules.InboxHide
		if (account != "" && item.Notification.Account != account) || (isHidden && !includeHidden) {
			continue
		}
		entries = append(entries, agentwire.InboxEntry{
			Notification: item.Notification,
			Address:      addresses[item.Notification.Account],
			Verdict:      item.Verdict,
		})
	}
	return entries
}

func (r agentRules) preview(raw json.RawMessage, position *int) (*agentwire.RulePreview, error) {
	state := r.state()
	rule, err := parseAgentRule(raw, state.Accounts)
	if err != nil {
		return nil, err
	}
	// An existing rule being previewed is replaced, not compared with itself.
	others := slices.DeleteFunc(slices.Clone(state.Rules), func(other rules.Rule) bool { return rules.SameName(other.Name, rule.Name) })
	at, err := insertionIndex(position, len(others))
	if err != nil {
		return nil, err
	}
	accounts := accountsOf(state.Accounts)
	rule.Enabled = true
	alone, err := rules.NewFilter([]rules.Rule{rule}, accounts)
	if err != nil {
		return nil, err
	}
	earlier, err := rules.NewFilter(others[:at], accounts)
	if err != nil {
		return nil, err
	}

	preview := &agentwire.RulePreview{
		Revision: state.RulesFile.Revision, Sample: []inbox.Notification{}, ShadowedBy: []agentwire.ShadowingRule{},
		Effects: rule.Then, Basis: "current inbox snapshots; agent matches may differ when full event text or metadata differs",
	}
	if rule.Then.Agents != "" && rule.Then.Agents != rules.AgentSkip {
		preview.EffectiveAgentChannels = map[string]rules.DeliveryChannel{
			"codex":       rule.Then.Agents.Channel(state.Preferences.AgentChannel("codex")),
			"claude-code": rule.Then.Agents.Channel(state.Preferences.AgentChannel("claude-code")),
		}
		preview.Basis += "; effectiveAgentChannels uses each origin client preference; destination capability is not evaluated"
	}
	shadowCounts := map[string]int{}
	for _, item := range state.Items {
		countAgentPreview(preview, alone, earlier, item.Notification)
		if alone.Decide(item.Notification).Rule == "" {
			continue
		}
		preview.Matches++
		if len(preview.Sample) < previewSampleSize {
			preview.Sample = append(preview.Sample, item.Notification)
		}
		if decider := earlier.Decide(item.Notification).Rule; decider != "" {
			shadowCounts[decider]++
			continue
		}
		preview.Decides++
	}
	for _, other := range others[:at] {
		if count := shadowCounts[other.Name]; count > 0 {
			preview.ShadowedBy = append(preview.ShadowedBy, agentwire.ShadowingRule{Name: other.Name, Count: count})
		}
	}
	return preview, nil
}

func countAgentPreview(preview *agentwire.RulePreview, alone, earlier rules.Filter, notification inbox.Notification) {
	notification.Reason, notification.RawReason = "", ""
	if alone.DecideFor(notification, rules.AudienceAgents).Rule == "" {
		return
	}
	preview.AgentMatches++
	if earlier.DecideFor(notification, rules.AudienceAgents).Rule == "" {
		preview.AgentDecides++
	}
}

func (r agentRules) add(raw json.RawMessage, position *int, revision *uint64) (*rules.Rule, error) {
	rule, err := parseAgentRule(raw, r.state().Accounts)
	if err != nil {
		return nil, err
	}
	err = r.edit(r.editor, func(current []rules.Rule) ([]rules.Rule, error) {
		if err := r.checkRevision(revision); err != nil {
			return nil, err
		}
		if slices.ContainsFunc(current, func(other rules.Rule) bool { return rules.SameName(other.Name, rule.Name) }) {
			return nil, fmt.Errorf("a rule named %q already exists; use update_rule to change it", rule.Name)
		}
		at, err := insertionIndex(position, len(current))
		if err != nil {
			return nil, err
		}
		return slices.Insert(current, at, rule), nil
	})
	if err != nil {
		return nil, err
	}
	return &rule, nil
}

func (r agentRules) update(name string, raw json.RawMessage, revision *uint64) (*rules.Rule, error) {
	if strings.TrimSpace(name) == "" {
		return nil, errRuleNameRequired
	}
	rule, err := parseAgentRule(raw, r.state().Accounts)
	if err != nil {
		return nil, err
	}
	err = r.edit(r.editor, func(current []rules.Rule) ([]rules.Rule, error) {
		if err := r.checkRevision(revision); err != nil {
			return nil, err
		}
		i, err := ruleIndex(current, name)
		if err != nil {
			return nil, err
		}
		current[i] = rule
		return current, nil
	})
	if err != nil {
		return nil, err
	}
	return &rule, nil
}

func (r agentRules) delete(name string, revision *uint64) error {
	if strings.TrimSpace(name) == "" {
		return errRuleNameRequired
	}
	return r.edit(r.editor, func(current []rules.Rule) ([]rules.Rule, error) {
		if err := r.checkRevision(revision); err != nil {
			return nil, err
		}
		i, err := ruleIndex(current, name)
		if err != nil {
			return nil, err
		}
		return slices.Delete(current, i, i+1), nil
	})
}

func (r agentRules) checkRevision(revision *uint64) error {
	if revision != nil && *revision != r.state().RulesFile.Revision {
		return errRulesChanged
	}
	return nil
}

// Agents are held to more than the Rules tab's save: even a disabled rule must be valid, and accounts must
// name signed-in ones, since an agent cannot see a mistake the way a person sees the form. Nor may one agent's rule
// empty the person's inbox.
func parseAgentRule(raw json.RawMessage, accounts []AccountStatus) (rules.Rule, error) {
	if len(raw) == 0 {
		return rules.Rule{}, errRuleRequired
	}
	rule, err := rulesfile.ParseRule(raw)
	if err != nil {
		return rules.Rule{}, err
	}
	if err := rules.Validate([]rules.Rule{rule}); err != nil {
		return rules.Rule{}, err
	}
	if people := rule.Then.People; people != nil && rule.When.MatchesEverything() && (people.Outcome == rules.PeopleHide || people.MarkRead) {
		return rules.Rule{}, errHidesEverything
	}
	if !rule.Enabled {
		return rule, nil
	}
	known := make([]string, 0, len(accounts))
	for _, status := range accounts {
		known = append(known, status.Account.Address())
	}
	for i, address := range rule.When.Account {
		if !slices.Contains(known, strings.ToLower(address)) {
			return rules.Rule{}, fmt.Errorf("when.account[%d] %q is not a signed-in account; use one of %s", i, address, strings.Join(known, ", "))
		}
	}
	return rule, nil
}

func accountsOf(statuses []AccountStatus) []forge.Account {
	accounts := make([]forge.Account, 0, len(statuses))
	for _, status := range statuses {
		accounts = append(accounts, status.Account)
	}
	return accounts
}

func insertionIndex(position *int, length int) (int, error) {
	if position == nil {
		return 0, nil
	}
	if *position < 0 {
		return 0, errNegativePosition
	}
	return min(*position, length), nil
}

func ruleIndex(list []rules.Rule, name string) (int, error) {
	i := slices.IndexFunc(list, func(rule rules.Rule) bool { return rules.SameName(rule.Name, name) })
	if i < 0 {
		return 0, fmt.Errorf("no rule is named %q; list_rules shows the names", name)
	}
	return i, nil
}
