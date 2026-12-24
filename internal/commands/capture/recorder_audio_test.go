package capture

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/portpowered/portos-cli/internal/commands/commandtest"
	"github.com/portpowered/portos-cli/internal/commands/mediafile"
	"github.com/portpowered/portos-cli/internal/logging"
)

func recordFromCamera(t *testing.T, camera *commandtest.PionCamera, params RecorderParams) (*RecorderResult, error) {
	t.Helper()
	camera.T = t
	recorder := NewRecorder(commandtest.CameraClient{Camera: camera}, logging.NewLoggerRef())
	recorder.ICEServers = nil
	params.EndpointID, params.SessionID, params.SessionDomain = "camera", "test", "cli"
	return recorder.Run(t.Context(), params)
}

func TestRecorderWritesVideoAndOpusAudioTracks(t *testing.T) {
	t.Parallel()
	camera := &commandtest.PionCamera{Source: commandtest.SyntheticSource(6, 25), WithAudio: true, AudioDelay: 300 * time.Millisecond}
	result, err := recordFromCamera(t, camera, RecorderParams{Duration: 3 * time.Second, Audio: true})
	if err != nil {
		t.Fatal(err)
	}
	defer result.Remove()
	if !result.HasAudio() || result.VideoCodec != mediafile.VideoCodecH264 {
		t.Fatalf("result=%+v", result)
	}
	if result.FrameRate < 24 || result.FrameRate > 26 {
		t.Fatalf("frame rate %v, want about 25", result.FrameRate)
	}
	if result.VideoSpan < 2*time.Second || result.VideoSpan > 3500*time.Millisecond {
		t.Fatalf("video span %v for a 3 s capture", result.VideoSpan)
	}
	if head, _ := os.ReadFile(result.AudioPath); !bytes.HasPrefix(head, []byte("OggS")) || len(head) < 2000 {
		t.Fatalf("audio file is not a populated Ogg stream (%d bytes)", len(head))
	}
	if offset := result.AudioStart.Sub(result.VideoStart); offset < 150*time.Millisecond || offset > 600*time.Millisecond {
		t.Fatalf("audio started %v after video, want about 300 ms", offset)
	}
}

// A camera slow to send its first keyframe still yields the full duration: the window runs
// from the first recorded frame, and the audio keeps recording to the same end.
func TestRecorderCountsTheDurationFromTheFirstKeyframe(t *testing.T) {
	t.Parallel()
	src := commandtest.SyntheticSource(8, 25)
	for i := 0; i < 50; i++ { // the first keyframe arrives 2 s in
		src.Video[i] = commandtest.NAL(0x41, 0x9a, 0x24, 0x6c)
	}
	camera := &commandtest.PionCamera{Source: src, WithAudio: true}
	result, err := recordFromCamera(t, camera, RecorderParams{Duration: 3 * time.Second, Audio: true})
	if err != nil {
		t.Fatal(err)
	}
	defer result.Remove()
	if result.VideoSpan < 2800*time.Millisecond || result.VideoSpan > 3500*time.Millisecond {
		t.Fatalf("video span %v for a 3 s capture whose first keyframe came 2 s late", result.VideoSpan)
	}
	if lead := result.VideoStart.Sub(result.AudioStart); lead < 1500*time.Millisecond {
		t.Fatalf("the video started %v after the audio, want about 2 s", lead)
	}
}

func TestRecorderWithoutDeviceAudioSavesVideoOnly(t *testing.T) {
	t.Parallel()
	camera := &commandtest.PionCamera{Source: commandtest.SyntheticSource(6, 25), WithAudio: false}
	result, err := recordFromCamera(t, camera, RecorderParams{Duration: 2 * time.Second, Audio: true})
	if err != nil {
		t.Fatalf("a camera without audio must not fail the recording: %v", err)
	}
	defer result.Remove()
	if result.HasAudio() || result.TempPath == "" {
		t.Fatalf("result=%+v", result)
	}
}

func TestRecorderAudioIsNotOfferedUnlessRequested(t *testing.T) {
	t.Parallel()
	camera := &commandtest.PionCamera{Source: commandtest.SyntheticSource(6, 25), WithAudio: true}
	result, err := recordFromCamera(t, camera, RecorderParams{Duration: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer result.Remove()
	if result.HasAudio() {
		t.Fatal("snapshot-style recordings must not receive audio")
	}
}

func TestRecorderRejectsAnUnsupportedContainerBeforeCapturing(t *testing.T) {
	camera := &commandtest.PionCamera{Source: commandtest.SyntheticSource(6, 25)}
	start := time.Now()
	_, err := recordFromCamera(t, camera, RecorderParams{Duration: 30 * time.Second, CheckVideoCodec: func(codec string) error {
		return mediafile.CheckContainerSupportsVideo("clip.webm", codec)
	}})
	if err == nil || !strings.Contains(err.Error(), ".mp4") {
		t.Fatalf("err=%v, want a message naming .mp4", err)
	}
	if time.Since(start) > 20*time.Second {
		t.Fatal("the codec check waited for the whole capture")
	}
}
