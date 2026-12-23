package host

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/portpowered/portos-cli/internal/commands/capture"
	"github.com/portpowered/portos-cli/internal/commands/held"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/services/camera"
	"github.com/portpowered/portos-cli/internal/services/holds"
)

// heldCameraOpener opens the session host's camera streams with the recorder's
// held peer.
type heldCameraOpener struct {
	recorder       *capture.Recorder
	configProvider *config.ManagerProvider
	opened         atomic.Int64
}

var _ camera.Opener = (*heldCameraOpener)(nil)

func (o *heldCameraOpener) Open(ctx context.Context, endpointID string, lifetime time.Duration) (camera.Stream, error) {
	return o.open(ctx, endpointID, lifetime, false)
}

// OpenShared attaches to the endpoint's shared session as a subscriber: receive-only video, plus
// the microphone and talkback that ctx's audio mark asks for.
func (o *heldCameraOpener) OpenShared(ctx context.Context, endpointID string, lifetime time.Duration) (camera.Stream, error) {
	return o.open(ctx, endpointID, lifetime, true)
}

func (o *heldCameraOpener) open(ctx context.Context, endpointID string, lifetime time.Duration, shared bool) (camera.Stream, error) {
	n := o.opened.Add(1)
	audio := holds.AudioOf(ctx)
	stream, err := held.HoldCamera(ctx, o.recorder, held.HeldCameraParams{
		EndpointID:    endpointID,
		SessionDomain: o.sessionDomain(),
		SessionID:     fmt.Sprintf("hold-camera-%d-%d", time.Now().UnixNano(), n),
		Lifetime:      lifetime,
		Shared:        shared,
		Listen:        audio.Listen,
		Talk:          audio.Talk,
	})
	if err != nil {
		return nil, err
	}
	return heldStream{stream}, nil
}

// heldStream gives the held camera's talkback errors the camera service's meaning.
type heldStream struct{ *held.HeldCamera }

func (s heldStream) Play(ctx context.Context, ogg []byte) (time.Duration, error) {
	length, err := s.HeldCamera.Play(ctx, ogg)
	switch {
	case errors.Is(err, held.ErrTalkbackBusy):
		return 0, camera.ErrTalkbackBusy
	case errors.Is(err, held.ErrClipInvalid):
		return 0, fmt.Errorf("%w: %v", camera.ErrClipInvalid, err)
	}
	return length, err
}

func (s heldStream) Record(ctx context.Context, duration time.Duration) (camera.Clip, error) {
	clip, err := s.HeldCamera.Record(ctx, duration)
	if err != nil {
		return camera.Clip{}, err
	}
	return camera.Clip{Path: clip.Path, Codec: clip.Codec, FrameRate: clip.FrameRate, StartedAt: clip.StartedAt}, nil
}

func (s heldStream) Capture(ctx context.Context, from time.Time, duration time.Duration) (camera.Audio, error) {
	audio, err := s.HeldCamera.Capture(ctx, from, duration)
	switch {
	case errors.Is(err, held.ErrCaptureWindow), errors.Is(err, held.ErrNotListening):
		return camera.Audio{}, fmt.Errorf("%w: %v", camera.ErrCaptureWindow, err)
	case err != nil:
		return camera.Audio{}, err
	}
	return camera.Audio{Path: audio.Path, From: audio.From, Until: audio.Until, FirstPacketAt: audio.FirstPacketAt, Packets: audio.Packets}, nil
}

// sessionDomain is the API host, as the snapshot and record commands use.
func (o *heldCameraOpener) sessionDomain() string {
	manager, err := o.configProvider.GetManager()
	if err != nil {
		return "cli"
	}
	cfg, err := manager.LoadConfig()
	if err != nil || cfg.APIBaseURL == "" {
		return "cli"
	}
	if u, err := url.Parse(cfg.APIBaseURL); err == nil && u.Host != "" {
		return u.Hostname()
	}
	return "cli"
}
