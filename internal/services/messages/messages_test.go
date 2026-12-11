package messages

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/clock"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/services/holds"
	"github.com/stretchr/testify/require"
)

type fakeAuth struct {
	err             error
	lease, endpoint string
	kind            holds.Kind
	calls           int
}

func (f *fakeAuth) Authorize(lease, endpointID string, kind holds.Kind) (holds.Hold, error) {
	f.lease, f.endpoint, f.kind = lease, endpointID, kind
	f.calls++
	if f.err != nil {
		return holds.Hold{}, f.err
	}
	return holds.Hold{ID: "hold-1", EndpointID: endpointID}, nil
}

type fakeMover struct {
	err    error
	holdID string
	body   map[string]any
	reply  *api.MessageRequest
	// tripped records a GoToPoint, and tripErr is what it returns.
	tripped bool
	tripErr error
}

func (f *fakeMover) GoToPoint(_ context.Context, holdID string, body map[string]any) (*api.MessageRequest, error) {
	f.tripped = true
	f.holdID, f.body = holdID, body
	return f.reply, f.tripErr
}

func (f *fakeMover) Move(_ context.Context, holdID string, body map[string]any) (*api.MessageRequest, error) {
	f.holdID, f.body = holdID, body
	return f.reply, f.err
}

func request(name string) *api.CreateMessageRequest {
	ns := api.INTERFACE_PORTOS_REMOTE_CONTROL
	return &api.CreateMessageRequest{
		Target:  api.CreateMessageTarget{Type: api.EndpointTarget, Id: "ep/1"},
		Message: api.Message{Header: &api.MessageHeader{Namespace: ns, Name: name, Version: "1.0"}, Body: map[string]any{"velocity": 0.2}},
	}
}

type fakeSnapshots struct {
	holdID   string
	jpeg     []byte
	err      error
	played   []byte
	playErr  error
	stepName string
	stepBody map[string]any
	stepErr  error
}

func (f *fakeSnapshots) Snapshot(_ context.Context, holdID string) ([]byte, time.Time, error) {
	f.holdID = holdID
	return f.jpeg, time.Unix(2000, 0), f.err
}

func (f *fakeSnapshots) PlayAudio(_ context.Context, holdID string, ogg []byte) (time.Duration, error) {
	f.holdID = holdID
	if f.playErr != nil {
		return 0, f.playErr
	}
	f.played = ogg
	return time.Second, nil
}

func (f *fakeSnapshots) PTZ(_ context.Context, holdID, name string, body map[string]any) (*api.MessageRequest, error) {
	f.holdID = holdID
	f.stepName = name
	f.stepBody = body
	return &api.MessageRequest{Id: "stepped", Status: api.MessageRequestStatusSUCCEEDED}, f.stepErr
}

func newService(auth *fakeAuth, mover *fakeMover) Service {
	return New(auth, mover, &fakeSnapshots{}, clock.NewFake(time.Unix(1000, 0)))
}

func TestDispatchRoutesMove(t *testing.T) {
	auth := &fakeAuth{}
	want := &api.MessageRequest{Id: "from-port-os", Status: api.MessageRequestStatusSUCCEEDED}
	mover := &fakeMover{reply: want}
	reply, err := newService(auth, mover).Dispatch(t.Context(), "the-lease", request("move"))
	require.NoError(t, err)
	require.Same(t, want, reply)
	require.Equal(t, "hold-1", mover.holdID)
	require.Equal(t, 0.2, mover.body["velocity"])
	require.Equal(t, "the-lease", auth.lease)
	require.Equal(t, "ep/1", auth.endpoint)
	require.Equal(t, holds.KindMotion, auth.kind)
}

func TestDispatchRejectsStartSession(t *testing.T) {
	for _, name := range []string{"start-session", "end-session"} {
		mover := &fakeMover{}
		reply, err := newService(&fakeAuth{}, mover).Dispatch(t.Context(), "the-lease", request(name))
		require.NoError(t, err)
		require.Equal(t, api.MessageRequestStatusFAILED, reply.Status)
		require.Equal(t, holds.CodeHoldOwnsSession, exitcode.ProviderCode(reply))
		require.Equal(t, api.REJECTED, reply.Errors[0].Code)
		require.Equal(t, exitcode.ExitHold, exitcode.Code(&apiclient.MessageRequestFailed{Request: reply}))
		require.Empty(t, mover.holdID, "a rejected session message must not move the robot")
	}
}

