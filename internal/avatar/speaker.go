package avatar

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"time"

	"github.com/pion/opus"
	"github.com/pion/webrtc/v4"
	"github.com/portpowered/portos-cli/internal/timeline"
	"go.uber.org/zap"
)

const (
	// speakerRate is the rate the avatar's voice is decoded at for this computer's speaker.
	speakerRate = 48000
	// maxSpeakerFrame is 120 ms at speakerRate, the longest frame Opus carries.
	maxSpeakerFrame = speakerRate * 120 / 1000
	// speakerQueue is how many decoded frames (about 20 ms each) may wait for ffplay: the
	// longest hold and some more. A slow ffplay loses frames instead of holding up the avatar's audio.
	speakerQueue = 160
	// speakerSlack is how far the audio handed to ffplay may run ahead of real time. ffplay plays
	// whatever it gets at normal speed, so audio that arrives in a burst (Anam's audio queues
	// while the TV connects) would otherwise stay that far behind the TV's picture for good.
	speakerSlack = 120 * time.Millisecond
	// maxSpeakerHold is the longest the voice waits for the TV's picture.
	maxSpeakerHold = 2 * time.Second
	// holdStep is the smallest change of the TV's delay the hold follows.
	holdStep = 15 * time.Millisecond
	// catchUp is how far behind its schedule the speaker may run before it skips quiet frames.
	// Anam's packets arrive in pairs now and then, which puts it a frame or two behind for a
	// moment; skipping then would only chop the quiet between words.
	catchUp = 60 * time.Millisecond
	// holdJump is a change big enough to follow at once, even mid-word.
	holdJump = 150 * time.Millisecond
)

// speakerFrame is decoded audio and when to hand it to ffplay.
type speakerFrame struct {
	pcm    []byte
	due    time.Time
	length time.Duration
	voiced bool
}

// speaker plays the avatar's voice on this computer's default sound output with ffplay, so the
// caller hears it in their headphones while the TV shows only the video.
type speaker struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	frames chan speakerFrame
	done   chan struct{}
	// hold delays the voice to the TV's picture.
	hold delayLine
	// record gets drops; played, what goes to ffplay when it goes.
	record *timeline.Recorder
	played *timeline.AudioStream
}

// startSpeaker starts ffplay. latency is how long the sound output takes to play what ffplay
// is given (ffplay's and the device's buffers, a wireless link); the hold is shorter by it.
func startSpeaker(ctx context.Context, record *timeline.Recorder, latency time.Duration, logger *zap.Logger) (*speaker, error) {
	cmd := exec.CommandContext(ctx, "ffplay", speakerArgs()...) //nolint:gosec // fixed arguments
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("start ffplay for the avatar's voice: %w", err)
	}
	s := &speaker{cmd: cmd, stdin: stdin, frames: make(chan speakerFrame, speakerQueue), done: make(chan struct{}), record: record, played: record.Audio("speaker", speakerRate)}
	s.hold = delayLine{latency: latency, record: record}
	record.Mark("speaker", "start", "latency_ms", ms(latency))
	go s.write(logger)
	return s, nil
}

// write feeds ffplay each frame when it is due, until the speaker closes. When the hold shrank,
// ffplay still has the longer hold queued, so quiet frames are skipped until it is back on
// schedule. After a failed write it stops; play then drops frames on the full queue.
func (s *speaker) write(logger *zap.Logger) {
	var ends time.Time // when ffplay will have played what it was given
	for {
		var frame speakerFrame
		select {
		case frame = <-s.frames:
		case <-s.done:
			return
		}
		if !s.wait(frame.due) {
			return
		}
		now := time.Now()
		if ends.Before(now) {
			ends = now
		}
		if !frame.voiced && ends.Sub(frame.due) > catchUp {
			s.record.Mark("speaker", "skip", "why", "catching up a shorter hold")
			continue
		}
		if _, err := s.stdin.Write(frame.pcm); err != nil {
			logger.Warn("play the avatar's voice", zap.Error(err))
			return
		}
		ends = ends.Add(frame.length)
		s.played.WriteS16LE(frame.pcm)
	}
}

