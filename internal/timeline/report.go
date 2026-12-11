package timeline

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// ReportFile and ReportData are the report a recording gets: a page with the timing graph, and
// the same findings as JSON.
const (
	ReportFile = "report.html"
	ReportData = "report.json"
)

//go:embed report.html
var reportPage string

// Check is one timing requirement and what the recording showed.
type Check struct {
	Name   string `json:"name"`
	Pass   bool   `json:"pass"`
	Value  string `json:"value"`
	Limit  string `json:"limit"`
	Detail string `json:"detail,omitempty"`
}

// Table is a titled table of the report.
type Table struct {
	Title string     `json:"title"`
	Head  []string   `json:"head"`
	Rows  [][]string `json:"rows"`
}

// Lane is one row of the timing graph: a series (0 to 1, one value per Bin ms), spans and marks.
type Lane struct {
	Name   string    `json:"name"`
	Kind   string    `json:"kind"` // audio, video, marks
	Values []float64 `json:"values,omitempty"`
	Unit   string    `json:"unit,omitempty"`
	Scale  float64   `json:"scale,omitempty"` // Values × Scale is the value in Unit
	Spans  []Span    `json:"spans,omitempty"`
	Marks  []Mark    `json:"marks,omitempty"`
}

// Zoom is a part of the timeline worth a button.
type Zoom struct {
	Label    string  `json:"label"`
	From, To float64 `json:"-"`
}

// Range is the zoom's "from,to" in ms, for the page.
func (z Zoom) Range() string { return fmt.Sprintf("%.0f,%.0f", z.From, z.To) }

// Mark is a point on a lane.
type Mark struct {
	T     float64 `json:"t"`
	Label string  `json:"label"`
	Key   bool    `json:"key,omitempty"`
}

// Report is what WriteReport renders.
type Report struct {
	Title   string   `json:"title"`
	Summary []string `json:"summary,omitempty"`
	// Unmeasured names the parts of the path the recording cannot see, so a passing report is not
	// read as covering them.
	Unmeasured []string `json:"unmeasured,omitempty"`
	Checks     []Check  `json:"checks"`
	Tables     []Table  `json:"tables,omitempty"`
	Lanes      []Lane   `json:"lanes"`
	// Zooms are buttons that show one part of the timeline, such as each turn.
	Zooms []Zoom  `json:"zooms,omitempty"`
	End   float64 `json:"end"`
	// Bin is the lanes' resolution in ms.
	Bin float64 `json:"bin"`
}

// Passed reports every check passing.
func (r Report) Passed() bool {
	for _, c := range r.Checks {
		if !c.Pass {
			return false
		}
	}
	return true
}

// AudioLane is an audio stream's loudness above floor (0 to 1 over 60 dB) and its voiced spans.
func (r *Recording) AudioLane(stream string, floor float64, voiced []Span) Lane {
	loud := Loudness(r.Envelope(stream), floor)
	for i := range loud {
		loud[i] = math.Min(1, loud[i]/60)
	}
	return Lane{Name: stream, Kind: "audio", Values: loud, Unit: "dB above floor", Scale: 60, Spans: voiced}
}

// MarkLane is every event of stream as a mark, labeled by label (the event name when nil).
// Events label returns "" for are left out.
func (r *Recording) MarkLane(stream string, label func(Event) string) Lane {
	lane := Lane{Name: stream, Kind: "marks"}
	for _, e := range r.Marks(stream, "") {
		if e.Name == "stream" {
			continue
		}
		text := e.Name
		if label != nil {
			text = label(e)
		}
		if text != "" {
			lane.Marks = append(lane.Marks, Mark{T: e.T, Label: text})
		}
	}
	return lane
}

// VideoLane is a video stream's frames as marks (keyframes marked) and, when given, an activity
// series (such as the mouth's) scaled to 0 to 1.
func (r *Recording) VideoLane(stream string, activity []float64) Lane {
	lane := Lane{Name: stream, Kind: "video", Unit: "activity"}
	for _, e := range r.Marks(stream, FrameEvent) {
		key, _ := e.Fields["key"].(bool)
		lane.Marks = append(lane.Marks, Mark{T: e.T, Label: "frame", Key: key})
	}
	if len(activity) > 0 {
		top := 0.0
		for _, v := range activity {
			top = math.Max(top, v)
		}
		if top > 0 {
			lane.Values = make([]float64, len(activity))
			for i, v := range activity {
				lane.Values[i] = v / top
			}
			lane.Scale = top
		}
	}
	return lane
}

// WriteReport writes report.html and report.json into dir.
func WriteReport(dir string, report Report) error {
	report.Bin = Bin
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	// The data goes inside a script element, which a "</" in a transcript would end.
	script := strings.ReplaceAll(string(data), "</", `<\/`)
	if err = os.WriteFile(filepath.Join(dir, ReportData), data, 0o600); err != nil {
		return fmt.Errorf("write the report data: %w", err)
	}
	page, err := template.New("report").Parse(reportPage)
	if err != nil {
		return err
	}
	var out strings.Builder
	if err = page.Execute(&out, map[string]any{"Report": report, "Data": template.JS(script), "Passed": report.Passed()}); err != nil { //nolint:gosec // our own JSON
		return err
	}
	if err = os.WriteFile(filepath.Join(dir, ReportFile), []byte(out.String()), 0o600); err != nil {
		return fmt.Errorf("write the report: %w", err)
	}
	return nil
}
