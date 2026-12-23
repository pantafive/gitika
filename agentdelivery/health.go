package agentdelivery

// SessionFailure names what keeps events from reaching a session.
type SessionFailure string

// FailureDelivery is a delivery the agent did not accept, such as a queue command Codex refused.
const FailureDelivery SessionFailure = "delivery"

// Failure tells what keeps events from reaching the session now; empty when they reach it.
func (s Session) Failure() SessionFailure {
	if s.DeliveryError != "" {
		return FailureDelivery
	}
	return ""
}