// wait sleeps until due; false when the speaker closed first.
func (s *speaker) wait(due time.Time) bool {
	d := time.Until(due)
	if d <= 0 {
		return true
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-s.done:
		return false
	}
}

// speakerArgs reads raw 48 kHz mono PCM from stdin and plays it at once, with no window.
func speakerArgs() []string {
	return []string{
		"-nodisp", "-loglevel", "error", "-fflags", "nobuffer", "-flags", "low_delay",
		"-probesize", "32", "-analyzeduration", "0",
		"-f", "s16le", "-ar", strconv.Itoa(speakerRate), "-ch_layout", "mono", "-i", "pipe:0",
	}
}

// play decodes the avatar's audio track until it ends and queues it for the speaker; heard, when
// not nil, records it as it arrived.
func (s *speaker) play(track *webrtc.TrackRemote, count *counters, heard *timeline.AudioStream, logger *zap.Logger) {
	decoder, err := opus.NewDecoderWithOutput(speakerRate, 1)
	if err != nil {
		logger.Error("opus decoder", zap.Error(err))
		return
	}
	samples := make([]int16, maxSpeakerFrame)
	var pace pacer
	for {
		packet, _, err := track.ReadRTP()
		if err != nil {
			return
		}
		count.avatarAudio.Add(1)
		n, err := decoder.DecodeToInt16(packet.Payload, samples)
		if err != nil || n == 0 {
			continue
		}
		pcm := pcmBytes(samples[:n])
		heard.WriteS16LE(pcm, "rtp", packet.Timestamp)
		voiced := rms(pcm) >= voicedRMS
		if voiced {
			count.avatarVoiced.Add(1)
		}
		now, length := time.Now(), time.Duration(n)*time.Second/speakerRate
		if !pace.admit(now, length) {
			s.record.Mark("speaker", "drop", "why", "ahead of real time")
			continue
		}
		select {
		case s.frames <- speakerFrame{pcm: pcm, due: now.Add(s.hold.at(voiced)), length: length, voiced: voiced}:
		default:
			s.record.Mark("speaker", "drop", "why", "ffplay behind")
		}
	}
}

// pacer keeps the audio handed to the speaker within speakerSlack of real time: a frame that
// would put it further ahead is dropped.
type pacer struct {
	start  time.Time
	queued time.Duration
}

func (p *pacer) admit(now time.Time, frame time.Duration) bool {
	if p.start.IsZero() {
		p.start = now
	}
	// After a pause in the audio, the speaker has played everything it was given.
	elapsed := now.Sub(p.start)
	p.queued = max(p.queued, elapsed)
	if p.queued+frame > elapsed+speakerSlack {
		return false
	}
	p.queued += frame
	return true
}

// delayLine is how long the voice waits for the TV's picture: the TV's video delay less the
// sound output's latency. It follows a change of holdStep or more between words (on a quiet
// frame), or at once when the change is holdJump or more, so a word is never stretched.
type delayLine struct {
	tv      func() (time.Duration, bool) // nil: no TV delay known, no hold
	latency time.Duration
	current time.Duration
	record  *timeline.Recorder
}

func (d *delayLine) at(voiced bool) time.Duration {
	if d.tv == nil {
		return d.current
	}
	tv, ok := d.tv()
	if !ok {
		return d.current
	}
	want := min(max(tv-d.latency, 0), maxSpeakerHold)
	change := (want - d.current).Abs()
	if change >= holdStep && (!voiced || change >= holdJump) {
		d.current = want
		d.record.Mark("speaker", "hold", "hold_ms", ms(want), "tv_ms", ms(tv))
	}
	return d.current
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func pcmBytes(samples []int16) []byte {
	pcm := make([]byte, 0, len(samples)*2)
	for _, v := range samples {
		pcm = binary.LittleEndian.AppendUint16(pcm, uint16(v))
	}
	return pcm
}

func (s *speaker) close() {
	close(s.done)
	_ = s.stdin.Close()
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	_ = s.cmd.Wait()
}
