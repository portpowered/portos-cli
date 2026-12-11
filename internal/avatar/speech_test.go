package avatar

import (
	"encoding/binary"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

type fakeSink struct {
	mu     sync.Mutex
	chunks [][]byte
	ends   int
}

func (f *fakeSink) SendAudio(pcm []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.chunks = append(f.chunks, pcm)
	return nil
}

func (f *fakeSink) EndAudio() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ends++
	return nil
}

func (f *fakeSink) counts() (chunks, ends int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.chunks), f.ends
}

// tone is one chunk of samples at a constant level (a square wave, so its RMS is the level).
func tone(level int16) []int16 {
	samples := make([]int16, chunkSamples)
	for i := range samples {
		if i%2 == 0 {
			samples[i] = level
		} else {
			samples[i] = -level
		}
	}
	return samples
}

func newTestSpeech(t *testing.T, ready bool) (*speech, *fakeSink, *counters) {
	t.Helper()
	sink := &fakeSink{}
	gate := make(chan struct{})
	if ready {
		close(gate)
	}
	var count counters
	s := newSpeech(sink, gate, &count, nil, zap.NewNop())
	t.Cleanup(s.stop)
	return s, sink, &count
}

func TestSpeechSendsAReplyWithItsPreRollAndEndsItAfterTheTranscript(t *testing.T) {
	s, sink, count := newTestSpeech(t, true)
	for range 5 {
		s.add(tone(10))
	}
	chunks, _ := sink.counts()
	assert.Zero(t, chunks, "quiet before a reply is not sent")

	s.add(tone(4000))
	s.add(tone(4000))
	chunks, _ = sink.counts()
	assert.Equal(t, preRollChunks+2, chunks, "the pre-roll goes before the first voiced chunk")
	assert.Equal(t, uint64(1), count.replies.Load())

	s.replyDone()
	require.Eventually(t, func() bool { _, ends := sink.counts(); return ends == 1 }, 2*time.Second, 20*time.Millisecond,
		"the sequence ends shortly after the reply's transcript is done")
	assert.False(t, s.interrupt(), "nothing is speaking after the sequence ended")
}

func TestSpeechInterruptEndsTheSequenceAtOnce(t *testing.T) {
	s, sink, _ := newTestSpeech(t, true)
	s.add(tone(4000))
	assert.True(t, s.interrupt())
	_, ends := sink.counts()
	assert.Equal(t, 1, ends)
	s.add(tone(4000))
	assert.True(t, s.interrupt(), "a new voiced chunk starts a new sequence")
}

func TestSpeechHoldsAudioUntilAnamIsReady(t *testing.T) {
	s, sink, count := newTestSpeech(t, false)
	s.add(tone(4000))
	chunks, _ := sink.counts()
	assert.Zero(t, chunks)
	assert.Zero(t, count.chunks.Load())
}

func TestSpeechSplitsDecodedAudioIntoChunks(t *testing.T) {
	s, sink, _ := newTestSpeech(t, true)
	loud := tone(4000)
	s.add(loud[:chunkSamples/2])
	chunks, _ := sink.counts()
	assert.Zero(t, chunks, "half a chunk waits for the rest")
	s.add(loud[chunkSamples/2:])
	sink.mu.Lock()
	defer sink.mu.Unlock()
	require.Len(t, sink.chunks, 1)
	assert.Len(t, sink.chunks[0], chunkSamples*2)
	assert.Equal(t, int16(4000), int16(binary.LittleEndian.Uint16(sink.chunks[0])))
}

func TestRMS(t *testing.T) {
	pcm := make([]byte, 0, 8)
	for _, v := range []int16{300, -300, 300, -300} {
		pcm = binary.LittleEndian.AppendUint16(pcm, uint16(v))
	}
	assert.InDelta(t, 300, rms(pcm), 0.001)
	assert.Zero(t, rms(nil))
}

func TestCallerSpeaks(t *testing.T) {
	assert.True(t, callerSpeaks("turn.created", "user"))
	assert.False(t, callerSpeaks("turn.created", "assistant"))
	assert.True(t, callerSpeaks("input_audio_buffer.speech_started", ""))
	assert.False(t, callerSpeaks("input_transcript.added", ""), "late transcripts would cut the reply that answers them")
	assert.False(t, callerSpeaks("turn.delta", ""))
}
