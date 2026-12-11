package holds

import (
	"time"
)

// EndedText tells the next command that uses an ended hold's lease why and when the hold
// ended, so a hold that ended on its own (its dead-man, a lost stream) is not mistaken for
// one the caller released. reason, at and detail are the hold's Ending; at may be zero
// while the hold is still ending.
func EndedText(id string, reason Reason, at time.Time, detail string, deadMan time.Duration) string {
	when := ""
	if !at.IsZero() {
		when = " at " + at.UTC().Format(time.RFC3339)
	}
	text := "hold " + id + " ended" + when + ": " + reasonText(reason, deadMan)
	if detail != "" {
		text += " (" + detail + ")"
	}
	return text + "; open a new hold with `port session hold`"
}

func reasonText(reason Reason, deadMan time.Duration) string {
	switch reason {
	case ReasonReleased:
		return "it was released"
	case ReasonDeadMan:
		return "its dead-man ended it after " + deadMan.String() + " with no command under its lease"
	case ReasonPreempted:
		return "another viewer took the camera stream"
	case ReasonSessionExpired:
		return "the shared camera session expired"
	case ReasonSessionClosed:
		return "the shared camera session closed for every viewer"
	case ReasonHostShutdown, ReasonHostPaused:
		return "the session host stopped or was paused (" + string(reason) + ")"
	case "":
		return "it is ending"
	default:
		return string(reason)
	}
}

// endedError is the hold_ended answer to a command under the lease of hold h, which is no
// longer live.
func endedError(h Hold) *Error {
	var ending Ending
	if h.Ending != nil {
		ending = *h.Ending
	}
	return &Error{Code: CodeHoldEnded, Message: EndedText(h.ID, ending.Reason, ending.At, ending.Detail, h.DeadMan)}
}

// heldText is the hold_owned_by_other answer to a second hold on an endpoint: it names the
// hold in the way, how long it has sat idle and when its dead-man ends it, and how to free
// the endpoint now.
func heldText(endpointID string, h Hold, now time.Time) string {
	text := "endpoint " + endpointID + " is already held by " + h.ID + " (" + string(h.State)
	if h.State == StateLive {
		idle := now.Sub(h.LastCommandAt).Round(time.Second)
		ends := h.LastCommandAt.Add(h.DeadMan).UTC().Format(time.RFC3339)
		text += ", last command " + idle.String() + " ago; its dead-man ends it at " + ends + " unless a command comes first"
	}
	return text + "); release it with `port session release " + h.ID + "`, or send under its lease"
}
