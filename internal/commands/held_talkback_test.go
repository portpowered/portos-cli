package commands

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// oggClip encodes seconds of a tone as Ogg/Opus with ffmpeg's default paging (many packets a page).
func oggClip(t *testing.T, seconds float64) []byte {
	t.Helper()
	needFFmpeg(t)
	path := filepath.Join(t.TempDir(), "clip.ogg")
	args := []string{"-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i",
		"sine=frequency=440:sample_rate=48000:d=" + strconv.FormatFloat(seconds, 'f', -1, 64), "-ac", "2", "-c:a", "libopus", path}
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestParseOggOpusReadsEveryPacket(t *testing.T) {
	packets, length, err := parseOggOpus(oggClip(t, 1))
	if err != nil {
		t.Fatal(err)
	}
	// libopus pads the start with its pre-skip, so the clip runs a frame or so past a second.
	if length < time.Second || length > 1100*time.Millisecond {
		t.Fatalf("length = %s, want about a second", length)
	}
	if len(packets) < 50 {
		t.Fatalf("read %d packets, want one per 20 ms frame", len(packets))
	}
}

func TestParseOggOpusRefusesWhatItCannotPlay(t *testing.T) {
	cases := map[string][]byte{
		"not ogg":   []byte("RIFF....WAVEfmt "),
		"empty":     nil,
		"cut short": oggClip(t, 1)[:200],
	}
	for name, data := range cases {
		if _, _, err := parseOggOpus(data); !errors.Is(err, ErrClipInvalid) {
			t.Errorf("%s: err = %v, want ErrClipInvalid", name, err)
		}
	}
	if _, _, err := parseOggOpus(oggClip(t, 61)); !errors.Is(err, ErrClipInvalid) {
		t.Errorf("a 61 s clip: err = %v, want ErrClipInvalid", err)
	}
}

func TestHeldCameraPlaysAClipOnTheTalkbackTrack(t *testing.T) {
	held, camera := holdTestCamera(t, 6)
	clip := oggClip(t, 1)
	length, err := held.Play(t.Context(), clip)
	if err != nil {
		t.Fatalf("Play: %v", err)
	}
	if length < time.Second {
		t.Fatalf("Play reported %s, want the clip's length", length)
	}
	if _, err := held.Play(t.Context(), clip); !errors.Is(err, ErrTalkbackBusy) {
		t.Fatalf("a second clip while one plays: err = %v, want ErrTalkbackBusy", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for camera.heard.Load() < 40 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if got := camera.heard.Load(); got < 40 {
		t.Fatalf("the camera heard %d talkback packets, want the clip", got)
	}
	// Once the clip has played out, the track takes the next one.
	time.Sleep(length + talkbackDrain)
	if _, err := held.Play(t.Context(), clip); err != nil {
		t.Fatalf("Play after the first clip ended: %v", err)
	}
}

// Every clip starts after talkbackLeadIn of silence, and Play answers when the clip itself starts:
// a Ring whose talkback sat idle lost the start of the next clip, where the wake word was.
func TestHeldCameraLeadsEveryClipWithSilence(t *testing.T) {
	held, camera := holdTestCamera(t, 8)
	started := time.Now()
	if _, err := held.Play(t.Context(), oggClip(t, 0.4)); err != nil {
		t.Fatalf("Play: %v", err)
	}
	answered := time.Now()
	if waited := answered.Sub(started); waited < talkbackLeadIn-100*time.Millisecond {
		t.Fatalf("Play answered after %s, want after the %s lead-in", waited, talkbackLeadIn)
	}
	time.Sleep(time.Second)
	lead := 0
	for _, at := range camera.talkbackArrivals() {
		if at.Before(answered) {
			lead++
		}
	}
	want := int(talkbackLeadIn / talkbackSilenceFrame)
	if lead < want-5 || lead > want+1 {
		t.Fatalf("the camera heard %d packets before the clip started, want the %d lead-in frames", lead, want)
	}
}

// A later clip's RTP clock runs on by the time the track sat idle, so the camera plays it in time
// instead of as late audio: the Ring played the first clip of a hold and dropped every later one.
func TestHeldCameraStampsALaterClipPastTheIdleTime(t *testing.T) {
	held, camera := holdTestCamera(t, 8)
	clip := oggClip(t, 0.4)
	length, err := held.Play(t.Context(), clip)
	if err != nil {
		t.Fatalf("first clip: %v", err)
	}
	const idle = 1500 * time.Millisecond
	time.Sleep(length + talkbackDrain + idle)
	firstClip := len(camera.talkbackHeaders())
	if firstClip < 15 {
		t.Fatalf("the camera heard %d packets of the first clip", firstClip)
	}
	if _, err := held.Play(t.Context(), clip); err != nil {
		t.Fatalf("second clip: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(camera.talkbackHeaders()) <= firstClip && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	headers := camera.talkbackHeaders()
	if len(headers) <= firstClip {
		t.Fatal("the camera heard nothing of the second clip")
	}
	last, next := headers[firstClip-1], headers[firstClip]
	if next.SequenceNumber != last.SequenceNumber+1 {
		t.Fatalf("sequence ran %d -> %d, want no gap (no packet was lost)", last.SequenceNumber, next.SequenceNumber)
	}
	// The gap covers the last packet, the drain and the idle time: at least drain+idle at 48 kHz.
	skipped := time.Duration(next.Timestamp-last.Timestamp) * time.Second / talkbackClockRate
	if skipped < talkbackDrain+idle || skipped > talkbackDrain+idle+time.Second {
		t.Fatalf("the RTP clock moved %s between clips, want about %s", skipped, talkbackDrain+idle)
	}
}

func TestHeldCameraSnapshotWaitsForThePlayingClip(t *testing.T) {
	held, camera := holdTestCamera(t, 8)
	clip := oggClip(t, 2)
	started := time.Now()
	length, err := held.Play(t.Context(), clip)
	if err != nil {
		t.Fatalf("play: %v", err)
	}
	time.Sleep(500 * time.Millisecond)
	jpeg, at, err := held.Latest(t.Context(), time.Second)
	returned := time.Now()
	if err != nil || !isJPEG(jpeg) {
		t.Fatalf("snapshot while playing: %v (%d bytes)", err, len(jpeg))
	}
	// The clip's audio stops after its length and the drain; the snapshot comes after that.
	if stopped := started.Add(length + talkbackDrain); returned.Before(stopped) || at.Before(started.Add(length)) {
		t.Fatalf("the snapshot returned %s after play with a frame from %s, want both after the clip's %s",
			returned.Sub(started), at.Sub(started), length+talkbackDrain)
	}
	headers := camera.talkbackHeaders()
	if want := int(length / (20 * time.Millisecond)); len(headers) < want-2 {
		t.Fatalf("the camera heard %d packets of a %s clip, want about %d", len(headers), length, want)
	}
	for i := 1; i < len(headers); i++ {
		if headers[i].SequenceNumber != headers[i-1].SequenceNumber+1 {
			t.Fatalf("sequence ran %d -> %d at packet %d", headers[i-1].SequenceNumber, headers[i].SequenceNumber, i)
		}
	}
}

func TestHeldCameraSnapshotWithNoClipDoesNotWait(t *testing.T) {
	held, _ := holdTestCamera(t, 8)
	asked := time.Now()
	if jpeg, _, err := held.Latest(t.Context(), time.Second); err != nil || !isJPEG(jpeg) {
		t.Fatalf("snapshot: %v (%d bytes)", err, len(jpeg))
	}
	// With no clip playing there is nothing to wait for: only the decode takes time.
	if took := time.Since(asked); took > 3*time.Second {
		t.Fatalf("a snapshot with nothing playing took %s", took)
	}
}
