package inbox_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/inbox"
)

func linkNotification(target string, kind inbox.LinkKind, parent string) inbox.Notification {
	n := notification("1", morning)
	n.URL, n.LinkKind, n.LinkParentURL = target, kind, parent
	return n
}

func TestReadLinkEnrichmentCannotRetargetHistoricalEvents(t *testing.T) {
	const parent = "https://code.example.com/workspace/item?selected=12"
	const event = "https://code.example.com/activity/42"
	const other = "https://code.example.com/activity/43"
	for _, tc := range []struct {
		name             string
		old, fresh, want inbox.Notification
	}{
		{"custom parent to custom event", linkNotification(parent, inbox.LinkParent, ""), linkNotification(event, inbox.LinkEvent, parent), linkNotification(event, inbox.LinkEvent, parent)},
		{"no event downgrade", linkNotification(event, inbox.LinkEvent, parent), linkNotification(parent, inbox.LinkParent, ""), linkNotification(event, inbox.LinkEvent, parent)},
		{"no event retarget", linkNotification(event, inbox.LinkEvent, parent), linkNotification(other, inbox.LinkEvent, parent), linkNotification(event, inbox.LinkEvent, parent)},
		{"no event to unknown", linkNotification(event, inbox.LinkEvent, parent), linkNotification(other, inbox.LinkUnknown, ""), linkNotification(event, inbox.LinkEvent, parent)},
		{"no parent to parent retarget", linkNotification(parent, inbox.LinkParent, ""), linkNotification(other, inbox.LinkParent, ""), linkNotification(parent, inbox.LinkParent, "")},
		{"no parent to unknown", linkNotification(parent, inbox.LinkParent, ""), linkNotification(event, inbox.LinkUnknown, parent), linkNotification(parent, inbox.LinkParent, "")},
		{"event must identify parent", linkNotification(parent, inbox.LinkParent, ""), linkNotification(event, inbox.LinkEvent, ""), linkNotification(parent, inbox.LinkParent, "")},
		{"different parent identity", linkNotification(parent, inbox.LinkParent, ""), linkNotification(event, inbox.LinkEvent, other), linkNotification(parent, inbox.LinkParent, "")},
		{"no foreign origin", linkNotification(parent, inbox.LinkParent, ""), linkNotification("https://other.example.com/activity/42", inbox.LinkEvent, parent), linkNotification(parent, inbox.LinkParent, "")},
		{"no foreign port", linkNotification(parent, inbox.LinkParent, ""), linkNotification("https://code.example.com:8443/activity/42", inbox.LinkEvent, parent), linkNotification(parent, inbox.LinkParent, "")},
		{"no changed scheme", linkNotification(parent, inbox.LinkParent, ""), linkNotification("http://code.example.com/activity/42", inbox.LinkEvent, parent), linkNotification(parent, inbox.LinkParent, "")},
		{"no missing link", linkNotification(parent, inbox.LinkParent, ""), linkNotification("", inbox.LinkEvent, parent), linkNotification(parent, inbox.LinkParent, "")},
		{"empty destination accepts provenance", linkNotification("", inbox.LinkUnknown, ""), linkNotification(event, inbox.LinkEvent, parent), linkNotification(event, inbox.LinkEvent, parent)},
		{"unknown saved parent stays conservative", linkNotification(parent, inbox.LinkUnknown, ""), linkNotification(event, inbox.LinkEvent, parent), linkNotification(parent, inbox.LinkUnknown, "")},
		{"unknown saved event stays conservative", linkNotification(event, inbox.LinkUnknown, ""), linkNotification(other, inbox.LinkEvent, parent), linkNotification(event, inbox.LinkUnknown, "")},
		{"identical URL learns parent", linkNotification(parent, inbox.LinkUnknown, ""), linkNotification(parent, inbox.LinkParent, ""), linkNotification(parent, inbox.LinkParent, "")},
		{"identical URL learns event", linkNotification(event, inbox.LinkUnknown, ""), linkNotification(event, inbox.LinkEvent, parent), linkNotification(event, inbox.LinkEvent, parent)},
		{"identical URL promotes parent to event", linkNotification(event, inbox.LinkParent, ""), linkNotification(event, inbox.LinkEvent, parent), linkNotification(event, inbox.LinkEvent, parent)},
		{"identical URL keeps event classification", linkNotification(event, inbox.LinkEvent, parent), linkNotification(event, inbox.LinkParent, ""), linkNotification(event, inbox.LinkEvent, parent)},
		{"identical unknown retains provenance", linkNotification(event, inbox.LinkEvent, parent), linkNotification(event, inbox.LinkUnknown, ""), linkNotification(event, inbox.LinkEvent, parent)},
		{"identical event recovers parent identity", linkNotification(event, inbox.LinkEvent, ""), linkNotification(event, inbox.LinkEvent, parent), linkNotification(event, inbox.LinkEvent, parent)},
		{"malformed parent cannot enrich", linkNotification("https://%", inbox.LinkParent, ""), linkNotification(event, inbox.LinkEvent, "https://%"), linkNotification("https://%", inbox.LinkParent, "")},
		{"malformed event cannot enrich", linkNotification(parent, inbox.LinkParent, ""), linkNotification("https://%", inbox.LinkEvent, parent), linkNotification(parent, inbox.LinkParent, "")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			box := inbox.New(jane)
			box.Sync([]inbox.Notification{tc.old}, morning)
			box.MarkRead(tc.old.ID)
			box.Sync([]inbox.Notification{tc.fresh}, morning.Add(time.Minute))
			assert.Equal(t, []inbox.Notification{read(tc.want)}, stored(box))
			assert.Equal(t, []inbox.Record{{Notification: read(tc.want)}}, box.Records())
		})
	}
}

