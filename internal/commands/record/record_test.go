package record

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/portpowered/portos-cli/internal/commands/capture"
	"github.com/portpowered/portos-cli/internal/commands/commandtest"
	"github.com/portpowered/portos-cli/internal/commands/mediafile"
	"github.com/portpowered/portos-cli/internal/logging"
)

type probed struct {
	Streams []struct {
		CodecType string `json:"codec_type"`
		CodecName string `json:"codec_name"`
		StartTime string `json:"start_time"`
		Duration  string `json:"duration"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

func ffprobeFile(t *testing.T, path string) probed {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-print_format", "json", "-show_streams", "-show_format", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	var p probed
	if err := json.Unmarshal(out, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func seconds(t *testing.T, value string) float64 {
	t.Helper()
	f, err := strconv.ParseFloat(value, 64)
	if err != nil {
		t.Fatalf("parse %q: %v", value, err)
	}
	return f
}

// captureClip records from the in-process camera, as the record command does before it muxes.
func captureClip(t *testing.T, camera *commandtest.PionCamera, params capture.RecorderParams) (*capture.RecorderResult, error) {
	t.Helper()
	camera.T = t
	recorder := capture.NewRecorder(commandtest.CameraClient{Camera: camera}, logging.NewLoggerRef())
	recorder.ICEServers = nil
	params.EndpointID, params.SessionID, params.SessionDomain = "camera", "test", "cli"
	return recorder.Run(t.Context(), params)
}

func TestRecordedClipPlaysAtRealSpeedWithBothStreams(t *testing.T) {
	t.Parallel()
	commandtest.NeedFFmpeg(t)
	want := 3
	if v, err := strconv.Atoi(os.Getenv("PORTOS_RECORD_TEST_SECONDS")); err == nil && v > 0 {
		want = v // set to 30 to prove a full-length clip by hand
	}
	for _, tc := range []struct {
		name, ext, audio string
		dropEvery        int
	}{{"mp4", "mp4", "aac", 0}, {"mkv", "mkv", "opus", 0}, {"mp4 with every 5th frame dropped", "mp4", "aac", 5}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			camera := &commandtest.PionCamera{Source: commandtest.FFmpegSource(t, want+2, 25), WithAudio: true, AudioDelay: 200 * time.Millisecond, DropEvery: tc.dropEvery}
			result, err := captureClip(t, camera, capture.RecorderParams{Duration: time.Duration(want) * time.Second, Audio: true})
			if err != nil {
				t.Fatal(err)
			}
			defer result.Remove()
			t.Logf("recorder: fps=%v span=%v video-start-to-audio=%v", result.FrameRate, result.VideoSpan, result.AudioStart.Sub(result.VideoStart))
			out := filepath.Join(t.TempDir(), "clip."+tc.ext)
			command := &RecordCommand{logger: logging.NewLoggerRef()}
			res, err := command.mux(t.Context(), result, out, time.Duration(want)*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if !res.HasAudio || res.VideoCodec != mediafile.VideoCodecH264 || res.AudioCodec != tc.audio {
				t.Fatalf("result=%+v", res)
			}
			info := ffprobeFile(t, out)
			var videoDur, audioDur float64
			names := map[string]string{}
			for _, s := range info.Streams {
				names[s.CodecType] = s.CodecName
				if s.Duration == "" { // Matroska keeps durations in tags, not in the stream
					continue
				}
				if s.CodecType == "video" {
					videoDur = seconds(t, s.Duration)
				} else {
					audioDur = seconds(t, s.Duration)
				}
			}
			if names["video"] != "h264" || names["audio"] != tc.audio {
				t.Fatalf("streams %v, want h264 + %s", names, tc.audio)
			}
			total := seconds(t, info.Format.Duration)
			t.Logf("%s: total %.2f s, video %.2f s, audio %.2f s; ffprobe streams %+v", tc.ext, total, videoDur, audioDur, info.Streams)
			if total < float64(want)-1 || total > float64(want)+1 {
				t.Errorf("duration %.2f s, want %d s +/- 1", total, want)
			}
			if videoDur == 0 || audioDur == 0 {
				return
			}
			if videoDur < float64(want)-0.7 || videoDur > float64(want)+0.7 {
				t.Errorf("video plays %.2f s for a %d s capture", videoDur, want)
			}
			if diff := videoDur - audioDur; diff > 0.5 || diff < -0.5 {
				t.Errorf("video %.2f s and audio %.2f s differ by %.2f s", videoDur, audioDur, diff)
			}
		})
	}
}

func TestRecordFailsBeforeCapturingWhenFFmpegIsMissing(t *testing.T) {
	t.Setenv("PATH", "")
	command := &RecordCommand{} // no recorder or config: reaching either would panic
	err := command.Run(t.Context(), RecordParams{EndpointID: "ep", OutputPath: "x.mp4", Duration: 30 * time.Second})
	if !errors.Is(err, errFFmpegMissing) {
		t.Fatalf("err=%v", err)
	}
}

func TestSnapshotNeverRequestsAudio(t *testing.T) {
	params := snapshotRecorderParams("ep", "cli", "s", false)
	if params.Audio || params.EndpointID != "ep" || params.Duration != snapshotRecordDur {
		t.Fatalf("params=%+v", params)
	}
}
