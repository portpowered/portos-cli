package timeline

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
)

// Bin is the resolution of envelopes and lags, in ms.
const Bin = 10.0

// Event is one line of a timeline.
type Event struct {
	T      float64        `json:"t"` // ms since the start
	Stream string         `json:"s"`
	Name   string         `json:"e"`
	Fields map[string]any `json:"-"`
}

// Num is a numeric field of the event, and whether it has one.
func (e Event) Num(field string) (float64, bool) {
	v, ok := e.Fields[field].(float64)
	return v, ok
}

// Str is a text field of the event.
func (e Event) Str(field string) string {
	v, _ := e.Fields[field].(string)
	return v
}

// Recording is a recording directory read back.
type Recording struct {
	Dir    string
	Events []Event
	// Streams are the stream names in the order they first appear.
	Streams []string
	// Kinds are the streams' kinds: audio, video, or marks.
	Kinds map[string]string
	// Rates are the audio streams' sample rates.
	Rates map[string]int
	End   float64
}

// Load reads a recording directory.
func Load(dir string) (*Recording, error) {
	file, err := os.Open(filepath.Join(dir, EventsFile)) //nolint:gosec // the operator names the directory
	if err != nil {
		return nil, fmt.Errorf("open the timeline: %w", err)
	}
	defer func() { _ = file.Close() }()
	rec := &Recording{Dir: dir, Kinds: map[string]string{}, Rates: map[string]int{}}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1<<16), 1<<22)
	for scanner.Scan() {
		var fields map[string]any
		if json.Unmarshal(scanner.Bytes(), &fields) != nil {
			continue
		}
		e := Event{Fields: fields}
		e.T, _ = fields["t"].(float64)
		e.Stream, _ = fields["s"].(string)
		e.Name, _ = fields["e"].(string)
		rec.add(e)
	}
	if err = scanner.Err(); err != nil {
		return nil, fmt.Errorf("read the timeline: %w", err)
	}
	sort.SliceStable(rec.Events, func(i, j int) bool { return rec.Events[i].T < rec.Events[j].T })
	return rec, nil
}

func (r *Recording) add(e Event) {
	if _, seen := r.Kinds[e.Stream]; !seen {
		r.Streams = append(r.Streams, e.Stream)
		r.Kinds[e.Stream] = "marks"
	}
	if e.Name == "stream" {
		r.Kinds[e.Stream] = e.Str("kind")
		if rate, ok := e.Num("rate"); ok {
			r.Rates[e.Stream] = int(rate)
		}
	}
	r.End = math.Max(r.End, e.T)
	r.Events = append(r.Events, e)
}

// Marks are the events of stream named name, or every event of stream when name is empty.
func (r *Recording) Marks(stream, name string) []Event {
	var out []Event
	for _, e := range r.Events {
		if e.Stream == stream && (name == "" || e.Name == name) {
			out = append(out, e)
		}
	}
	return out
}

// Envelope is an audio stream's level (RMS of 32768) in Bin-ms bins from the start: each level
// event covers the dur ms before it arrived.
func (r *Recording) Envelope(stream string) []float64 {
	bins := int(r.End/Bin) + 1
	energy := make([]float64, bins)
	for _, e := range r.Marks(stream, LevelEvent) {
		dur, _ := e.Num("dur")
		rms, _ := e.Num("rms")
		from := e.T - dur
		for b := max(0, int(from/Bin)); b < bins && float64(b)*Bin < e.T; b++ {
			lo, hi := math.Max(from, float64(b)*Bin), math.Min(e.T, float64(b+1)*Bin)
			if hi > lo {
				energy[b] += rms * rms * (hi - lo)
			}
		}
	}
	for b := range energy {
		energy[b] = math.Sqrt(energy[b] / Bin)
	}
	return energy
}

// Span is a stretch of a timeline, in ms.
type Span struct{ From, To float64 }

// Len is the span's length in ms.
func (s Span) Len() float64 { return s.To - s.From }

// Voiced is where an envelope reaches threshold, with quiet gaps shorter than bridge ms joined
// and spans shorter than minLen ms dropped.
func Voiced(env []float64, threshold, bridge, minLen float64) []Span {
	var spans []Span
	for b, v := range env {
		if v < threshold {
			continue
		}
		t := float64(b) * Bin
		if n := len(spans); n > 0 && t-spans[n-1].To <= bridge {
			spans[n-1].To = t + Bin
			continue
		}
		spans = append(spans, Span{From: t, To: t + Bin})
	}
	kept := spans[:0]
	for _, s := range spans {
		if s.Len() >= minLen {
			kept = append(kept, s)
		}
	}
	return kept
}

// Total is the summed length of spans in ms.
func Total(spans []Span) float64 {
	var sum float64
	for _, s := range spans {
		sum += s.Len()
	}
	return sum
}

// Lag is how many ms b follows a, by the peak of their normalized cross-correlation within
// ±maxLag ms, and that peak (−1 to 1). Both are compared as loudness above floor (dB), so
// quiet noise and loud syllables weigh alike.
func Lag(a, b []float64, floor, maxLag float64) (float64, float64) {
	return LagOf(Loudness(a, floor), Loudness(b, floor), maxLag)
}

// LagOf is Lag on series already prepared.
func LagOf(a, b []float64, maxLag float64) (float64, float64) {
	n := min(len(a), len(b))
	best, bestLag := math.Inf(-1), 0
	limit := int(maxLag / Bin)
	for lag := -limit; lag <= limit; lag++ {
		if c := pearson(a, b, lag, n); c > best {
			best, bestLag = c, lag
		}
	}
	if math.IsInf(best, -1) {
		return 0, 0
	}
	return float64(bestLag) * Bin, best
}

// Loudness is dB above floor, zero below it.
func Loudness(env []float64, floor float64) []float64 {
	out := make([]float64, len(env))
	for i, v := range env {
		out[i] = math.Max(0, 20*math.Log10(math.Max(v, 1e-9)/floor))
	}
	return out
}

// pearson correlates a[i] with b[i+lag] over the bins both cover.
func pearson(a, b []float64, lag, n int) float64 {
	var sa, sb, saa, sbb, sab, count float64
	for i := max(0, -lag); i < n && i+lag < n; i++ {
		x, y := a[i], b[i+lag]
		sa, sb, saa, sbb, sab, count = sa+x, sb+y, saa+x*x, sbb+y*y, sab+x*y, count+1
	}
	if count < 2 {
		return math.Inf(-1)
	}
	cov := sab - sa*sb/count
	va, vb := saa-sa*sa/count, sbb-sb*sb/count
	if va <= 0 || vb <= 0 {
		return math.Inf(-1)
	}
	return cov / math.Sqrt(va*vb)
}

// Median of values; NaN for none.
func Median(values []float64) float64 {
	if len(values) == 0 {
		return math.NaN()
	}
	s := append([]float64(nil), values...)
	sort.Float64s(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}