func TestDispatchNotServed(t *testing.T) {
	req := request("turn-on")
	req.Message.Header.Namespace = api.INTERFACE_PORTOS_POWER
	reply, err := newService(&fakeAuth{}, &fakeMover{}).Dispatch(t.Context(), "the-lease", req)
	require.NoError(t, err)
	require.Equal(t, holds.CodeNotServedByHold, exitcode.ProviderCode(reply))
}

func TestDispatchHoldErrorsBecomeReplies(t *testing.T) {
	auth := &fakeAuth{err: &holds.Error{Code: holds.CodeHoldLeaseRequired, Message: "pass the lease"}}
	reply, err := newService(auth, &fakeMover{}).Dispatch(t.Context(), "", request("move"))
	require.NoError(t, err)
	require.Equal(t, holds.CodeHoldLeaseRequired, exitcode.ProviderCode(reply))
	require.Equal(t, exitcode.ExitHold, exitcode.Code(&apiclient.MessageRequestFailed{Request: reply}))
	require.Equal(t, "ep/1", reply.Errors[0].TargetId)
}

// authSequence authorizes the first call and reports the hold ended afterwards.
type authSequence struct{ calls int }

func (a *authSequence) Authorize(_, endpointID string, _ holds.Kind) (holds.Hold, error) {
	a.calls++
	if a.calls > 1 {
		return holds.Hold{}, &holds.Error{Code: holds.CodeHoldEnded, Message: "hold-1 has ended"}
	}
	return holds.Hold{ID: "hold-1", EndpointID: endpointID}, nil
}

func TestDispatchSessionEndedBetweenAuthorizeAndMove(t *testing.T) {
	mover := &fakeMover{err: errors.New("motion: the motion session has ended")}
	reply, err := New(&authSequence{}, mover, &fakeSnapshots{}, clock.NewFake(time.Unix(1000, 0))).Dispatch(t.Context(), "lease", request("move"))
	require.NoError(t, err)
	require.Equal(t, holds.CodeHoldEnded, exitcode.ProviderCode(reply))
	require.Equal(t, exitcode.ExitHold, exitcode.Code(&apiclient.MessageRequestFailed{Request: reply}))
}

func TestDispatchMoveErrorWhileHoldLiveStaysAnError(t *testing.T) {
	mover := &fakeMover{err: errors.New("transport down")}
	_, err := newService(&fakeAuth{}, mover).Dispatch(t.Context(), "lease", request("move"))
	require.Error(t, err)
}

func snapshotRequest(name string) *api.CreateMessageRequest {
	return &api.CreateMessageRequest{
		Target:  api.CreateMessageTarget{Type: api.EndpointTarget, Id: "ep/1"},
		Message: api.Message{Header: &api.MessageHeader{Namespace: api.INTERFACE_PORTOS_SNAPSHOT, Name: name, Version: "1.0"}, Body: map[string]any{"responseFormat": "BASE64"}},
	}
}

func TestDispatchServesASnapshotFromTheHeldCamera(t *testing.T) {
	auth := &fakeAuth{}
	snaps := &fakeSnapshots{jpeg: []byte{0xff, 0xd8, 0x01}}
	reply, err := New(auth, &fakeMover{}, snaps, clock.NewFake(time.Unix(1000, 0))).Dispatch(t.Context(), "the-lease", snapshotRequest("get-snapshot"))
	require.NoError(t, err)
	require.Equal(t, holds.KindCamera, auth.kind)
	require.Equal(t, "hold-1", snaps.holdID)
	require.Equal(t, api.MessageRequestStatusSUCCEEDED, reply.Status)
	require.Len(t, reply.Results, 1)
	message := reply.Results[0].Message
	require.Equal(t, api.INTERFACE_PORTOS_SNAPSHOT_GET_SNAPSHOT_RESPONSE, message.Header.Name)
	image := message.Body["image"].(map[string]any)
	require.Equal(t, "image/jpeg", image["mimeType"])
	require.Equal(t, "/9gB", image["data"]) // base64 of ff d8 01
	require.Equal(t, "1970-01-01T00:33:20Z", message.Body["timeOfSample"])
}

