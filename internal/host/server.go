// Package host is the local long-lived session host: one per config dir,
// listening on a unix socket, keeping all state in memory.
package host

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
)

// StateEnded is the HoldStatus.State of a hold that is over. Ended holds stay
// listed so their ending can be read, but they do not keep the host alive.
const StateEnded = "ended"

// releaseTimeout bounds how long DELETE /holds/{id} waits for the sessions to
// close (the robot is sent home within it, retrying the dock through provider
// timeouts for up to motion.CloseBudget).
const releaseTimeout = 150 * time.Second

// openTimeout bounds how long POST /holds waits for the sessions to open. A
// motion session sends nothing to the robot when it opens (remote control starts
// with the first move), so this covers the camera's open, the same minute the
// camera gives a renewal to open its replacement stream.
const openTimeout = 60 * time.Second

// LeaseHeader carries the hold lease on POST /message-requests.
const LeaseHeader = "Portos-Lease"

// Headers of a POST /recordings reply, whose body is the raw video. VideoStartedAtHeader is
// when the first frame arrived (RFC 3339, nanoseconds), to align a capture of the microphone.
const (
	VideoCodecHeader     = "Portos-Video-Codec"
	FrameRateHeader      = "Portos-Frame-Rate"
	VideoStartedAtHeader = "Portos-Video-Started-At"
)

// Headers of a POST /audio-captures reply, whose body is Ogg/Opus: the window asked for, when
// the first packet in it arrived (absent when none did), and how many packets it holds. Times
// are RFC 3339 with nanoseconds.
const (
	CaptureFromHeader    = "Portos-Capture-From"
	CaptureUntilHeader   = "Portos-Capture-Until"
	AudioStartedAtHeader = "Portos-Audio-Started-At"
	AudioPacketsHeader   = "Portos-Audio-Packets"
)

// MaxRecordingSeconds is the longest recording POST /recordings takes.
const MaxRecordingSeconds = 600

// Host error codes the routes themselves produce.
const (
	CodeInvalidRequest = "invalid_request"
	CodeHostClosing    = "host_closing"
	CodeHoldNotFound   = "hold_not_found"
	CodeHoldFailed     = "hold_failed"
	CodeDispatchFailed = "dispatch_failed"
)

// EndingStatus is why and when a hold ended.
type EndingStatus struct {
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
	Detail string    `json:"detail,omitempty"`
}

// MotionStatus is the motion session of a hold.
type MotionStatus struct {
	SeqNum        int                                `json:"seqNum"`
	LastMoveAt    time.Time                          `json:"lastMoveAt"`
	Pose          *api.SpatialInterfacePoseAttribute `json:"pose"`
	KeepaliveMode string                             `json:"keepaliveMode"`
	Pending       int                                `json:"pending"`
}

