package avatar

import (
	"fmt"
	"math"
	"strings"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	"github.com/portpowered/portos-cli/internal/timeline"
)

// The streams a run records. Audio streams are 16-bit mono at the rate they are decoded at.
const (
	streamMic         = "mic"            // the voice sent to GPT-Live
	streamLiveEvents  = "gptlive.events" // the call's oai-events
	streamLiveCall    = "gptlive.call"   // the app server's events (transcripts)
	streamReply       = "gptlive.audio"  // GPT-Live's reply as it arrived
	streamGate        = "gate"           // the speech gate's sequences and interrupts
	streamAnamInput   = "anam.input"     // the audio sent to Anam
	streamAnamSignal  = "anam.signal"
	streamAnamAudio   = "anam.audio" // the avatar's voice as it arrived (forwarding only)
	streamAnamVideo   = "anam.video" // the avatar's video as it arrived (forwarding only)
	streamAnamRTCP    = "anam.rtcp"  // Anam's sender reports, which tie its audio and video clocks
	streamSpeaker     = "speaker"    // what went to ffplay, when (local audio only)
	streamTV          = "tv"
	streamPeers       = "peers"
	audioClock        = 48000.0
	videoClock        = 90000.0
	loudnessFloor     = 30.0   // RMS of 32768, about -61 dBFS
	voiceBridge       = 300.0  // ms of quiet a spoken phrase may hold
	voiceMinimum      = 100.0  // ms: shorter voiced bits are clicks
	settleMS          = 3000.0 // ms of the avatar's media before clocks are compared
	syncAudioLeads    = 45.0   // ms: ITU-R BT.1359 detectability, sound before picture
	syncAudioLags     = 125.0  // ms: sound after picture
	acceptAudioLeads  = 90.0   // ms: ITU-R BT.1359 acceptability, sound before picture
	acceptAudioLags   = 185.0  // ms: sound after picture
	turnLimitMS       = 3000.0 // ms from the end of a question to the avatar's voice
	replyWindowMS     = 8000.0 // ms after a question in which its reply must start
	maxAnamDelayMS    = 1500.0
	speakerLateLimit  = 200.0 // ms the headphones may trail the avatar's voice
	mouthCorrelation  = 0.3   // below this the picture's lag is not trusted
	passThroughRatio  = 0.9
	avatarSpeaksRatio = 0.8
)

// recordSenderReports records the RTCP sender reports of one of Anam's tracks: each ties an RTP
// timestamp to Anam's wall clock, so the report can compare the audio's and the video's timing.
func recordSenderReports(receiver *webrtc.RTPReceiver, kind string, record *timeline.Recorder) {
	for {
		packets, _, err := receiver.ReadRTCP()
		if err != nil {
			return
		}
		for _, packet := range packets {
			if sr, ok := packet.(*rtcp.SenderReport); ok {
				seconds := float64(sr.NTPTime>>32) + float64(sr.NTPTime&0xFFFFFFFF)/(1<<32)
				record.Mark(streamAnamRTCP, "sr", "kind", kind, "ntp", seconds*1000, "rtp", sr.RTPTime)
			}
		}
	}
}

// Report reads a run's recording and checks its timing.
func Report(dir string) (timeline.Report, error) {
	rec, err := timeline.Load(dir)
	if err != nil {
		return timeline.Report{}, err
	}
	a := newAnalysis(rec)
	report := timeline.Report{Title: "TV avatar timing", End: rec.End}
	report.Checks = a.checks()
	turns, zooms := a.turns()
	report.Tables = append(report.Tables, turns)
	report.Zooms = zooms
	report.Lanes = a.lanes()
	report.Summary = a.summary()
	report.Unmeasured = a.unmeasured()
	return report, nil
}

// analysis is a recording with each audio stream's envelope and voiced spans worked out.
type analysis struct {
	rec    *timeline.Recording
	env    map[string][]float64
	voiced map[string][]timeline.Span
	mouth  *timeline.Mouth
	notes  []string
}