func TestDispatchSnapshotRefusals(t *testing.T) {
	unavailable := &holds.Error{Code: holds.CodeCameraUnavailable, Message: "the held camera stopped"}
	reply, err := newServiceWithSnapshots(&fakeAuth{}, &fakeSnapshots{err: unavailable}).Dispatch(t.Context(), "lease", snapshotRequest("get-snapshot"))
	require.NoError(t, err)
	require.Equal(t, holds.CodeCameraUnavailable, exitcode.ProviderCode(reply))
	require.Equal(t, exitcode.ExitCamera, exitcode.Code(&apiclient.MessageRequestFailed{Request: reply}))

	noCamera := &fakeAuth{err: &holds.Error{Code: holds.CodeHoldLeaseRequired, Message: "no lease"}}
	reply, err = newServiceWithSnapshots(noCamera, &fakeSnapshots{}).Dispatch(t.Context(), "", snapshotRequest("get-snapshot"))
	require.NoError(t, err)
	require.Equal(t, holds.CodeHoldLeaseRequired, exitcode.ProviderCode(reply))

	reply, err = newServiceWithSnapshots(&fakeAuth{}, &fakeSnapshots{}).Dispatch(t.Context(), "lease", snapshotRequest("get-event-image"))
	require.NoError(t, err)
	require.Equal(t, holds.CodeNotServedByHold, exitcode.ProviderCode(reply))

	_, err = newServiceWithSnapshots(&fakeAuth{}, &fakeSnapshots{err: errors.New("disk full")}).Dispatch(t.Context(), "lease", snapshotRequest("get-snapshot"))
	require.Error(t, err)
}

func newServiceWithSnapshots(auth *fakeAuth, snaps *fakeSnapshots) Service {
	return New(auth, &fakeMover{}, snaps, clock.NewFake(time.Unix(1000, 0)))
}

func playAudioRequest(name string, audio map[string]any) *api.CreateMessageRequest {
	return &api.CreateMessageRequest{
		Target:  api.CreateMessageTarget{Type: api.EndpointTarget, Id: "ep/1"},
		Message: api.Message{Header: &api.MessageHeader{Namespace: api.INTERFACE_PORTOS_MEDIA_PLAYER, Name: name, Version: "1.0"}, Body: map[string]any{"audio": audio}},
	}
}

func TestDispatchPlaysAClipOnTheHeldCamera(t *testing.T) {
	auth := &fakeAuth{}
	camera := &fakeSnapshots{}
	clip := []byte("OggS clip")
	reply, err := newServiceWithSnapshots(auth, camera).Dispatch(t.Context(), "the-lease",
		playAudioRequest("play-audio", map[string]any{"data": base64.StdEncoding.EncodeToString(clip), "mimeType": "audio/ogg; codecs=opus"}))
	require.NoError(t, err)
	require.Equal(t, holds.KindCamera, auth.kind)
	require.Equal(t, api.MessageRequestStatusSUCCEEDED, reply.Status)
	require.Equal(t, clip, camera.played)
	require.Equal(t, api.INTERFACE_PORTOS_MEDIA_PLAYER_PLAYBACK_RESULT, reply.Results[0].Message.Header.Name)
}

