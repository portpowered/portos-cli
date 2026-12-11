package avatar

import (
	"encoding/binary"
	"math"
	"sync"
	"time"

	"github.com/pion/opus"
	"github.com/pion/webrtc/v4"
	"github.com/portpowered/portos-cli/internal/anam"
	"github.com/portpowered/portos-cli/internal/timeline"
	"go.uber.org/zap"
)

const (
	// chunkSamples is 40 ms at Anam's 24 kHz: the size of each agentaudioinput chunk.
	chunkSamples = anam.AudioSampleRate / 25
	// preRollChunks of quiet audio go before the first voiced chunk, so a reply's first syllable
	// is not cut.
	preRollChunks = 3
	// voicedRMS is the level (of 32768) above which a chunk counts as speech: about -46 dBFS.
	voicedRMS = 160
	// endSilence ends the avatar's sequence after this much quiet; afterReplySilence once the
	// assistant's transcript is done.
	endSilence        = 1500 * time.Millisecond
	afterReplySilence = 400 * time.Millisecond
	gateTick          = 100 * time.Millisecond
	// maxOpusFrame is 120 ms at 24 kHz, the longest frame Opus carries.
	maxOpusFrame = anam.AudioSampleRate * 120 / 1000
)

// speech turns GPT-Live's reply audio into the avatar's spoken sequences: decoded to 24 kHz mono
// PCM, sent to Anam while the reply is voiced, and ended after quiet, so the avatar idles between
// replies (Anam waits for 480 ms of a new sequence before it animates).
type speech struct {
	sink   audioSink
	ready  <-chan struct{}
	count  *counters
	logger *zap.Logger
	// record gets the gate's sequences; reply and sent, the audio GPT-Live sent and Anam got.
	record      *timeline.Recorder
	reply, sent *timeline.AudioStream

	mu          sync.Mutex
	pending     []byte
	preRoll     [][]byte
	speaking    bool
	lastVoiced  time.Time
	replyEnded  bool
	stopped     chan struct{}
	stopOnce    sync.Once
	sendFailure bool
}

// audioSink is where a reply's spoken sequences go: Anam's signalling socket.
type audioSink interface {
	SendAudio(pcm []byte) error
	EndAudio() error
}

// newSpeech sends to sink once ready is closed (Anam's sessionready).
func newSpeech(sink audioSink, ready <-chan struct{}, count *counters, record *timeline.Recorder, logger *zap.Logger) *speech {
	s := &speech{sink: sink, ready: ready, count: count, logger: logger, stopped: make(chan struct{}), record: record,
		reply: record.Audio("gptlive.audio", anam.AudioSampleRate), sent: record.Audio("anam.input", anam.AudioSampleRate)}
	go s.tick()
	return s
}

// receive decodes the reply track until it ends.
func (s *speech) receive(track *webrtc.TrackRemote) {
	decoder, err := opus.NewDecoderWithOutput(anam.AudioSampleRate, 1)
	if err != nil {
		s.logger.Error("opus decoder", zap.Error(err))
		return
	}
	samples := make([]int16, maxOpusFrame)
	for {
		packet, _, err := track.ReadRTP()
		if err != nil {
			return
		}
		if len(packet.Payload) == 0 {
			continue
		}
		n, err := decoder.DecodeToInt16(packet.Payload, samples)
		if err != nil {
			continue
		}
		s.reply.Write(samples[:n], "rtp", packet.Timestamp)
		s.add(samples[:n])
	}
}

// add buffers decoded samples and handles each whole chunk.
func (s *speech) add(samples []int16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range samples {
		s.pending = binary.LittleEndian.AppendUint16(s.pending, uint16(v))
	}
	for len(s.pending) >= chunkSamples*2 {
		chunk := append([]byte(nil), s.pending[:chunkSamples*2]...)
		s.pending = s.pending[chunkSamples*2:]
		s.chunk(chunk)
	}
}

// chunk is called with mu held.
func (s *speech) chunk(chunk []byte) {
	voiced := rms(chunk) >= voicedRMS
	if !s.speaking {
		if !voiced {
			s.preRoll = append(s.preRoll, chunk)
			if len(s.preRoll) > preRollChunks {
				s.preRoll = s.preRoll[1:]
			}
			return
		}
		s.speaking, s.replyEnded = true, false
		s.count.replies.Add(1)
		s.record.Mark("gate", "start")
		for _, quiet := range s.preRoll {
			s.send(quiet)
		}
		s.preRoll = nil
	}
	if voiced {
		s.lastVoiced = time.Now()
	}
	s.send(chunk)
}

// send is called with mu held; audio before Anam's session is ready is dropped.
func (s *speech) send(chunk []byte) {
	select {
	case <-s.ready:
	default:
		return
	}
	if err := s.sink.SendAudio(chunk); err != nil {
		if !s.sendFailure {
			s.logger.Warn("send audio to anam", zap.Error(err))
			s.sendFailure = true
		}
		return
	}
	s.count.chunks.Add(1)
	s.sent.WriteS16LE(chunk)
}

// replyDone marks the assistant's transcript as finished: the sequence ends after a short quiet.
func (s *speech) replyDone() {
	s.mu.Lock()
	s.replyEnded = true
	s.mu.Unlock()
}

// interrupt ends the sequence at once; true when the avatar was speaking.
func (s *speech) interrupt() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.speaking {
		return false
	}
	s.endLocked()
	return true
}

func (s *speech) tick() {
	ticker := time.NewTicker(gateTick)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopped:
			return
		case <-ticker.C:
			s.mu.Lock()
			quiet := time.Since(s.lastVoiced)
			if s.speaking && (quiet >= endSilence || (s.replyEnded && quiet >= afterReplySilence)) {
				s.record.Mark("gate", "end", "replyDone", s.replyEnded, "quietMs", quiet.Milliseconds())
				s.endLocked()
			}
			s.mu.Unlock()
		}
	}
}

func (s *speech) endLocked() {
	s.speaking, s.replyEnded = false, false
	s.preRoll = nil
	if err := s.sink.EndAudio(); err != nil {
		s.logger.Warn("end the avatar's sequence", zap.Error(err))
	}
}

func (s *speech) stop() {
	s.stopOnce.Do(func() { close(s.stopped) })
}

// rms is the root mean square level of little-endian 16-bit PCM.
func rms(pcm []byte) float64 {
	if len(pcm) < 2 {
		return 0
	}
	var sum float64
	for i := 0; i+1 < len(pcm); i += 2 {
		v := float64(int16(binary.LittleEndian.Uint16(pcm[i:])))
		sum += v * v
	}
	return math.Sqrt(sum / float64(len(pcm)/2))
}
