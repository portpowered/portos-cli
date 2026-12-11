// Package timeline records what a real-time media pipeline did and when, so its timing can be
// checked afterwards from the records rather than by ear.
//
// A Recorder writes one directory:
//
//	timeline.jsonl   every event, one JSON object per line: {"t": ms since the start, "s": stream, "e": event, ...}
//	<stream>.wav     each audio stream, placed at the time each piece arrived (gaps are silence)
//	<stream>.h264    each video stream as received (Annex B), frames listed in timeline.jsonl
//
// Any part of a pipeline records by naming a stream: Mark for events, Audio for PCM, Video for
// RTP video. A nil *Recorder records nothing, so callers never check whether recording is on. A
// new stream needs nothing else: the report gives every stream in timeline.jsonl its own lane.
package timeline

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// EventsFile is the timeline inside a recording directory.
const EventsFile = "timeline.jsonl"

// Recorder writes a recording directory. Its methods are safe for concurrent use.
type Recorder struct {
	dir   string
	start time.Time
	now   func() time.Time

	mu     sync.Mutex
	file   *os.File
	out    *bufio.Writer
	audio  map[string]*AudioStream
	video  map[string]*VideoStream
	closed bool
	err    error
}

// Open starts a recording in dir, which is created; an existing timeline in it is replaced.
func Open(dir string) (*Recorder, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create the recording directory: %w", err)
	}
	file, err := os.Create(filepath.Join(dir, EventsFile)) //nolint:gosec // the operator names the directory
	if err != nil {
		return nil, fmt.Errorf("create the timeline: %w", err)
	}
	r := &Recorder{dir: dir, start: time.Now(), now: time.Now, file: file, out: bufio.NewWriterSize(file, 1<<16),
		audio: map[string]*AudioStream{}, video: map[string]*VideoStream{}}
	r.Mark("timeline", "start", "wall", r.start.Format(time.RFC3339Nano))
	return r, nil
}

// Dir is the recording directory.
func (r *Recorder) Dir() string {
	if r == nil {
		return ""
	}
	return r.dir
}

// Since is ms from the start of the recording to t.
func (r *Recorder) Since(t time.Time) float64 {
	return float64(t.Sub(r.start).Microseconds()) / 1000
}

// Mark records an event on stream now. fields are name, value pairs.
func (r *Recorder) Mark(stream, event string, fields ...any) {
	if r == nil {
		return
	}
	r.MarkAt(r.now(), stream, event, fields...)
}

// MarkAt records an event on stream at t.
func (r *Recorder) MarkAt(t time.Time, stream, event string, fields ...any) {
	if r == nil {
		return
	}
	data, err := eventLine(r.Since(t), stream, event, fields)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writeLocked(data, err)
}

// markLocked records an event now; r.mu is held.
func (r *Recorder) markLocked(stream, event string, fields ...any) {
	data, err := eventLine(r.Since(r.now()), stream, event, fields)
	r.writeLocked(data, err)
}

func (r *Recorder) writeLocked(data []byte, err error) {
	if r.closed || r.err != nil {
		return
	}
	if err == nil {
		_, err = r.out.Write(data)
	}
	r.err = err
}

func eventLine(t float64, stream, event string, fields []any) ([]byte, error) {
	line := map[string]any{"t": t, "s": stream, "e": event}
	for i := 0; i+1 < len(fields); i += 2 {
		if name, ok := fields[i].(string); ok {
			line[name] = fields[i+1]
		}
	}
	data, err := json.Marshal(line)
	return append(data, '\n'), err
}

// Close finishes every stream's files and the timeline.
func (r *Recorder) Close() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	videos := make([]*VideoStream, 0, len(r.video))
	for _, v := range r.video {
		videos = append(videos, v)
	}
	r.mu.Unlock()
	for _, v := range videos {
		v.flush()
	}
	r.Mark("timeline", "end")
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return r.err
	}
	r.closed = true
	streams := make([]interface{ close() error }, 0, len(r.audio)+len(r.video))
	for _, name := range sortedKeys(r.audio) {
		streams = append(streams, r.audio[name])
	}
	for _, name := range sortedKeys(r.video) {
		streams = append(streams, r.video[name])
	}
	r.mu.Unlock()
	errs := []error{r.err}
	for _, s := range streams {
		errs = append(errs, s.close())
	}
	errs = append(errs, r.out.Flush(), r.file.Close())
	return errors.Join(errs...)
}

// path is a file of the recording named for stream, such as anam.audio.wav.
func (r *Recorder) path(stream, ext string) string {
	return filepath.Join(r.dir, fileName(stream)+ext)
}

// fileName keeps a stream name usable as a file name.
func fileName(stream string) string {
	return strings.Map(func(c rune) rune {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '-', c == '_':
			return c
		}
		return '_'
	}, stream)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