// CameraStatus is a hold's camera: whether its stream is live, when the host
// renews it, and why it stopped if it did.
type CameraStatus struct {
	Live        bool       `json:"live"`
	OpenedAt    time.Time  `json:"openedAt"`
	RenewsAt    time.Time  `json:"renewsAt"`
	Renewals    int        `json:"renewals"`
	LastFrameAt *time.Time `json:"lastFrameAt,omitempty"`
	LostReason  string     `json:"lostReason,omitempty"`
	// Shared is true for a camera attached to a shared session; ExpiresAt is when that
	// session ends, and the hold ends with it.
	Shared    bool       `json:"shared,omitempty"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	// Listening is true when the hold receives the camera's microphone, Talking when it has a
	// talkback track that play-audio plays on.
	Listening bool `json:"listening,omitempty"`
	Talking   bool `json:"talking,omitempty"`
}

// HoldStatus is the JSON shape of one hold. It never carries the lease.
type HoldStatus struct {
	ID             string        `json:"id"`
	EndpointID     string        `json:"endpointId"`
	Kinds          []string      `json:"kinds"`
	State          string        `json:"state"`
	OpenedAt       time.Time     `json:"openedAt"`
	LastCommandAt  time.Time     `json:"lastCommandAt"`
	DeadManSeconds int           `json:"deadManSeconds"`
	Ending         *EndingStatus `json:"ending,omitempty"`
	Motion         *MotionStatus `json:"motion,omitempty"`
	Camera         *CameraStatus `json:"camera,omitempty"`
}

// OpenedHold is the reply to POST /holds: the hold and the lease that proves
// ownership of it. The lease is returned only here.
type OpenedHold struct {
	HoldStatus
	Lease string `json:"lease"`
}

// OpenHoldRequest is the body of POST /holds.
type OpenHoldRequest struct {
	EndpointID     string   `json:"endpointId"`
	Kinds          []string `json:"kinds"`
	DeadManSeconds int      `json:"deadManSeconds,omitempty"`
	// Shared attaches the camera as one subscriber of the endpoint's shared session.
	Shared bool `json:"shared,omitempty"`
	// Listen receives the camera's microphone; Talk gives a shared camera a talkback track.
	Listen bool `json:"listen,omitempty"`
	Talk   bool `json:"talk,omitempty"`
}

// RecordRequest is the body of POST /recordings.
type RecordRequest struct {
	EndpointID      string  `json:"endpointId"`
	DurationSeconds float64 `json:"durationSeconds"`
}

// Recording is video recorded from a held camera, at Path on the host's disk: raw H264 or IVF
// to be played at FrameRate, whose first frame arrived at StartedAt. The route sends it as the
// reply body and removes it.
type Recording struct {
	Path      string
	Codec     string
	FrameRate float64
	StartedAt time.Time
}

// CaptureRequest is the body of POST /audio-captures. From is when the window starts (now when
// absent); it may be up to two minutes in the past.
type CaptureRequest struct {
	EndpointID      string     `json:"endpointId"`
	From            *time.Time `json:"from,omitempty"`
	DurationSeconds float64    `json:"durationSeconds"`
}

// AudioCapture is microphone audio captured from a listening held camera, as Ogg/Opus at Path
// on the host's disk. The route sends it as the reply body and removes it.
type AudioCapture struct {
	Path          string
	From          time.Time
	Until         time.Time
	FirstPacketAt time.Time
	Packets       int
}

// RecordingService records a held camera under a hold's lease.
type RecordingService interface {
	Record(ctx context.Context, lease, endpointID string, duration time.Duration) (Recording, error)
	// Capture returns the camera's microphone audio for the window, under a listening hold.
	Capture(ctx context.Context, lease, endpointID string, from time.Time, duration time.Duration) (AudioCapture, error)
}

// ListHoldsResponse is the reply to GET /holds.
type ListHoldsResponse struct {
	Holds []HoldStatus `json:"holds"`
}

// StatusResponse is the body of GET /status.
type StatusResponse struct {
	Version   string       `json:"version"`
	Pid       int          `json:"pid"`
	StartedAt time.Time    `json:"startedAt"`
	Holds     []HoldStatus `json:"holds"`
}

// ErrorBody is the JSON error every route except /message-requests replies with.
type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// CodedError is an error with a stable machine code; routes reply with it.
type CodedError struct {
	Code    string
	Message string
}

// Error implements error.
func (e *CodedError) Error() string { return e.Code + ": " + e.Message }

// HoldService is the hold side of the host. The hostservices package adapts the
// holds and motion services to it.
type HoldService interface {
	// List returns every hold, ended ones included.
	List() []HoldStatus
	Open(ctx context.Context, req OpenHoldRequest) (OpenedHold, error)
	Get(id string) (HoldStatus, error)
	Release(ctx context.Context, id string) error
}

// MessageService answers capability messages sent under a hold's lease.
type MessageService interface {
	Dispatch(ctx context.Context, lease string, req *api.CreateMessageRequest) (*api.MessageRequest, error)
}

// Services are the in-memory services the host serves. A nil field means that
// part is not available: no holds are listed and its routes return 404.
type Services struct {
	Holds      HoldService
	Messages   MessageService
	Recordings RecordingService
}

func (s Services) holds() []HoldStatus {
	if s.Holds == nil {
		return []HoldStatus{}
	}
	if holds := s.Holds.List(); holds != nil {
		return holds
	}
	return []HoldStatus{}
}

// activeHolds counts the holds that are not over.
func (s Services) activeHolds() int {
	n := 0
	for _, h := range s.holds() {
		if h.State != StateEnded {
			n++
		}
	}
	return n
}

func newHandler(version string, started time.Time, services Services, g *gate) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, StatusResponse{
			Version:   version,
			Pid:       os.Getpid(),
			StartedAt: started,
			Holds:     services.holds(),
		})
	})
	if services.Holds != nil {
		mountHolds(mux, services.Holds, g)
	}
	if services.Messages != nil {
		mountMessages(mux, services.Messages)
	}
	if services.Recordings != nil {
		mountRecordings(mux, services.Recordings)
	}
	return mux
}

func mountHolds(mux *http.ServeMux, holds HoldService, g *gate) {
	mux.HandleFunc("POST /holds", func(w http.ResponseWriter, r *http.Request) {
		// The idle exit and this route must not race: once the host starts
		// closing it refuses, and the client starts a fresh host.
		if !g.enter() {
			writeError(w, http.StatusServiceUnavailable, CodeHostClosing, "the session host is shutting down; retry")
			return
		}
		defer g.leave()
		var req OpenHoldRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.EndpointID == "" || len(req.Kinds) == 0 || req.DeadManSeconds < 0 {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, "a hold needs endpointId, kinds and a non-negative deadManSeconds")
			return
		}
		// Opening a session outlives the caller: a camera stream that opened must
		// be closed again, so the open runs to its end on a context the caller's
		// interrupt cannot cancel, and a caller that left gets its hold released.
		openCtx, cancelOpen := context.WithTimeout(context.WithoutCancel(r.Context()), openTimeout)
		defer cancelOpen()
		opened, err := holds.Open(openCtx, req)
		if err != nil {
			writeHoldError(w, err)
			return
		}
		if r.Context().Err() != nil {
			// The caller is gone and never saw the lease: end the hold now so
			// the session is closed and the robot docked rather than left open.
			releaseCtx, cancelRelease := context.WithTimeout(context.WithoutCancel(r.Context()), releaseTimeout)
			defer cancelRelease()
			_ = holds.Release(releaseCtx, opened.ID)
			return
		}
		writeJSON(w, http.StatusCreated, opened)
	})
	mux.HandleFunc("GET /holds", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, ListHoldsResponse{Holds: holds.List()})
	})
	mux.HandleFunc("GET /holds/{id}", func(w http.ResponseWriter, r *http.Request) {
		hold, err := holds.Get(r.PathValue("id"))
		if err != nil {
			writeHoldError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, hold)
	})
	mux.HandleFunc("DELETE /holds/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		// Sending the robot home outlives the caller, so detach from its
		// connection and bound the wait.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), releaseTimeout)
		defer cancel()
		releaseErr := holds.Release(ctx, id)
		var coded *CodedError
		if errors.As(releaseErr, &coded) {
			writeHoldError(w, releaseErr)
			return
		}
		hold, err := holds.Get(id)
		if err != nil {
			writeHoldError(w, err)
			return
		}
		if releaseErr != nil {
			// The hold is over, but a session did not close cleanly: say so.
			writeError(w, http.StatusBadGateway, CodeHoldFailed, releaseErr.Error())
			return
		}
		writeJSON(w, http.StatusOK, hold)
	})
}

func mountMessages(mux *http.ServeMux, messages MessageService) {
	mux.HandleFunc("POST /message-requests", func(w http.ResponseWriter, r *http.Request) {
		var req api.CreateMessageRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, "the body must be a message request")
			return
		}
		reply, err := messages.Dispatch(r.Context(), r.Header.Get(LeaseHeader), &req)
		if err != nil {
			writeError(w, http.StatusBadGateway, CodeDispatchFailed, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, reply)
	})
}

// mountRecordings serves POST /recordings: the held camera's video for the requested duration,
// as raw H264 or IVF with its codec and frame rate in headers. It replies once the recording ends.
func mountRecordings(mux *http.ServeMux, recordings RecordingService) {
	mux.HandleFunc("POST /recordings", func(w http.ResponseWriter, r *http.Request) {
		var req RecordRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.EndpointID == "" ||
			req.DurationSeconds <= 0 || req.DurationSeconds > MaxRecordingSeconds {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, "a recording needs endpointId and durationSeconds between 0 and 600")
			return
		}
		duration := time.Duration(req.DurationSeconds * float64(time.Second))
		clip, err := recordings.Record(r.Context(), r.Header.Get(LeaseHeader), req.EndpointID, duration)
		if err != nil {
			writeHoldError(w, err)
			return
		}
		defer func() { _ = os.Remove(clip.Path) }()
		file, err := os.Open(clip.Path)
		if err != nil {
			writeError(w, http.StatusInternalServerError, CodeHoldFailed, "read the recording: "+err.Error())
			return
		}
		defer func() { _ = file.Close() }()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set(VideoCodecHeader, clip.Codec)
		w.Header().Set(FrameRateHeader, strconv.FormatFloat(clip.FrameRate, 'f', -1, 64))
		if !clip.StartedAt.IsZero() {
			w.Header().Set(VideoStartedAtHeader, clip.StartedAt.UTC().Format(time.RFC3339Nano))
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, file)
	})
	mux.HandleFunc("POST /audio-captures", func(w http.ResponseWriter, r *http.Request) {
		serveCapture(w, r, recordings)
	})
}

// serveCapture serves POST /audio-captures: the held camera's microphone for the window, as
// Ogg/Opus with the window and first packet in headers. It replies once the window has passed.
func serveCapture(w http.ResponseWriter, r *http.Request, recordings RecordingService) {
	var req CaptureRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.EndpointID == "" ||
		req.DurationSeconds <= 0 || req.DurationSeconds > MaxRecordingSeconds {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "an audio capture needs endpointId and durationSeconds between 0 and 600")
		return
	}
	var from time.Time
	if req.From != nil {
		from = *req.From
	}
	duration := time.Duration(req.DurationSeconds * float64(time.Second))
	audio, err := recordings.Capture(r.Context(), r.Header.Get(LeaseHeader), req.EndpointID, from, duration)
	if err != nil {
		writeHoldError(w, err)
		return
	}
	defer func() { _ = os.Remove(audio.Path) }()
	file, err := os.Open(audio.Path)
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeHoldFailed, "read the audio capture: "+err.Error())
		return
	}
	defer func() { _ = file.Close() }()
	w.Header().Set("Content-Type", "audio/ogg")
	w.Header().Set(CaptureFromHeader, audio.From.UTC().Format(time.RFC3339Nano))
	w.Header().Set(CaptureUntilHeader, audio.Until.UTC().Format(time.RFC3339Nano))
	if !audio.FirstPacketAt.IsZero() {
		w.Header().Set(AudioStartedAtHeader, audio.FirstPacketAt.UTC().Format(time.RFC3339Nano))
	}
	w.Header().Set(AudioPacketsHeader, strconv.Itoa(audio.Packets))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, file)
}

func writeHoldError(w http.ResponseWriter, err error) {
	var coded *CodedError
	if errors.As(err, &coded) {
		status := http.StatusConflict
		switch coded.Code {
		case CodeHoldNotFound:
			status = http.StatusNotFound
		case CodeInvalidRequest:
			status = http.StatusBadRequest
		}
		writeError(w, status, coded.Code, coded.Message)
		return
	}
	writeError(w, http.StatusInternalServerError, CodeHoldFailed, err.Error())
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, ErrorBody{Code: code, Message: message})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
