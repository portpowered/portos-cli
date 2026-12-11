package timeline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWriteReportWritesThePageAndItsData(t *testing.T) {
	dir := t.TempDir()
	report := Report{
		Title:      "Run </script><b>1</b>",
		Checks:     []Check{{Name: "Lip sync", Pass: true, Value: "+8 ms"}, {Name: "Turns", Pass: false, Value: "4100 ms"}},
		Unmeasured: []string{"the TV's own video delay"},
		Lanes:      []Lane{{Name: "mic", Kind: "audio", Values: []float64{0, 0.5}}},
	}
	if report.Passed() {
		t.Fatal("a report with a failing check should not pass")
	}
	if err := WriteReport(dir, report); err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile(filepath.Join(dir, ReportFile))
	if err != nil {
		t.Fatal(err)
	}
	html := string(page)
	if strings.Contains(html, "</script><b>") {
		t.Fatal("the title should be escaped in the page and its data")
	}
	for _, want := range []string{"Some checks fail", "Lip sync", "+8 ms", "Not measured", "the TV&#39;s own video delay"} {
		if !strings.Contains(html, want) {
			t.Fatalf("the page lacks %q", want)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, ReportData))
	if err != nil {
		t.Fatal(err)
	}
	var back Report
	if err = json.Unmarshal(data, &back); err != nil || back.Title != report.Title || back.Bin != Bin || len(back.Checks) != 2 {
		t.Fatalf("report.json = %+v (%v)", back, err)
	}
}

func TestLanesFollowTheirStreams(t *testing.T) {
	r, advance := openFake(t)
	audio := r.Audio("voice", 1000)
	advance(20 * time.Millisecond)
	audio.Write(bytes16(20, 3000))
	r.Mark("gate", "start")
	advance(30 * time.Millisecond)
	r.Mark("gate", "end")
	rec := load(t, r)

	lane := rec.AudioLane("voice", 30, []Span{{0, 20}})
	if lane.Kind != "audio" || lane.Values[0] <= 0 || lane.Values[0] > 1 || lane.Values[3] != 0 || len(lane.Spans) != 1 {
		t.Fatalf("audio lane = %+v", lane)
	}
	marks := rec.MarkLane("gate", func(e Event) string { return e.Name })
	if len(marks.Marks) != 2 || marks.Marks[0].T != 20 || marks.Marks[1].Label != "end" {
		t.Fatalf("mark lane = %+v", marks)
	}
}
