package desktop

import (
	"time"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/forge"
)

// Departure is a card's reasons that left Needs you, seen by the refresh at At. Events lists it, since the forge often
// sends nothing when, say, a rerun turns CI green.
type Departure struct {
	Item    attention.WorkItem     `json:"item"`
	Reasons []attention.WorkReason `json:"reasons"`
	At      time.Time              `json:"at"`
	// Skipped is a card the person skipped, with all its reasons; otherwise the reasons left by themselves.
	Skipped bool `json:"skipped,omitempty"`
}

// maxDepartures bounds the departures an account keeps; the oldest go first.
const maxDepartures = 200

func keepDepartures(kept []Departure, leaves []attention.Entry, at time.Time) []Departure {
	for _, leave := range leaves {
		kept = append(kept, Departure{Item: leave.Item, Reasons: leave.Reasons, At: at})
	}
	return kept[max(0, len(kept)-maxDepartures):]
}

// keepSkip lists a skipped card as a departure with all its reasons, Reply needed among them.
func keepSkip(kept []Departure, item attention.WorkItem, at time.Time) []Departure {
	kept = append(kept, Departure{Item: item, Reasons: item.Reasons, At: at, Skipped: true})
	return kept[max(0, len(kept)-maxDepartures):]
}

// restoreDepartures picks an account's departures from those kept across a restart.
func restoreDepartures(kept []Departure, account forge.AccountID) []Departure {
	var restored []Departure
	for _, departure := range kept {
		if departure.Item.Account == account {
			restored = append(restored, departure)
		}
	}
	return restored[max(0, len(restored)-maxDepartures):]
}
