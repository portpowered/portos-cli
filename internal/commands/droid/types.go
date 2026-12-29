package droid

import "time"

// The droid API (/agents, /agent-sessions) is internal, so the models generated from the public
// document leave it out. These hold the fields the commands use, as api/restful_interfaces names them.

// Session statuses the commands act on.
const (
	statusStarting = "STARTING"
	statusRunning  = "RUNNING"
	statusPaused   = "PAUSED"
	statusEnded    = "ENDED"
)

// Session is up to 24 hours in which one droid holds one device.
type Session struct {
	ID         string        `json:"id"`
	AgentID    string        `json:"agentId"`
	EndpointID string        `json:"endpointId"`
	Status     string        `json:"status"`
	Error      *SessionError `json:"error,omitempty"`
	StartTime  time.Time     `json:"startTime"`
}

// SessionError says why a session ended or its container stopped.
type SessionError struct {
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// Task is one thing a droid was told to do, with the droid's note on how it went.
type Task struct {
	ID        string    `json:"id"`
	SessionID string    `json:"sessionId"`
	Text      string    `json:"text"`
	Status    string    `json:"status"`
	Note      string    `json:"note,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

type startRequest struct {
	AgentSession sessionInput `json:"agentSession"`
}

type sessionInput struct {
	EndpointID  string `json:"endpointId"`
	Instruction string `json:"instruction,omitempty"`
}

type desiredStateRequest struct {
	DesiredState string `json:"desiredState"`
	Instruction  string `json:"instruction,omitempty"`
}
