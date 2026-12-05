package events

// The rule for cancelling an event (spec "Cancelling an event"). No SQL, no HTTP.

// Cancel returns e cancelled. Drafts, published events and events that have already
// started can all be cancelled; a cancelled event can't be cancelled again (409
// event_cancelled). Cancelling is permanent: every other change refuses a cancelled event
// too (CheckNotCancelled).
func (e Event) Cancel() (Event, error) {
	if err := e.CheckNotCancelled(); err != nil {
		return e, err
	}
	e.Status = Cancelled
	return e, nil
}