func TestDispatchPlayAudioRefusals(t *testing.T) {
	ogg := base64.StdEncoding.EncodeToString([]byte("OggS"))
	cases := []struct {
		name    string
		message string
		audio   map[string]any
		camera  *fakeSnapshots
		code    string
		exit    int
	}{
		{"a URL", "play-audio", map[string]any{"url": "https://media.example.com/a.mp3"}, &fakeSnapshots{}, holds.CodeInvalidRequest, exitcode.ExitInvalid},
		{"not Ogg", "play-audio", map[string]any{"data": ogg, "mimeType": "audio/mpeg"}, &fakeSnapshots{}, holds.CodeInvalidRequest, exitcode.ExitInvalid},
		{"busy", "play-audio", map[string]any{"data": ogg, "mimeType": "audio/ogg"}, &fakeSnapshots{playErr: &holds.Error{Code: holds.CodeTalkbackBusy}}, holds.CodeTalkbackBusy, exitcode.ExitBusy},
		{"camera lost", "play-audio", map[string]any{"data": ogg, "mimeType": "audio/ogg"}, &fakeSnapshots{playErr: &holds.Error{Code: holds.CodeCameraUnavailable}}, holds.CodeCameraUnavailable, exitcode.ExitCamera},
		{"another media message", "pause", nil, &fakeSnapshots{}, holds.CodeNotServedByHold, exitcode.ExitFailure},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reply, err := newServiceWithSnapshots(&fakeAuth{}, tc.camera).Dispatch(t.Context(), "lease", playAudioRequest(tc.message, tc.audio))
			require.NoError(t, err)
			require.Equal(t, tc.code, exitcode.ProviderCode(reply))
			require.Equal(t, tc.exit, exitcode.Code(&apiclient.MessageRequestFailed{Request: reply}))
			require.Nil(t, tc.camera.played)
		})
	}
}

func TestDispatchRefusesCameraSessionMessagesUnderAHold(t *testing.T) {
	request := &api.CreateMessageRequest{
		Target:  api.CreateMessageTarget{Type: api.EndpointTarget, Id: "ep/1"},
		Message: api.Message{Header: &api.MessageHeader{Namespace: api.INTERFACE_PORTOS_RTC_SESSION, Name: "initiate-session-with-offer", Version: "1.0"}},
	}
	reply, err := newServiceWithSnapshots(&fakeAuth{}, &fakeSnapshots{}).Dispatch(t.Context(), "lease", request)
	require.NoError(t, err)
	require.Equal(t, holds.CodeHoldOwnsSession, exitcode.ProviderCode(reply))
	require.Equal(t, exitcode.ExitHold, exitcode.Code(&apiclient.MessageRequestFailed{Request: reply}))
}

func goToPointRequest() *api.CreateMessageRequest {
	req := request("go-to-point")
	req.Message.Header.Namespace = api.INTERFACE_PORTOS_ROBOTIC_VACUUM_CLEANER
	req.Message.Body = map[string]any{"relativeToGroupRouteId": "sim/floor"}
	return req
}

func TestDispatchRoutesGoToPointToTheMotionSession(t *testing.T) {
	auth := &fakeAuth{}
	want := &api.MessageRequest{Id: "arrived", Status: api.MessageRequestStatusSUCCEEDED}
	mover := &fakeMover{reply: want}
	reply, err := newService(auth, mover).Dispatch(t.Context(), "the-lease", goToPointRequest())
	require.NoError(t, err)
	require.Same(t, want, reply)
	require.True(t, mover.tripped)
	require.Equal(t, "hold-1", mover.holdID)
	require.Equal(t, "sim/floor", mover.body["relativeToGroupRouteId"])
	require.Equal(t, holds.KindMotion, auth.kind)
	require.Equal(t, 2, auth.calls, "the trip is activity: the lease is stamped again when it ends")
}

func TestDispatchGoToPointPassesPortOSRefusalThrough(t *testing.T) {
	refusal := &api.MessageRequest{Id: "refused", Status: api.MessageRequestStatusFAILED}
	reply, err := newService(&fakeAuth{}, &fakeMover{reply: refusal}).Dispatch(t.Context(), "the-lease", goToPointRequest())
	require.NoError(t, err)
	require.Same(t, refusal, reply)
}

func TestDispatchGoToPointTripFailureIsATypedRefusal(t *testing.T) {
	mover := &fakeMover{tripErr: &holds.Error{Code: "go_to_point_timeout", Message: "still travelling"}}
	reply, err := newService(&fakeAuth{}, mover).Dispatch(t.Context(), "the-lease", goToPointRequest())
	require.NoError(t, err)
	require.Equal(t, api.MessageRequestStatusFAILED, reply.Status)
	require.Equal(t, "go_to_point_timeout", exitcode.ProviderCode(reply))
	require.Equal(t, exitcode.ExitNotCarriedOut, exitcode.Code(&apiclient.MessageRequestFailed{Request: reply}))
}

