package desktop

import (
	"errors"
	"fmt"

	"github.com/pantafive/gitika/agentfeedback"
	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/watch"
)

var errFeedbackUnavailable = errors.New("event feedback is unavailable")

func (c *agentConnection) feedbackOwner() agentfeedback.Session {
	return agentfeedback.Session{Client: c.client, ID: c.session}
}

func (w *agentWatch) isMuted(owner agentfeedback.Session, event watch.Event) bool {
	if w.feedback == nil {
		return false
	}
	muted, err := w.feedback.Suppress(owner, event)
	if err != nil {
		w.logger.Warn("check event mute", "error", err)
	}
	return muted
}

// prepareFeedback runs after shared and session filters. Only an event offered
// for delivery can carry a receipt, including one retained for a later lease.
func (c *agentConnection) prepareFeedback(event *watch.Event) bool {
	store := c.watch.feedback
	if store == nil || c.session == "" {
		return false
	}
	owner := c.feedbackOwner()
	if c.watch.isMuted(owner, *event) {
		return true
	}
	delivery, err := store.RecordDelivery(owner, *event)
	if err != nil {
		c.watch.logger.Warn("prepare event feedback", "error", err)
		return false
	}
	event.Feedback = &watch.EventFeedback{
		ReceiptID:     delivery.ReceiptID,
		Own:           watch.FeedbackTally(delivery.Evidence.Own),
		Others:        watch.FeedbackTally(delivery.Evidence.Others),
		OtherEvents:   watch.FeedbackTally(delivery.Evidence.OtherEvents),
		MutedByOthers: delivery.Evidence.MutedByOthers,
	}
	return false
}

func (c *agentConnection) eventFeedback(request agentwire.Request) agentwire.Response {
	store := c.watch.feedback
	response := agentwire.Response{ID: request.ID}
	if store == nil {
		response.Error = errFeedbackUnavailable.Error()
		return response
	}
	if c.session == "" {
		response.Error = "event feedback requires an identified session"
		return response
	}
	owner := c.feedbackOwner()
	var err error
	switch request.Op {
	case agentwire.OpRecordEventFeedback:
		return c.recordFeedback(request, owner)
	case agentwire.OpMuteSimilarEvents:
		var mute agentfeedback.Mute
		mute, err = store.Mute(owner, request.ReceiptID)
		if err == nil {
			response.EventMute = &mute
		}
	case agentwire.OpListEventMutes:
		mutes := store.Mutes(owner)
		response.EventMutes = &mutes
	case agentwire.OpResumeEventMute:
		err = store.Resume(owner, request.MuteID)
	case agentwire.OpAuditEventFeedback:
		return c.feedbackAudit(request, owner)
	case agentwire.OpListEventFeedback:
		if err = feedbackPagination(request); err == nil {
			opinions := store.Opinions(owner, request.FeedbackOffset, request.AuditLimit)
			response.EventOpinions = &opinions
		}
	default:
		err = fmt.Errorf("unknown feedback operation %q", request.Op)
	}
	if err != nil {
		response.Error = err.Error()
	}
	return response
}

func feedbackPagination(request agentwire.Request) error {
	if request.AuditLimit < 0 || request.AuditLimit > 20 || request.FeedbackOffset < 0 {
		return errors.New("limit must be 0..20 and offset cannot be negative")
	}
	return nil
}

func (c *agentConnection) feedbackAudit(request agentwire.Request, owner agentfeedback.Session) agentwire.Response {
	response := agentwire.Response{ID: request.ID}
	if err := feedbackPagination(request); err != nil {
		response.Error = err.Error()
		return response
	}
	if (request.Account == "") != (request.Repository == "") {
		response.Error = "provide account and repository together"
		return response
	}
	audit := c.watch.feedback.Audit(owner, agentfeedback.AuditQuery{
		Account: request.Account, Repository: request.Repository, Limit: request.AuditLimit, Offset: request.FeedbackOffset,
	})
	response.EventAudit = &audit
	return response
}

func (c *agentConnection) recordFeedback(request agentwire.Request, owner agentfeedback.Session) agentwire.Response {
	store := c.watch.feedback
	if store == nil {
		return agentwire.Response{ID: request.ID, Error: errFeedbackUnavailable.Error()}
	}
	evidence, err := store.RecordOpinion(owner, request.ReceiptID, request.Disposition)
	if err != nil {
		return agentwire.Response{ID: request.ID, Error: err.Error()}
	}
	return agentwire.Response{ID: request.ID, EventEvidence: &evidence}
}