func newAnalysis(rec *timeline.Recording) *analysis {
	a := &analysis{rec: rec, env: map[string][]float64{}, voiced: map[string][]timeline.Span{}}
	for _, stream := range rec.Streams {
		if rec.Kinds[stream] == "audio" {
			a.env[stream] = rec.Envelope(stream)
			a.voiced[stream] = timeline.Voiced(a.env[stream], voicedRMS, voiceBridge, voiceMinimum)
		}
	}
	if rec.Kinds[streamAnamVideo] == "video" && a.env[streamAnamAudio] != nil {
		picture, err := rec.Picture(streamAnamVideo)
		switch {
		case err != nil:
			a.notes = append(a.notes, "the avatar's video could not be decoded: "+err.Error())
		case picture.Frames != picture.FrameEvents:
			a.notes = append(a.notes, fmt.Sprintf("the video file has %d frames but %d frames arrived", picture.Frames, picture.FrameEvents))
			fallthrough
		default:
			mouth := picture.FindMouth(a.env[streamAnamAudio], loudnessFloor, 500)
			a.mouth = &mouth
		}
	}
	return a
}

// unmeasured names the delays after the last point this recording sees.
func (a *analysis) unmeasured() []string {
	var out []string
	switch {
	case a.has(streamSpeaker):
		out = append(out, "the headphones' own output delay (ffplay's and the device's buffers, a wireless link): "+
			"the headphones checks measure the audio handed to ffplay")
	case !a.has(streamAnamVideo):
		out = append(out, "everything after Anam: the TV receives the avatar's media directly")
	}
	switch {
	case a.has(streamAnamVideo) && len(a.tvDelays()) > 0:
		out = append(out, "the TV's display after a frame is drawn (its picture processing): the TV reports when it draws a frame, not when the panel shows it")
	case a.has(streamAnamVideo):
		out = append(out, "the TV's own video delay (jitter buffer, decoding, display): the TV app reported no playout times (before 0.13.0), "+
			"so the lip sync seen on the TV is the picture's lag here plus that delay, less the headphones' delay")
	}
	return out
}

func (a *analysis) has(stream string) bool { _, ok := a.rec.Kinds[stream]; return ok }

func (a *analysis) summary() []string {
	out := []string{fmt.Sprintf("%.1f s recorded", a.rec.End/1000)}
	if a.has(streamSpeaker) {
		out = append(out, "local audio: the avatar's voice plays on this computer, the TV shows the video")
	} else if !a.has(streamAnamVideo) {
		out = append(out, "direct: the TV is Anam's peer, so the avatar's media is not recorded here")
	}
	return append(out, a.notes...)
}

func (a *analysis) checks() []timeline.Check {
	var checks []timeline.Check
	speech := join(a.voiced[streamMic], replyGap)
	checks = append(checks, timeline.Check{Name: "The voice input has speech", Pass: len(speech) > 0,
		Value: fmt.Sprintf("%d utterances", len(speech)), Limit: "at least 1",
		Detail: fmt.Sprintf("voiced spans less than %.0f ms apart count as one", replyGap)})
	checks = append(checks, a.turnChecks()...)
	checks = append(checks, a.ratio("GPT-Live's voice reaches Anam", streamReply, streamAnamInput, passThroughRatio,
		"voiced audio sent to Anam over voiced audio from GPT-Live"))
	if a.has(streamAnamAudio) {
		checks = append(checks, a.ratio("Anam speaks all it is sent", streamAnamInput, streamAnamAudio, avatarSpeaksRatio,
			"the avatar's voiced audio over the voiced audio sent to Anam"))
		checks = append(checks, a.delay("Anam's delay (sent audio to avatar voice)", streamAnamInput, streamAnamAudio, 0, maxAnamDelayMS))
		checks = append(checks, a.clockSync(), a.pictureSync())
	}
	if a.has(streamSpeaker) {
		if len(a.tvDelays()) > 0 {
			checks = append(checks, a.headphonesMatchTV())
		} else {
			checks = append(checks, a.delay("Headphones trail the avatar's voice by", streamAnamAudio, streamSpeaker, 0, speakerLateLimit))
		}
		checks = append(checks, a.drops())
	}
	return checks
}

// ratio compares the voiced time of two audio streams.
func (a *analysis) ratio(name, from, to string, limit float64, detail string) timeline.Check {
	in, out := timeline.Total(a.voiced[from]), timeline.Total(a.voiced[to])
	r := 0.0
	if in > 0 {
		r = out / in
	}
	return timeline.Check{Name: name, Pass: in > 0 && r >= limit, Value: fmt.Sprintf("%.0f%% (%.1f s of %.1f s)", r*100, out/1000, in/1000),
		Limit: fmt.Sprintf("at least %.0f%%", limit*100), Detail: detail}
}

