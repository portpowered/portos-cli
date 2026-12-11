package avatar

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/portpowered/portos-cli/internal/timeline"
)

// recording builds a timeline.jsonl by hand: what each stream did and when, in ms.
type recording struct{ lines []map[string]any }

func (r *recording) mark(t float64, stream, event string, fields ...any) {
	line := map[string]any{"t": t, "s": stream, "e": event}
	for i := 0; i+1 < len(fields); i += 2 {
		line[fields[i].(string)] = fields[i+1]
	}
	r.lines = append(r.lines, line)
}

func (r *recording) audio(stream string, rate int) {
	r.mark(0, stream, "stream", "kind", "audio", "rate", rate)
}

// voice records stream as loud from from to to ms, in 20 ms chunks; rtp, when set, stamps each
// chunk with its media time.
func (r *recording) voice(stream string, from, to float64, rtp func(t float64) uint32) {
	for t := from + 20; t <= to; t += 20 {
		fields := []any{"dur", 20.0, "rms", 3000.0}
		if rtp != nil {
			fields = append(fields, "rtp", rtp(t))
		}
		r.mark(t, stream, timeline.LevelEvent, fields...)
	}
}

func (r *recording) write(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	var out strings.Builder
	for _, line := range r.lines {
		data, err := json.Marshal(line)
		if err != nil {
			t.Fatal(err)
		}
		out.Write(append(data, '\n'))
	}
	if err := os.WriteFile(filepath.Join(dir, timeline.EventsFile), []byte(out.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

const (
	anamDelay    = 800.0 // ms from the audio sent to Anam to the avatar's voice
	audioNetwork = 50.0  // ms from Anam's clock to arrival here
	videoNetwork = 60.0  // the picture arrives 10 ms after the sound it belongs with
)

// localAudioRun is a two-question --local-audio run in which every stage speaks in time.
func localAudioRun() *recording { return heldRun(0) }

// heldRun is localAudioRun with the headphones playing the voice hold ms after it arrives.
func heldRun(hold float64) *recording {
	r := &recording{}
	r.mark(0, "timeline", "start")
	for _, s := range []string{streamMic, streamReply, streamAnamInput, streamAnamAudio, streamSpeaker} {
		r.audio(s, 48000)
	}
	r.mark(0, streamAnamVideo, "stream", "kind", "video", "codec", "H264")
	// Anam's clocks: media time m ms is at NTP 1e6+m ms, RTP m×48 (audio) and m×90 (video).
	r.mark(0, streamAnamRTCP, "sr", "kind", "audio", "ntp", 1e6, "rtp", 0)
	r.mark(0, streamAnamRTCP, "sr", "kind", "video", "ntp", 1e6, "rtp", 0)
	audioStamp := func(t float64) uint32 { return uint32((t - audioNetwork) * 48) }
	for t := videoNetwork + 40; t < 24000; t += 40 {
		r.mark(t, streamAnamVideo, timeline.FrameEvent, "rtp", uint32((t-videoNetwork)*90))
	}
	for _, q := range []struct{ ask, reply, text float64 }{{1000, 4500, 6500}, {12000, 15000, 17000}} {
		r.voice(streamMic, q.ask, q.ask+2000, nil)
		r.voice(streamReply, q.reply, q.reply+2000, nil)
		r.voice(streamAnamInput, q.reply+10, q.reply+2010, nil)
		r.voice(streamAnamAudio, q.reply+10+anamDelay, q.reply+2010+anamDelay, audioStamp)
		r.voice(streamSpeaker, q.reply+10+anamDelay+hold, q.reply+2010+anamDelay+hold, nil)
		r.mark(q.text, streamLiveCall, gptliveDone, "role", "assistant", "text", "An answer.")
	}
	r.mark(24000, "timeline", "end")
	return r
}

func checksByName(t *testing.T, dir string) (map[string]timeline.Check, timeline.Report) {
	t.Helper()
	report, err := Report(dir)
	if err != nil {
		t.Fatal(err)
	}
	checks := map[string]timeline.Check{}
	for _, c := range report.Checks {
		checks[c.Name] = c
	}
	return checks, report
}

func TestReportPassesARunWhoseStagesKeepTime(t *testing.T) {
	checks, report := checksByName(t, localAudioRun().write(t))
	for _, name := range []string{
		"The voice input has speech",
		"Every GPT-Live reply reaches the avatar's voice",
		"Slowest turn, end of question to the avatar's voice",
		"GPT-Live's voice reaches Anam",
		"Anam speaks all it is sent",
		"Anam's delay (sent audio to avatar voice)",
		"Lip sync by Anam's clocks, as it arrives here",
		"Headphones trail the avatar's voice by",
		"Headphone audio dropped once the avatar spoke",
	} {
		if c, ok := checks[name]; !ok || !c.Pass {
			t.Errorf("%q = %+v, want a pass", name, c)
		}
	}
	if got := checks["Lip sync by Anam's clocks, as it arrives here"].Value; got != "+10 ms" {
		t.Errorf("clock lip sync %s, want +10 ms", got)
	}
	if got := checks["Anam's delay (sent audio to avatar voice)"].Value; !strings.HasPrefix(got, "800 ms") {
		t.Errorf("Anam's delay %s, want 800 ms", got)
	}
	if c := checks["Lip sync from the picture, as it arrives here"]; c.Pass || c.Value != "not measured" {
		t.Errorf("picture lip sync without a video file = %+v, want not measured", c)
	}
	rows := report.Tables[0].Rows
	// the first question ends at 3000 ms; the avatar speaks at 4500+10+800
	if len(rows) != 2 || rows[0][1] != "3.00" || rows[0][2] != "1500" || rows[0][4] != "2310" || rows[0][6] != "An answer." {
		t.Errorf("turns = %v", rows)
	}
	if len(report.Unmeasured) != 2 {
		t.Errorf("unmeasured = %v, want the headphones' and the TV's own delays", report.Unmeasured)
	}
}

func TestReportCountsAReplyTalkedOverAsInterruptedNotLost(t *testing.T) {
	r := localAudioRun()
	r.voice(streamReply, 30000, 31000, nil) // a third reply that never reaches Anam
	r.voice(streamMic, 28000, 29000, nil)
	r.mark(30500, streamGate, "interrupt", "source", "turn")
	r.mark(32000, "timeline", "end")
	checks, report := checksByName(t, r.write(t))
	if c := checks["Every GPT-Live reply reaches the avatar's voice"]; !c.Pass || c.Value != "2 of 3 replies (1 interrupted first)" {
		t.Errorf("replies check = %+v", c)
	}
	if row := report.Tables[0].Rows[2]; row[4] != "interrupted" {
		t.Errorf("third turn = %v, want its avatar voice interrupted", row)
	}
}

func TestReportFailsALostReplyAndALateDrop(t *testing.T) {
	r := localAudioRun()
	r.voice(streamMic, 28000, 29000, nil)
	r.voice(streamReply, 30000, 31000, nil) // never reaches Anam, and nobody interrupted it
	r.mark(20000, streamSpeaker, "drop", "why", "ffplay behind")
	r.mark(32000, "timeline", "end")
	checks, _ := checksByName(t, r.write(t))
	if c := checks["Every GPT-Live reply reaches the avatar's voice"]; c.Pass {
		t.Errorf("a lost reply should fail: %+v", c)
	}
	if c := checks["Headphone audio dropped once the avatar spoke"]; c.Pass || c.Value != "1 frames" {
		t.Errorf("a drop after the avatar spoke should fail: %+v", c)
	}
}

// tvReports adds the TV's playout reports: it draws each frame delay ms after it is sent.
func (r *recording) tvReports(delay float64) {
	for t := 2000.0; t < 24000; t += 250 {
		r.mark(t, streamPlayout, "report", "delay_ms", delay, "via", "playout timestamp")
	}
}

func TestReportChecksTheHeadphonesAgainstTheTVsPicture(t *testing.T) {
	// The TV draws a frame 180 ms after it is sent; the headphones take 30 ms, so the voice waits 150 ms.
	r := heldRun(150)
	r.mark(0, streamSpeaker, "start", "latency_ms", 30.0)
	r.tvReports(180)
	checks, report := checksByName(t, r.write(t))
	c, ok := checks["Headphones play with the TV's picture"]
	if !ok || !c.Pass || c.Value != "+0 ms" {
		t.Errorf("headphones against the TV = %+v, want a pass at +0 ms", c)
	}
	if _, ok := checks["Headphones trail the avatar's voice by"]; ok {
		t.Error("the TV's reports replace the plain headphone delay check")
	}
	if len(report.Unmeasured) != 2 || !strings.Contains(report.Unmeasured[1], "panel") {
		t.Errorf("unmeasured = %v, want the headphones' delay and the TV's display after drawing", report.Unmeasured)
	}

	// Without the hold the sound plays 300 ms before the TV draws the face.
	r = localAudioRun()
	r.tvReports(300)
	checks, _ = checksByName(t, r.write(t))
	if c := checks["Headphones play with the TV's picture"]; c.Pass || c.Value != "+300 ms" {
		t.Errorf("unheld headphones = %+v, want a failure at +300 ms", c)
	}
}