func TestDispatchGoToPointNeedsTheLease(t *testing.T) {
	mover := &fakeMover{}
	reply, err := newService(&fakeAuth{err: &holds.Error{Code: holds.CodeHoldLeaseRequired, Message: "lease"}}, mover).Dispatch(t.Context(), "", goToPointRequest())
	require.NoError(t, err)
	require.Equal(t, holds.CodeHoldLeaseRequired, exitcode.ProviderCode(reply))
	require.False(t, mover.tripped)
}

func TestDispatchOtherVacuumMessagesAreNotServed(t *testing.T) {
	req := goToPointRequest()
	req.Message.Header.Name = "return-to-dock"
	mover := &fakeMover{}
	reply, err := newService(&fakeAuth{}, mover).Dispatch(t.Context(), "the-lease", req)
	require.NoError(t, err)
	require.Equal(t, holds.CodeNotServedByHold, exitcode.ProviderCode(reply))
	require.False(t, mover.tripped)
}

func stepRequest(name string) *api.CreateMessageRequest {
	return &api.CreateMessageRequest{
		Target: api.CreateMessageTarget{Type: api.EndpointTarget, Id: "ep/1"},
		Message: api.Message{
			Header: &api.MessageHeader{Namespace: api.INTERFACE_PORTOS_CAMERA, Name: name, Version: "1.0"},
			Body:   map[string]any{"direction": "LEFT", "sessionId": "caller-made-up"},
		},
	}
}

func TestDispatchTurnsTheHeldCameraInItsOwnSession(t *testing.T) {
	for _, name := range []string{"step-ptz", "move-ptz", "stop-ptz"} {
		auth := &fakeAuth{}
		camera := &fakeSnapshots{}
		reply, err := New(auth, &fakeMover{}, camera, clock.NewFake(time.Unix(1000, 0))).Dispatch(t.Context(), "the-lease", stepRequest(name))
		require.NoError(t, err)
		require.Equal(t, "stepped", reply.Id)
		require.Equal(t, holds.KindCamera, auth.kind)
		require.Equal(t, "hold-1", camera.holdID)
		require.Equal(t, name, camera.stepName)
		require.Equal(t, "LEFT", camera.stepBody["direction"])
	}
}

func TestDispatchStepPTZNeedsTheLeaseAndServesNothingElseOfTheCameraNamespace(t *testing.T) {
	noLease := &fakeAuth{err: &holds.Error{Code: holds.CodeHoldLeaseRequired, Message: "no lease"}}
	reply, err := New(noLease, &fakeMover{}, &fakeSnapshots{}, clock.NewFake(time.Unix(1000, 0))).Dispatch(t.Context(), "", stepRequest("step-ptz"))
	require.NoError(t, err)
	require.Equal(t, holds.CodeHoldLeaseRequired, exitcode.ProviderCode(reply))
	require.Equal(t, exitcode.ExitHold, exitcode.Code(&apiclient.MessageRequestFailed{Request: reply}))

	reply, err = newService(&fakeAuth{}, &fakeMover{}).Dispatch(t.Context(), "lease", stepRequest("get-event-image"))
	require.NoError(t, err)
	require.Equal(t, holds.CodeNotServedByHold, exitcode.ProviderCode(reply))

	unavailable := &holds.Error{Code: holds.CodeCameraUnavailable, Message: "the held camera stopped"}
	reply, err = New(&fakeAuth{}, &fakeMover{}, &fakeSnapshots{stepErr: unavailable}, clock.NewFake(time.Unix(1000, 0))).Dispatch(t.Context(), "lease", stepRequest("step-ptz"))
	require.NoError(t, err)
	require.Equal(t, holds.CodeCameraUnavailable, exitcode.ProviderCode(reply))
}

func TestSharedHoldNoTalkbackExitsBusy(t *testing.T) {
	refusal := Refusal(time.Unix(1000, 0), "ep/1", holds.CodeSharedHoldNoTalkback, "no talkback")
	require.Equal(t, exitcode.ExitBusy, exitcode.Code(&apiclient.MessageRequestFailed{Request: refusal}))
}