// delay is how far to follows from by their loudness, which must lie in [lo, hi] ms.
func (a *analysis) delay(name, from, to string, lo, hi float64) timeline.Check {
	lag, corr := timeline.Lag(a.env[from], a.env[to], loudnessFloor, 3000)
	return timeline.Check{Name: name, Pass: corr >= 0.5 && lag >= lo && lag <= hi,
		Value: fmt.Sprintf("%.0f ms (match %.2f)", lag, corr), Limit: fmt.Sprintf("%.0f to %.0f ms, match at least 0.5", lo, hi),
		Detail: "the peak of the two loudness curves' cross-correlation"}
}

func (a *analysis) drops() timeline.Check {
	start := math.Inf(1)
	if spans := a.voiced[streamAnamAudio]; len(spans) > 0 {
		start = spans[0].From
	}
	late := 0
	for _, e := range a.rec.Marks(streamSpeaker, "drop") {
		if e.T > start {
			late++
		}
	}
	return timeline.Check{Name: "Headphone audio dropped once the avatar spoke", Pass: late == 0, Value: fmt.Sprintf("%d frames", late),
		Limit: "0", Detail: "frames dropped before the avatar first spoke only shorten the startup backlog"}
}

// tvDelays are the TV's reported video delays (ms from this computer sending a frame to the TV
// drawing it).
func (a *analysis) tvDelays() []float64 {
	var out []float64
	for _, e := range a.rec.Marks(streamPlayout, "report") {
		if d, ok := e.Num("delay_ms"); ok {
			out = append(out, d)
		}
	}
	return out
}

// headphonesMatchTV compares when the headphones play the avatar's voice with when the TV draws
// the picture that came with it: the TV's delay less the headphones' lag and latency.
func (a *analysis) headphonesMatchTV() timeline.Check {
	const name = "Headphones play with the TV's picture"
	delays := a.tvDelays()
	lag, corr := timeline.Lag(a.env[streamAnamAudio], a.env[streamSpeaker], loudnessFloor, 3000)
	latency := 0.0
	if starts := a.rec.Marks(streamSpeaker, "start"); len(starts) > 0 {
		latency, _ = starts[0].Num("latency_ms")
	}
	tv := timeline.Median(delays)
	detail := fmt.Sprintf("the TV draws a frame %.0f ms after it is sent (median of %d reports); the headphones play the voice %.0f ms after it arrives "+
		"(match %.2f) plus %.0f ms of output latency; positive: the sound plays first", tv, len(delays), lag, corr, latency)
	return syncCheck(name, tv-lag-latency, corr >= 0.5, detail)
}

// syncCheck judges an offset (ms the picture trails the sound) by ITU-R BT.1359.
func syncCheck(name string, offset float64, ok bool, detail string) timeline.Check {
	return syncWithin(name, offset, ok, syncAudioLeads, syncAudioLags, detail)
}

// syncWithin passes when the picture follows the sound by at most leads ms and leads it by at
// most lags ms.
func syncWithin(name string, offset float64, ok bool, leads, lags float64, detail string) timeline.Check {
	value := "not measured"
	if ok {
		value = fmt.Sprintf("%+.0f ms", offset)
	}
	return timeline.Check{Name: name, Pass: ok && offset <= leads && offset >= -lags, Value: value,
		Limit: fmt.Sprintf("sound at most %.0f ms before the picture or %.0f ms after", leads, lags), Detail: detail}
}

// clockSync compares when Anam's audio and video arrived with when Anam's clocks say they belong
// (RTP timestamps tied to its wall clock by sender reports).
func (a *analysis) clockSync() timeline.Check {
	audio := a.arrivalOffsets(streamAnamAudio, timeline.LevelEvent, "audio", audioClock)
	video := a.arrivalOffsets(streamAnamVideo, timeline.FrameEvent, "video", videoClock)
	if len(audio) == 0 || len(video) == 0 {
		return syncCheck("Lip sync by Anam's clocks, as it arrives here", 0, false, "no sender reports for both tracks")
	}
	skew := timeline.Median(video) - timeline.Median(audio)
	return syncCheck("Lip sync by Anam's clocks, as it arrives here", skew, true,
		"positive: the picture arrives later than the sound it belongs with, so sound played on arrival leads")
}

