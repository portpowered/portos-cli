package avatar

import (
	"bytes"
	"io"
	"os/exec"
	"slices"
	"testing"
	"time"

	"go.uber.org/zap"
)

func TestSpeakerArgsReadRawMonoPCMFromStdin(t *testing.T) {
	args := speakerArgs()
	for _, want := range [][]string{{"-f", "s16le"}, {"-ar", "48000"}, {"-ch_layout", "mono"}, {"-i", "pipe:0"}} {
		i := slices.Index(args, want[0])
		if i < 0 || i+1 >= len(args) || args[i+1] != want[1] {
			t.Fatalf("args %v lack %v", args, want)
		}
	}
	if !slices.Contains(args, "-nodisp") {
		t.Fatalf("args %v open a window", args)
	}
}

func TestPCMBytesAreLittleEndian(t *testing.T) {
	got := pcmBytes([]int16{1, -2, 0x0302})
	want := []byte{0x01, 0x00, 0xfe, 0xff, 0x02, 0x03}
	if !bytes.Equal(got, want) {
		t.Fatalf("pcmBytes = %x, want %x", got, want)
	}
}

func TestSpeakerWritesQueuedFramesUntilClosed(t *testing.T) {
	reader, writer := io.Pipe()
	s := &speaker{cmd: exec.Command("ffplay"), stdin: writer, frames: make(chan speakerFrame, speakerQueue), done: make(chan struct{})}
	go s.write(zap.NewNop())
	s.frames <- speakerFrame{pcm: []byte{1, 2, 3, 4}, due: time.Now(), voiced: true}
	got := make([]byte, 4)
	if _, err := io.ReadFull(reader, got); err != nil || !bytes.Equal(got, []byte{1, 2, 3, 4}) {
		t.Fatalf("read %x, %v", got, err)
	}
	s.close()
	if _, err := reader.Read(got); err != io.EOF {
		t.Fatalf("after close read err = %v, want EOF", err)
	}
}

func TestSpeakerStopsAfterAFailedWrite(t *testing.T) {
	reader, writer := io.Pipe()
	_ = reader.Close()
	s := &speaker{cmd: exec.Command("ffplay"), stdin: writer, frames: make(chan speakerFrame, 1), done: make(chan struct{})}
	stopped := make(chan struct{})
	go func() { s.write(zap.NewNop()); close(stopped) }()
	s.frames <- speakerFrame{pcm: []byte{1}, voiced: true}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("write kept going after ffplay went away")
	}
	s.close()
}

func TestPacerDropsABurstAndKeepsRealTime(t *testing.T) {
	var p pacer
	start := time.Unix(1000, 0)
	frame := 20 * time.Millisecond
	admitted := 0
	for i := 0; i < 50; i++ { // a second of backlog, read at once
		if p.admit(start, frame) {
			admitted++
		}
	}
	if want := int(speakerSlack / frame); admitted != want {
		t.Fatalf("burst admitted %d frames, want %d", admitted, want)
	}
	for i := 1; i <= 100; i++ { // then frames in real time
		if !p.admit(start.Add(time.Duration(i)*frame), frame) {
			t.Fatalf("real-time frame %d dropped", i)
		}
	}
}

func TestPacerAllowsNoBacklogAfterAPause(t *testing.T) {
	var p pacer
	start := time.Unix(1000, 0)
	frame := 20 * time.Millisecond
	p.admit(start, frame)
	later := start.Add(5 * time.Second) // Anam sent nothing for 5 s, then a burst
	admitted := 0
	for i := 0; i < 50; i++ {
		if p.admit(later, frame) {
			admitted++
		}
	}
	if want := int(speakerSlack / frame); admitted != want {
		t.Fatalf("burst after a pause admitted %d frames, want %d", admitted, want)
	}
}

func TestSpeakerHandsEachFrameToFfplayWhenItIsDue(t *testing.T) {
	reader, writer := io.Pipe()
	s := &speaker{cmd: exec.Command("ffplay"), stdin: writer, frames: make(chan speakerFrame, speakerQueue), done: make(chan struct{})}
	go s.write(zap.NewNop())
	start := time.Now()
	s.frames <- speakerFrame{pcm: []byte{7, 7}, due: start.Add(150 * time.Millisecond), length: 20 * time.Millisecond, voiced: true}
	got := make([]byte, 2)
	if _, err := io.ReadFull(reader, got); err != nil {
		t.Fatal(err)
	}
	if waited := time.Since(start); waited < 140*time.Millisecond {
		t.Fatalf("frame reached ffplay after %v, before it was due", waited)
	}
	s.close()
}

func TestSpeakerSkipsQuietFramesToCatchUpAShorterHold(t *testing.T) {
	reader, writer := io.Pipe()
	s := &speaker{cmd: exec.Command("ffplay"), stdin: writer, frames: make(chan speakerFrame, speakerQueue), done: make(chan struct{})}
	now := time.Now()
	frame := 100 * time.Millisecond
	// A held word of 3 frames, then the hold shrank: quiet frames due at once, then a voiced one.
	for i, voiced := range []bool{true, true, true, false, false, true} {
		s.frames <- speakerFrame{pcm: []byte{byte(i)}, due: now, length: frame, voiced: voiced}
	}
	go s.write(zap.NewNop())
	var got []byte
	for range 4 {
		b := make([]byte, 1)
		if _, err := io.ReadFull(reader, b); err != nil {
			t.Fatal(err)
		}
		got = append(got, b[0])
	}
	if want := []byte{0, 1, 2, 5}; !bytes.Equal(got, want) {
		t.Fatalf("ffplay got frames %v, want %v: the quiet ones skipped, every voiced one played", got, want)
	}
	s.close()
}

func TestDelayLineFollowsTheTVBetweenWords(t *testing.T) {
	tv, known := 200*time.Millisecond, true
	d := delayLine{tv: func() (time.Duration, bool) { return tv, known }, latency: 40 * time.Millisecond}
	if got := d.at(true); got != 160*time.Millisecond {
		t.Fatalf("first hold = %v, want the TV's 200 ms less 40 ms of latency (a jump)", got)
	}
	tv = 260 * time.Millisecond
	if got := d.at(true); got != 160*time.Millisecond {
		t.Fatalf("hold mid-word = %v, want it kept at 160 ms", got)
	}
	if got := d.at(false); got != 220*time.Millisecond {
		t.Fatalf("hold between words = %v, want 220 ms", got)
	}
	tv = 270 * time.Millisecond
	if got := d.at(false); got != 220*time.Millisecond {
		t.Fatalf("hold after a 10 ms change = %v, want it kept", got)
	}
	tv = 900 * time.Millisecond
	if got := d.at(true); got != 860*time.Millisecond {
		t.Fatalf("hold after a big change mid-word = %v, want 860 ms at once", got)
	}
	known = false
	if got := d.at(false); got != 860*time.Millisecond {
		t.Fatalf("hold with no report = %v, want the last one", got)
	}
	tv, known = 10*time.Second, true
	if got := d.at(false); got != maxSpeakerHold {
		t.Fatalf("hold = %v, want at most %v", got, maxSpeakerHold)
	}
	if got := (&delayLine{}).at(true); got != 0 {
		t.Fatalf("no TV: hold = %v, want 0", got)
	}
}
