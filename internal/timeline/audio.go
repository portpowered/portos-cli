package timeline

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"sync"
	"time"
)

const (
	// LevelEvent is the event every audio write records: its level ("rms", of 32768) and length
	// ("dur", ms), at the time it arrived (the end of the audio).
	LevelEvent = "level"
	// gapTolerance is how far behind the clock a stream's file may fall before silence fills the
	// gap; smaller gaps are jitter, and filling them would push later audio past its arrival.
	gapTolerance = 30 * time.Millisecond
	wavHeaderLen = 44
)

// AudioStream records mono 16-bit PCM at one rate: a level event per write in the timeline, and
// a WAV file in which each write sits where it arrived.
type AudioStream struct {
	r    *Recorder
	name string
	rate int

	mu      sync.Mutex
	file    *os.File
	out     *bufio.Writer
	samples int64
	err     error
}

// Audio returns the audio stream name at rate samples a second, creating it on first use. A nil
// Recorder returns a nil stream, which records nothing.
func (r *Recorder) Audio(name string, rate int) *AudioStream {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.audio[name]; ok || r.closed {
		return a
	}
	a := &AudioStream{r: r, name: name, rate: rate}
	a.file, a.err = os.Create(r.path(name, ".wav"))
	if a.err == nil {
		a.out = bufio.NewWriterSize(a.file, 1<<16)
		_, a.err = a.out.Write(make([]byte, wavHeaderLen))
	}
	r.audio[name] = a
	r.markLocked(name, "stream", "kind", "audio", "rate", rate)
	return a
}

// Write records samples that arrived now.
func (a *AudioStream) Write(samples []int16, fields ...any) {
	if a == nil || len(samples) == 0 {
		return
	}
	pcm := make([]byte, 0, len(samples)*2)
	for _, v := range samples {
		pcm = binary.LittleEndian.AppendUint16(pcm, uint16(v))
	}
	a.WriteS16LE(pcm, fields...)
}

// WriteS16LE records little-endian 16-bit samples that arrived now; fields go on its level event.
func (a *AudioStream) WriteS16LE(pcm []byte, fields ...any) {
	if a == nil || len(pcm) < 2 {
		return
	}
	now := a.r.now()
	n := int64(len(pcm) / 2)
	a.mu.Lock()
	if a.err == nil {
		end := int64(now.Sub(a.r.start).Seconds() * float64(a.rate))
		tolerance := int64(gapTolerance.Seconds() * float64(a.rate))
		if gap := end - n - a.samples; gap > tolerance {
			a.err = writeSilence(a.out, gap)
			a.samples += gap
		}
		if a.err == nil {
			_, a.err = a.out.Write(pcm[:n*2])
			a.samples += n
		}
	}
	a.mu.Unlock()
	level := append([]any{"dur", math.Round(float64(n)*1e5/float64(a.rate)) / 100, "rms", math.Round(RMS(pcm))}, fields...)
	a.r.MarkAt(now, a.name, LevelEvent, level...)
}

func (a *AudioStream) close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.file == nil {
		return a.err
	}
	err := a.err
	if err == nil {
		err = a.out.Flush()
	}
	if err == nil {
		_, err = a.file.WriteAt(wavHeader(a.rate, a.samples), 0)
	}
	if closeErr := a.file.Close(); err == nil {
		err = closeErr
	}
	a.file = nil
	if err != nil {
		return fmt.Errorf("finish %s.wav: %w", a.name, err)
	}
	return nil
}

func writeSilence(w io.Writer, samples int64) error {
	zeros := make([]byte, 4096)
	for left := samples * 2; left > 0; {
		chunk := min(left, int64(len(zeros)))
		if _, err := w.Write(zeros[:chunk]); err != nil {
			return err
		}
		left -= chunk
	}
	return nil
}

// wavHeader is the 44-byte header of a mono 16-bit PCM WAV file.
func wavHeader(rate int, samples int64) []byte {
	data := uint32(min(samples*2, math.MaxUint32-wavHeaderLen)) //nolint:gosec // capped above
	h := make([]byte, 0, wavHeaderLen)
	h = append(h, "RIFF"...)
	h = binary.LittleEndian.AppendUint32(h, 36+data)
	h = append(h, "WAVEfmt "...)
	h = binary.LittleEndian.AppendUint32(h, 16)
	h = binary.LittleEndian.AppendUint16(h, 1)              // PCM
	h = binary.LittleEndian.AppendUint16(h, 1)              // mono
	h = binary.LittleEndian.AppendUint32(h, uint32(rate))   //nolint:gosec // audio rates fit
	h = binary.LittleEndian.AppendUint32(h, uint32(rate*2)) //nolint:gosec // audio rates fit
	h = binary.LittleEndian.AppendUint16(h, 2)
	h = binary.LittleEndian.AppendUint16(h, 16)
	h = append(h, "data"...)
	return binary.LittleEndian.AppendUint32(h, data)
}

// RMS is the root mean square level (of 32768) of little-endian 16-bit PCM.
func RMS(pcm []byte) float64 {
	if len(pcm) < 2 {
		return 0
	}
	var sum float64
	for i := 0; i+1 < len(pcm); i += 2 {
		v := float64(int16(binary.LittleEndian.Uint16(pcm[i:]))) //nolint:gosec // reinterpreting the sample
		sum += v * v
	}
	return math.Sqrt(sum / float64(len(pcm)/2))
}