// arrivalOffsets is, for each event of stream after the media settled, when it arrived minus when
// Anam's clock says it was made (ms, with an unknown constant between the two clocks).
func (a *analysis) arrivalOffsets(stream, event, kind string, clock float64) []float64 {
	var reports []timeline.Event
	for _, sr := range a.rec.Marks(streamAnamRTCP, "sr") {
		if sr.Str("kind") == kind {
			reports = append(reports, sr)
		}
	}
	events := a.rec.Marks(stream, event)
	if len(reports) == 0 || len(events) == 0 {
		return nil
	}
	settled := events[0].T + settleMS
	var out []float64
	at := 0
	for _, e := range events {
		for at+1 < len(reports) && reports[at+1].T <= e.T {
			at++
		}
		ts, ok := e.Num("rtp")
		if !ok || e.T < settled {
			continue
		}
		ntp, _ := reports[at].Num("ntp")
		base, _ := reports[at].Num("rtp")
		media := ntp + float64(int32(uint32(ts)-uint32(base)))/clock*1000 //nolint:gosec // RTP wraps
		out = append(out, e.T-media)
	}
	return out
}

func (a *analysis) pictureSync() timeline.Check {
	name := "Lip sync from the picture, as it arrives here"
	if a.mouth == nil {
		return syncCheck(name, 0, false, "no decoded video")
	}
	detail := fmt.Sprintf("Anam's own lip sync: how far the movement of the %d cells (of %d) that best follow the voice trails it; "+
		"match %.2f. Judged by ITU-R BT.1359's acceptability limits, since Anam renders it and it varies by session",
		len(a.mouth.Cells), timeline.Grid*timeline.Grid, a.mouth.Corr)
	if a.mouth.LagMS > syncAudioLeads || a.mouth.LagMS < -syncAudioLags {
		detail += fmt.Sprintf("; past the detectability limits (%.0f ms before, %.0f ms after), so some viewers notice", syncAudioLeads, syncAudioLags)
	}
	return syncWithin(name, a.mouth.LagMS, a.mouth.Corr >= mouthCorrelation, acceptAudioLeads, acceptAudioLags, detail)
}

// first is the first span starting within window ms after t.
func first(spans []timeline.Span, t, window float64) *timeline.Span {
	for i := range spans {
		if spans[i].From >= t && spans[i].From <= t+window {
			return &spans[i]
		}
	}
	return nil
}

// replyGap joins reply spans closer than this into one reply (ms): a pause between sentences.
const replyGap = 1000.0

// turn is one reply and the question it answers.
type turn struct {
	question timeline.Span // the voice input's last voiced span before the reply
	reply    timeline.Span
	// starts is when each stage first spoke after the question ended (NaN for never).
	starts map[string]float64
	end    float64
	// interrupted: the caller barged in before the reply reached every stage.
	interrupted bool
}

// turnStages are the stages a reply passes through, in order.
var turnStages = []string{streamReply, streamAnamInput, streamAnamAudio, streamSpeaker}

// findTurns anchors a turn on every GPT-Live reply.
func (a *analysis) findTurns() []turn {
	var turns []turn
	replies := join(a.voiced[streamReply], replyGap)
	interrupts := a.rec.Marks(streamGate, "interrupt")
	for r, reply := range replies {
		// A stage's voice belongs to this reply until the next reply starts.
		until := math.Inf(1)
		if r+1 < len(replies) {
			until = replies[r+1].From
		}
		var question *timeline.Span
		for i, q := range a.voiced[streamMic] {
			if q.To <= reply.From {
				question = &a.voiced[streamMic][i]
			}
		}
		if question == nil {
			continue
		}
		t := turn{question: *question, reply: reply, starts: map[string]float64{}, end: reply.To}
		for _, stage := range turnStages {
			t.starts[stage] = math.NaN()
			if span := first(a.voiced[stage], question.To, replyWindowMS); span != nil && span.From < until {
				t.starts[stage] = span.From
				t.end = math.Max(t.end, span.To)
			}
		}
		for _, i := range interrupts {
			if i.T >= reply.From && i.T < math.Min(until, t.end) {
				t.interrupted = true
			}
		}
		turns = append(turns, t)
	}
	return turns
}

// join merges spans less than gap ms apart.
func join(spans []timeline.Span, gap float64) []timeline.Span {
	var out []timeline.Span
	for _, s := range spans {
		if n := len(out); n > 0 && s.From-out[n-1].To < gap {
			out[n-1].To = s.To
			continue
		}
		out = append(out, s)
	}
	return out
}

// voiceStage is the last stage this recording has: the avatar's voice when forwarding, else the
// audio sent to Anam.
func (a *analysis) voiceStage() string {
	if a.has(streamAnamAudio) {
		return streamAnamAudio
	}
	return streamAnamInput
}

