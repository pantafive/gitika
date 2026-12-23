package desktop

// failedAction is an agent client's last Connect, Update or Disconnect that failed. Checking the client again keeps
// its error, so Settings shows it with Retry until an action for that client succeeds; Retry repeats it.
type failedAction struct {
	err   error
	retry func() error
}

// over is the error the client's row shows: the failed action's, else the one its status check reports.
func (f failedAction) over(statusError string) string {
	if f.err != nil {
		return f.err.Error()
	}
	return statusError
}

// recordAction keeps an action's failure, or forgets the earlier one when the action succeeded.
func (s *Service) recordAction(failed *failedAction, err error, retry func() error) {
	s.update(func() {
		*failed = failedAction{}
		if err != nil {
			*failed = failedAction{err: err, retry: retry}
		}
	})
}

// retryAction repeats the client's failed action, or checks the client again when none failed.
func (s *Service) retryAction(failed *failedAction, check func() error) error {
	s.mu.Lock()
	retry := failed.retry
	s.mu.Unlock()
	if retry == nil {
		return check()
	}
	return retry()
}
