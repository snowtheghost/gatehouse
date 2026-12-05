package events

import (
	"errors"
	"testing"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

// "Drafts and events that have already started can be cancelled. Cancelling is permanent."
// "Editing, publishing or cancelling a cancelled event ... returns 409 event_cancelled."
func TestEventCancel(t *testing.T) {
	for _, st := range []string{Draft, Published} {
		e, err := Event{ID: "evt_x", Status: st}.Cancel()
		if err != nil || e.Status != Cancelled || e.ID != "evt_x" {
			t.Fatalf("%s: %+v %v", st, e, err)
		}
	}
	_, err := Event{Status: Cancelled}.Cancel()
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.EventCancelled {
		t.Fatalf("cancelled twice: %v", err)
	}
}
