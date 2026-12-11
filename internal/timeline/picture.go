package timeline

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	// Grid is how many cells a side a picture is split into to find the moving part (the mouth).
	Grid = 12
	// cellPixels is each cell's side once decoded small.
	cellPixels = 8
	// motionWindow smooths a cell's change into its activity, in ms.
	motionWindow = 120.0
)

// Picture is a recorded video stream decoded small: when each frame arrived, and each frame's
// mean brightness and change from the frame before in every cell of a Grid×Grid split.
type Picture struct {
	Times      []float64
	Brightness [][]float64 // [frame][cell]
	Change     [][]float64
	// Frames is how many frames the decoder produced; FrameEvents how many frames the file has.
	// They match unless the decoder failed on some.
	Frames, FrameEvents int
}

// decodeRate is the frame rate the decoder is told, so a decoded frame's pts_time × decodeRate
// is its place in the file (frames the decoder fails on leave gaps, not shifts).
const decodeRate = 100

var ptsTime = regexp.MustCompile(`pts_time:\s*([0-9.]+)`)

// Picture decodes a video stream's file with ffmpeg.
func (r *Recording) Picture(stream string) (*Picture, error) {
	side := Grid * cellPixels
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "info", "-nostdin", "-f", "h264", //nolint:gosec // fixed arguments
		"-r", strconv.Itoa(decodeRate), "-i", videoPath(r, stream),
		"-vf", "scale="+strconv.Itoa(side)+":"+strconv.Itoa(side)+",format=gray,showinfo",
		"-fps_mode", "passthrough", "-f", "rawvideo", "pipe:1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("start ffmpeg to decode %s: %w", stream, err)
	}
	places := make(chan int, 1<<16)
	go func() {
		defer close(places)
		lines := bufio.NewScanner(stderr)
		for lines.Scan() {
			if m := ptsTime.FindStringSubmatch(lines.Text()); m != nil && strings.Contains(lines.Text(), "showinfo") {
				t, _ := strconv.ParseFloat(m[1], 64)
				places <- int(math.Round(t * decodeRate))
			}
		}
	}()
	byPlace := map[int]float64{}
	for _, e := range r.Marks(stream, FrameEvent) {
		if n, ok := e.Num("n"); ok {
			byPlace[int(n)] = e.T
		}
	}
	p := &Picture{FrameEvents: len(byPlace)}
	in := bufio.NewReaderSize(stdout, side*side*4)
	pixels := make([]byte, side*side)
	var last []float64
	for {
		if _, err = io.ReadFull(in, pixels); err != nil {
			break
		}
		place, ok := <-places
		cells := cellMeans(pixels, side)
		change := make([]float64, len(cells))
		for i := range cells {
			if last != nil {
				change[i] = math.Abs(cells[i] - last[i])
			}
		}
		last = cells
		p.Frames++
		if t, known := byPlace[place]; ok && known {
			p.Times = append(p.Times, t)
			p.Brightness = append(p.Brightness, cells)
			p.Change = append(p.Change, change)
		}
	}
	for range places {
	}
	if waitErr := cmd.Wait(); waitErr != nil && p.Frames == 0 {
		return nil, fmt.Errorf("decode %s: %w", stream, waitErr)
	}
	if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, fmt.Errorf("read %s's frames: %w", stream, err)
	}
	return p, nil
}

func videoPath(r *Recording, stream string) string {
	return r.Dir + "/" + fileName(stream) + ".h264"
}

func cellMeans(pixels []byte, side int) []float64 {
	cells := make([]float64, Grid*Grid)
	for y := range side {
		for x := range side {
			cells[(y/cellPixels)*Grid+x/cellPixels] += float64(pixels[y*side+x])
		}
	}
	for i := range cells {
		cells[i] /= cellPixels * cellPixels
	}
	return cells
}

// Activity is how much a cell moves, smoothed over motionWindow, in Bin-ms bins from the start
// (each frame holds until the next arrives).
func (p *Picture) Activity(cell, bins int) []float64 {
	raw := make([]float64, len(p.Change))
	for f := range p.Change {
		raw[f] = p.Change[f][cell]
	}
	return smooth(p.hold(raw, bins), int(motionWindow/Bin))
}

// hold samples per-frame values into Bin-ms bins.
func (p *Picture) hold(values []float64, bins int) []float64 {
	out := make([]float64, bins)
	f := -1
	for b := range out {
		t := float64(b) * Bin
		for f+1 < len(p.Times) && p.Times[f+1] <= t {
			f++
		}
		if f >= 0 {
			out[b] = values[f]
		}
	}
	return out
}

// smooth is a centered moving mean over window bins.
func smooth(values []float64, window int) []float64 {
	if window < 2 {
		return values
	}
	out := make([]float64, len(values))
	var sum float64
	half := window / 2
	for i := range values {
		hi := i + half
		if hi < len(values) {
			sum += values[hi]
		}
		if lo := i - half - 1; lo >= 0 {
			sum -= values[lo]
		}
		count := min(hi, len(values)-1) - max(0, i-half) + 1
		out[i] = sum / float64(count)
	}
	return out
}

// Mouth is where a picture moves with a sound: the cells whose movement best follows how fast
// the sound's loudness changes, and how many ms the picture follows the sound there (negative:
// it leads). Movement is a change signal (frame-to-frame difference), so it is compared with
// the loudness's rate of change: compared with loudness itself, it peaks a fraction of a syllable
// off, by an amount that varies with the speech's rhythm.
type Mouth struct {
	Cells       []int
	LagMS, Corr float64
	// Activity is the cells' mean activity, for drawing.
	Activity []float64
}

// mouthCells is how many of the best-matching cells make up the mouth: one cell's best lag is
// noisy (the best of 144 noisy correlations), their mean movement much less so.
const mouthCells = 6

// FindMouth ranks every cell by how well its movement follows sound (an envelope from Envelope)
// within ±maxLag ms, then measures the lag on the mean movement of the best mouthCells.
func (p *Picture) FindMouth(sound []float64, floor, maxLag float64) Mouth {
	change := LoudnessChange(sound, floor)
	type ranked struct {
		cell int
		corr float64
	}
	cells := make([]ranked, 0, Grid*Grid)
	activity := make([][]float64, Grid*Grid)
	for cell := range Grid * Grid {
		activity[cell] = p.Activity(cell, len(sound))
		_, corr := LagOf(change, activity[cell], maxLag)
		cells = append(cells, ranked{cell, corr})
	}
	sort.SliceStable(cells, func(i, j int) bool { return cells[i].corr > cells[j].corr })
	mouth := Mouth{Activity: make([]float64, len(sound))}
	for _, c := range cells[:mouthCells] {
		mouth.Cells = append(mouth.Cells, c.cell)
		for i, v := range activity[c.cell] {
			mouth.Activity[i] += v / mouthCells
		}
	}
	mouth.LagMS, mouth.Corr = LagOf(change, mouth.Activity, maxLag)
	return mouth
}

// LoudnessChange is how fast an envelope's loudness (dB above floor) changes, per bin, smoothed
// like picture activity.
func LoudnessChange(env []float64, floor float64) []float64 {
	loud := Loudness(env, floor)
	change := make([]float64, len(loud))
	for i := 1; i+1 < len(loud); i++ {
		change[i] = math.Abs(loud[i+1]-loud[i-1]) / 2
	}
	return smooth(change, int(motionWindow/Bin))
}
