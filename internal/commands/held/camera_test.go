package held

import (
	"bytes"
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/capture"
	"github.com/portpowered/portos-cli/internal/commands/commandtest"
	"github.com/portpowered/portos-cli/internal/logging"
)

// countingCamera counts the disconnects the held camera sends.
type countingCamera struct {
	*commandtest.PionCamera
	disconnects atomic.Int32
	lifetime    atomic.Int64
}

func (c *countingCamera) Send(ctx context.Context, request *api.CreateMessageRequest, keys ...string) (*api.MessageRequest, error) {
	switch request.Message.Header.Name {
	case "disconnect-session":
		c.disconnects.Add(1)
	case api.INTERFACE_PORTOS_RTC_SESSION_INITIATE_SESSION_WITH_OFFER:
		c.lifetime.Store(int64(request.Message.Body["sessionDuration"].(int)))
	}
	return c.PionCamera.Send(ctx, request, keys...)
}

type countingClient struct {
	apiclient.Client
	camera *countingCamera
}

func (c countingClient) Messages() apiclient.MessagesClient { return c.camera }

func (c countingClient) Relay() apiclient.RelayClient {
	return commandtest.CameraClient{}.Relay()
}

func holdTestCamera(t *testing.T, seconds int) (*HeldCamera, *countingCamera) {
	t.Helper()
	camera := &countingCamera{PionCamera: &commandtest.PionCamera{T: t, Source: commandtest.FFmpegSource(t, seconds, 15)}}
	recorder := capture.NewRecorder(countingClient{camera: camera}, logging.NewLoggerRef())
	recorder.ICEServers = nil
	held, err := HoldCamera(t.Context(), recorder, HeldCameraParams{
		EndpointID: "camera", SessionDomain: "cli", SessionID: "held", Lifetime: 30 * time.Minute,
	})
	if err != nil {
		t.Fatalf("HoldCamera: %v", err)
	}
	t.Cleanup(func() { _ = held.Close(context.Background()) })
	return held, camera
}

func isJPEG(data []byte) bool { return bytes.HasPrefix(data, []byte{0xff, 0xd8}) }

func TestHeldCameraServesTheNewestFrameAcrossSegments(t *testing.T) {
	// Not parallel: it bounds how old or late a frame is, so this package's other cameras must not load it.
	held, camera := holdTestCamera(t, 8)
	if got := camera.lifetime.Load(); got != 1800 {
		t.Fatalf("asked for a %d s camera session, want 1800", got)
	}
	// Ages are taken from when the snapshot was asked for, so a slow decode under load does not
	// count against the frame.
	asked := time.Now()
	jpeg, at, err := held.Latest(t.Context(), time.Second)
	if err != nil || !isJPEG(jpeg) {
		t.Fatalf("first snapshot: %v (%d bytes)", err, len(jpeg))
	}
	if age := asked.Sub(at); age > time.Second {
		t.Fatalf("first frame is %s old", age)
	}
	// Past one segment span the camera keeps serving from a rotated segment.
	time.Sleep(heldSegmentSpan + 1500*time.Millisecond)
	asked = time.Now()
	jpeg, at, err = held.Latest(t.Context(), time.Second)
	if err != nil || !isJPEG(jpeg) {
		t.Fatalf("snapshot after rotation: %v (%d bytes)", err, len(jpeg))
	}
	if age := asked.Sub(at); age > time.Second {
		t.Fatalf("frame after rotation is %s old", age)
	}
	held.mu.Lock()
	segments := held.counter
	held.mu.Unlock()
	if segments < 2 {
		t.Fatalf("the camera wrote %d segments, want a rotation", segments)
	}
}

func TestHeldCameraCloseDisconnectsAndEndsTheStream(t *testing.T) {
	t.Parallel()
	held, camera := holdTestCamera(t, 3)
	if err := held.Close(t.Context()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case <-held.Done():
	case <-time.After(time.Second):
		t.Fatal("Done did not close")
	}
	if got := camera.disconnects.Load(); got != 1 {
		t.Fatalf("sent %d disconnects, want 1", got)
	}
	if _, _, err := held.Latest(t.Context(), time.Second); err == nil {
		t.Fatal("a closed camera served a frame")
	}
}

func TestHeldCameraRefusesAShortLifetime(t *testing.T) {
	recorder := capture.NewRecorder(commandtest.CameraClient{Camera: &commandtest.PionCamera{T: t}}, logging.NewLoggerRef())
	if _, err := HoldCamera(t.Context(), recorder, HeldCameraParams{EndpointID: "camera", SessionID: "held"}); err == nil {
		t.Fatal("a zero lifetime was accepted")
	}
}
