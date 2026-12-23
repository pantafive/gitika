package agentdelivery

// SetDeliveryError records why the session's latest delivery failed and how many events it gave up, or clears both
// with an empty problem. Dropped events add up until a delivery succeeds.
func (s *Connection) SetDeliveryError(problem string, dropped int) {
	h := s.hub
	h.mu.Lock()
	if s.closed || s.paused || (s.deliveryError == problem && dropped == 0) {
		h.mu.Unlock()
		return
	}
	s.deliveryError = problem
	if problem == "" {
		s.droppedEvents = 0
	} else {
		s.droppedEvents += dropped
	}
	h.mu.Unlock()
	h.changed()
}