func TestReadLinkEnrichmentRespectsCommitAndQueryIdentity(t *testing.T) {
	const repository = "https://code.example.com/team/rocket"
	for _, tc := range []struct {
		name, old, fresh, parent string
		kind                     inbox.LinkKind
		improves                 bool
	}{
		{"pull comment", repository + "/pull/12", repository + "/pull/12#issuecomment-42", repository + "/pull/12", inbox.LinkParent, true},
		{"issue comment", repository + "/issues/12", repository + "/issues/12#issuecomment-42", repository + "/issues/12", inbox.LinkParent, true},
		{"merge request note", repository + "/-/merge_requests/12", repository + "/-/merge_requests/12#note_42", repository + "/-/merge_requests/12", inbox.LinkParent, true},
		{"workflow run", repository + "/actions", repository + "/actions/runs/42", repository + "/actions", inbox.LinkParent, true},
		{"same commit comment", repository + "/commit/abcdef", repository + "/commit/abcdef#commitcomment-42", repository + "/commit/abcdef", inbox.LinkParent, true},
		{"different commit", repository + "/commit/abcdef", repository + "/commit/abc123#commitcomment-42", repository + "/commit/abc123", inbox.LinkParent, false},
		{"query check event identity", repository + "/actions?check_run_id=42", repository + "/actions/runs/43", repository + "/actions", inbox.LinkEvent, false},
		{"query PR event identity", repository + "/pull/12?check_run_id=42", repository + "/pull/12#issuecomment-43", repository + "/pull/12", inbox.LinkEvent, false},
		{"legacy provider parent is not inferred", repository + "/pull/12", repository + "/pull/12#issuecomment-42", repository + "/pull/12", inbox.LinkUnknown, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := linkNotification(tc.old, tc.kind, "")
			fresh := linkNotification(tc.fresh, inbox.LinkEvent, tc.parent)
			box := inbox.New(jane)
			box.Sync([]inbox.Notification{old}, morning)
			box.MarkRead(old.ID)
			box.Sync([]inbox.Notification{fresh}, morning.Add(time.Minute))
			want := old
			if tc.improves {
				want = fresh
			}
			assert.Equal(t, []inbox.Notification{read(want)}, stored(box))
		})
	}
}

func TestReadLinkProvenanceSurvivesSavingAndEnablesLaterEnrichment(t *testing.T) {
	const parent = "https://code.example.com/folder/custom-parent"
	const event = "https://code.example.com/timeline/custom-event"
	box := inbox.New(jane)
	box.Restore([]inbox.Record{{Notification: read(linkNotification(parent, inbox.LinkUnknown, ""))}}, morning)
	box.Sync([]inbox.Notification{linkNotification(parent, inbox.LinkParent, "")}, morning)
	restarted := inbox.New(jane)
	restarted.Restore(roundTrip(t, box.Records()), morning)
	fresh := linkNotification(event, inbox.LinkEvent, parent)
	restarted.Sync([]inbox.Notification{fresh}, morning)
	assert.Equal(t, []inbox.Notification{read(fresh)}, stored(restarted))

	restoredEvent := inbox.New(jane)
	restoredEvent.Restore(roundTrip(t, restarted.Records()), morning)
	retargeted := linkNotification(event+"/later", inbox.LinkEvent, parent)
	restoredEvent.Sync([]inbox.Notification{retargeted}, morning)
	assert.Equal(t, []inbox.Notification{read(fresh)}, stored(restoredEvent))
}

func roundTrip(t *testing.T, records []inbox.Record) []inbox.Record {
	t.Helper()
	encoded, err := json.Marshal(records)
	require.NoError(t, err)
	var saved []inbox.Record
	require.NoError(t, json.Unmarshal(encoded, &saved))
	return saved
}

func TestReadBodyRecoveryRequiresTheRetainedDestination(t *testing.T) {
	const parent = "https://code.example.com/custom-parent"
	const event = "https://code.example.com/custom-event"
	for _, tc := range []struct {
		name              string
		old, fresh        inbox.Notification
		oldBody, wantBody string
	}{
		{"same event recovers full text", linkNotification(event, inbox.LinkEvent, parent), linkNotification(event, inbox.LinkEvent, parent), "", "Fresh text\n\nFull event body"},
		{"enriched parent recovers full text", linkNotification(parent, inbox.LinkParent, ""), linkNotification(event, inbox.LinkEvent, parent), "", "Fresh text\n\nFull event body"},
		{"unknown parent does not borrow event body", linkNotification(parent, inbox.LinkUnknown, ""), linkNotification(event, inbox.LinkEvent, parent), "", ""},
		{"different historical event does not borrow body", linkNotification(event, inbox.LinkEvent, parent), linkNotification(event+"/later", inbox.LinkEvent, parent), "", ""},
		{"existing historical body stays unchanged", linkNotification(event, inbox.LinkEvent, parent), linkNotification(event+"/later", inbox.LinkEvent, parent), "Historical text", "Historical text"},
		{"existing full body is not replaced", linkNotification(event, inbox.LinkEvent, parent), linkNotification(event, inbox.LinkEvent, parent), "Original full text", "Original full text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.old.Body = tc.oldBody
			tc.fresh.Body = "Fresh text\n\nFull event body"
			box := inbox.New(jane)
			box.Sync([]inbox.Notification{tc.old}, morning)
			box.MarkRead(tc.old.ID)
			box.Sync([]inbox.Notification{tc.fresh}, morning.Add(time.Minute))
			require.Len(t, stored(box), 1)
			assert.Equal(t, tc.wantBody, stored(box)[0].Body)
		})
	}
}
