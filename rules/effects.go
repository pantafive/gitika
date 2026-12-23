package rules

type PeopleOutcome string

type AgentDelivery string

type DeliveryChannel string

// Visible asks the agent to show the event to the person; Hidden keeps it out of the conversation.
const (
	ChannelVisible DeliveryChannel = "visible"
	ChannelHidden  DeliveryChannel = "hidden"
)

func (c DeliveryChannel) Effective() DeliveryChannel {
	if c == ChannelHidden {
		return c
	}
	return ChannelVisible
}

func (d AgentDelivery) Channel(fallback DeliveryChannel) DeliveryChannel {
	switch d {
	case AgentHidden:
		return ChannelHidden
	case AgentVisible:
		return ChannelVisible
	default:
		return fallback.Effective()
	}
}

const (
	PeopleShow   PeopleOutcome = "show"
	PeopleQuiet  PeopleOutcome = "show_quietly"
	PeopleHide   PeopleOutcome = "hide"
	AgentDefault AgentDelivery = "default"
	AgentVisible AgentDelivery = "visible"
	AgentHidden  AgentDelivery = "hidden"
	AgentSkip    AgentDelivery = "skip"
)

// PeopleOutcomes are the outcomes a person chooses from: Notify, Events only and Hidden.
func PeopleOutcomes() []PeopleOutcome {
	return []PeopleOutcome{PeopleShow, PeopleQuiet, PeopleHide}
}

func AgentDeliveries() []AgentDelivery {
	return []AgentDelivery{AgentDefault, AgentVisible, AgentHidden, AgentSkip}
}

type PeopleEffect struct {
	Outcome  PeopleOutcome `json:"outcome"`
	MarkRead bool          `json:"mark_read"`
}

// Presence selects recipients; absence continues to the next matching rule.
type Effects struct {
	People *PeopleEffect `json:"people,omitempty"`
	Agents AgentDelivery `json:"agents,omitempty"`
}

func (e Effects) Includes(recipient Audience) bool {
	if recipient == AudienceAgents {
		return e.Agents != ""
	}
	return e.People != nil
}

func (e Effects) Validate() error {
	if e.People == nil && e.Agents == "" {
		return &FieldError{Path: "then", Message: "needs people or agents"}
	}
	if e.People != nil {
		switch e.People.Outcome {
		case PeopleShow, PeopleQuiet, PeopleHide:
		default:
			return &FieldError{Path: "then.people.outcome", Message: "must be one of " + allowed(PeopleOutcomes())}
		}
	}
	if e.Agents != "" && e.Agents != AgentDefault && e.Agents != AgentVisible && e.Agents != AgentHidden && e.Agents != AgentSkip {
		return &FieldError{Path: "then.agents", Message: "must be default, visible, hidden or skip"}
	}
	return nil
}

// Verdict is what the effect does to a notification.
func (p PeopleEffect) Verdict() Then {
	t := Then{Inbox: InboxShow, MarkRead: p.MarkRead}
	switch p.Outcome {
	case PeopleQuiet:
	case PeopleShow:
		t.Banner = true
	case PeopleHide:
		t.Inbox = InboxHide
	}
	return t
}
