package timeline

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pion/rtp"
)

// openFake opens a recording whose clock moves only when the test advances it.
func openFake(t *testing.T) (*Recorder, func(time.Duration)) {
	t.Helper()
	r, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	clock := r.start
	r.now = func() time.Time { return clock }
	return r, func(d time.Duration) { clock = clock.Add(d) }
}

func load(t *testing.T, r *Recorder) *Recording {
	t.Helper()
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	rec, err := Load(r.Dir())
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestNilRecorderRecordsNothing(t *testing.T) {
	var r *Recorder
	r.Mark("gate", "start")
	r.Audio("mic", 48000).Write([]int16{1, 2, 3})
	r.Video("camera").WriteRTP(&rtp.Packet{Payload: []byte{0x65}})
	if r.Dir() != "" || r.Close() != nil {
		t.Fatal("a nil recorder should have no directory and close cleanly")
	}
}

func TestMarksKeepTheirStreamAndFields(t *testing.T) {
	r, advance := openFake(t)
	advance(250 * time.Millisecond)
	r.Mark("gate", "interrupt", "source", "turn")
	rec := load(t, r)
	marks := rec.Marks("gate", "interrupt")
	if len(marks) != 1 || marks[0].T != 250 || marks[0].Str("source") != "turn" {
		t.Fatalf("interrupt marks = %+v", marks)
	}
	if rec.Streams[0] != "timeline" || rec.Kinds["gate"] != "marks" || rec.End != 250 {
		t.Fatalf("streams %v, kinds %v, end %v", rec.Streams, rec.Kinds, rec.End)
	}
}

func TestAudioPlacesEachWriteWhereItArrived(t *testing.T) {
	r, advance := openFake(t)
	const rate = 1000 // one sample a ms
	audio := r.Audio("mic", rate)
	chunk := func() []int16 { return bytes16(10, 1000) }

	advance(10 * time.Millisecond)
	audio.Write(chunk()) // samples 0-9
	advance(100 * time.Millisecond)
	audio.Write(chunk(), "rtp", 7) // 90 ms late: silence fills 10-99, then 100-109
	advance(20 * time.Millisecond)
	audio.Write(chunk()) // 10 ms early is within tolerance: no silence, 110-119
	rec := load(t, r)

	data, err := os.ReadFile(filepath.Join(r.Dir(), "mic.wav"))
	if err != nil {
		t.Fatal(err)
	}
	if got := binary.LittleEndian.Uint32(data[40:44]); got != 120*2 || len(data) != wavHeaderLen+120*2 {
		t.Fatalf("data size %d in a %d-byte file, want 240 samples' bytes", got, len(data))
	}
	if sample := int16(binary.LittleEndian.Uint16(data[wavHeaderLen+50*2:])); sample != 0 {
		t.Fatalf("the gap holds %d, want silence", sample)
	}
	levels := rec.Marks("mic", LevelEvent)
	if len(levels) != 3 || rec.Kinds["mic"] != "audio" || rec.Rates["mic"] != rate {
		t.Fatalf("levels %+v, kind %q, rate %d", levels, rec.Kinds["mic"], rec.Rates["mic"])
	}
	dur, _ := levels[1].Num("dur")
	rms, _ := levels[1].Num("rms")
	stamp, _ := levels[1].Num("rtp")
	if dur != 10 || rms != 1000 || stamp != 7 {
		t.Fatalf("second level: dur %v, rms %v, rtp %v", dur, rms, stamp)
	}
}

func bytes16(n int, value int16) []int16 {
	out := make([]int16, n)
	for i := range out {
		out[i] = value
	}
	return out
}

func TestVideoWritesWholeFramesInSequenceFromTheFirstKeyframe(t *testing.T) {
	r, advance := openFake(t)
	video := r.Video("anam.video")
	send := func(ts uint32, seq uint16, marker bool, nal byte) {
		advance(time.Millisecond)
		video.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: ts, SequenceNumber: seq, Marker: marker}, Payload: []byte{nal, 0xAA}})
	}
	const idr, slice = 0x65, 0x41
	send(0, 65534, true, slice)   // before any keyframe: not written
	send(3000, 65535, false, idr) // keyframe, its two packets across the sequence wrap
	send(3000, 0, true, slice)    //
	send(6000, 2, true, slice)    // arrives before seq 1, its frame's first packet
	send(6000, 1, false, slice)   //
	send(6000, 1, false, slice)   // a retransmitted duplicate
	send(9000, 3, false, slice)   // seq 4 never arrives: lost
	send(9000, 5, true, slice)    //
	send(12000, 6, true, slice)   // written after the lost frame
	rec := load(t, r)

	frames := rec.Marks("anam.video", FrameEvent)
	if len(frames) != 3 {
		t.Fatalf("frames = %+v, want the keyframe and the two whole frames after it", frames)
	}
	for i, want := range []float64{3000, 6000, 12000} {
		stamp, _ := frames[i].Num("rtp")
		n, _ := frames[i].Num("n")
		if stamp != want || n != float64(i) {
			t.Fatalf("frame %d: rtp %v, n %v", i, stamp, n)
		}
	}
	if key, _ := frames[0].Fields["key"].(bool); !key {
		t.Fatal("the first frame written should be the keyframe")
	}
	if lost := rec.Marks("anam.video", LostEvent); len(lost) != 1 {
		t.Fatalf("lost = %+v, want the frame missing seq 4", lost)
	}
	data, err := os.ReadFile(filepath.Join(r.Dir(), "anam.video.h264"))
	if err != nil {
		t.Fatal(err)
	}
	start := []byte{0, 0, 0, 1}
	if !bytes.HasPrefix(data, append(start, idr)) || bytes.Count(data, start) != 5 {
		t.Fatalf("h264 = % x, want 5 NAL units starting with the IDR", data)
	}
}
