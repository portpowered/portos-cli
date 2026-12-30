package droid

import "time"

// Task is one thing a droid was told to do, with the droid's note on how it went. The document that lists
// tasks is internal, so the models generated from the public API leave it out. This holds the fields that
// the commands use, as api/restful_interfaces names them.
type Task struct {
	ID        string    `json:"id"`
	SessionID string    `json:"sessionId"`
	Text      string    `json:"text"`
	Status    string    `json:"status"`
	Note      string    `json:"note,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}