// turns tabulates each reply: how long after its question ended each stage started speaking.
func (a *analysis) turns() (timeline.Table, []timeline.Zoom) {
	table := timeline.Table{Title: "Turns (ms after the question ended)",
		Head: []string{"Turn", "Question ends (s)", "GPT-Live voice", "Sent to Anam", "Avatar voice", "Headphones", "Reply"}}
	var zooms []timeline.Zoom
	replies := a.rec.Marks(streamLiveCall, gptliveDone)
	for i, t := range a.findTurns() {
		row := []string{fmt.Sprint(i + 1), fmt.Sprintf("%.2f", t.question.To/1000)}
		for _, stage := range turnStages {
			switch start := t.starts[stage]; {
			case !a.has(stage):
				row = append(row, "not recorded")
			case math.IsNaN(start) && t.interrupted:
				row = append(row, "interrupted")
			case math.IsNaN(start):
				row = append(row, "none")
			default:
				row = append(row, fmt.Sprintf("%.0f", start-t.question.To))
			}
		}
		row = append(row, replyText(replies, t.reply.From, t.end+2000))
		table.Rows = append(table.Rows, row)
		zooms = append(zooms, timeline.Zoom{Label: fmt.Sprintf("Turn %d", i+1), From: t.question.From - 500, To: t.end + 500})
	}
	return table, zooms
}

// turnChecks: every reply reaches the last recorded stage, soon enough after its question.
func (a *analysis) turnChecks() []timeline.Check {
	turns := a.findTurns()
	stage := a.voiceStage()
	reached, interrupted, worst := 0, 0, 0.0
	for _, t := range turns {
		switch start := t.starts[stage]; {
		case !math.IsNaN(start):
			reached++
			worst = math.Max(worst, start-t.question.To)
		case t.interrupted:
			interrupted++
		}
	}
	name := map[string]string{streamAnamAudio: "the avatar's voice", streamAnamInput: "Anam"}[stage]
	return []timeline.Check{
		{Name: "Every GPT-Live reply reaches " + name, Pass: reached > 0 && reached+interrupted == len(turns),
			Value: fmt.Sprintf("%d of %d replies (%d interrupted first)", reached, len(turns), interrupted), Limit: "all not interrupted, at least 1",
			Detail: "a reply the caller talks over before it reaches the avatar is interrupted, not lost"},
		{Name: "Slowest turn, end of question to " + name, Pass: reached > 0 && worst <= turnLimitMS,
			Value: fmt.Sprintf("%.0f ms", worst), Limit: fmt.Sprintf("at most %.0f ms", turnLimitMS),
			Detail: "includes GPT-Live deciding the question has ended"},
	}
}

const gptliveDone = "transcript-done"

func replyText(replies []timeline.Event, from, to float64) string {
	for _, r := range replies {
		if r.T >= from && r.T <= to && r.Str("role") == "assistant" {
			return r.Str("text")
		}
	}
	return ""
}

// lanes draws the known streams in pipeline order, then any other stream the recording has.
func (a *analysis) lanes() []timeline.Lane {
	order := []string{streamMic, streamLiveEvents, streamReply, streamLiveCall, streamGate, streamAnamInput, streamAnamSignal,
		streamAnamAudio, streamAnamVideo, streamSpeaker, streamTV, streamPeers}
	seen := map[string]bool{"timeline": true, streamAnamRTCP: true}
	var lanes []timeline.Lane
	add := func(stream string) {
		if seen[stream] || !a.has(stream) {
			return
		}
		seen[stream] = true
		lanes = append(lanes, a.lane(stream))
	}
	for _, s := range order {
		add(s)
	}
	for _, s := range a.rec.Streams {
		add(s)
	}
	return lanes
}

func (a *analysis) lane(stream string) timeline.Lane {
	switch a.rec.Kinds[stream] {
	case "audio":
		return a.rec.AudioLane(stream, loudnessFloor, a.voiced[stream])
	case "video":
		var activity []float64
		if a.mouth != nil {
			activity = a.mouth.Activity
		}
		return a.rec.VideoLane(stream, activity)
	}
	return a.rec.MarkLane(stream, markLabel)
}

func markLabel(e timeline.Event) string {
	switch {
	case e.Stream == streamLiveCall && e.Name == gptliveDone:
		return e.Str("role") + ": " + strings.TrimSpace(e.Str("text"))
	case e.Str("role") != "":
		return e.Name + " (" + e.Str("role") + ")"
	case e.Str("why") != "":
		return e.Name + ": " + e.Str("why")
	}
	return e.Name
}
