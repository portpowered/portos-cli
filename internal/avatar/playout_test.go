package avatar

import (
	"fmt"
	"testing"
	"time"
)

// pcAt is this computer's clock in the tests; the TV's clock runs 5 s ahead.
var pcAt = time.UnixMilli(1_765_000_000_000)

const tvAhead = 5000.0

func tvNTP(pcUnixMS float64) float64 { return pcUnixMS + tvAhead + ntpUnixMS }

func TestPlayoutDelayIsTheTVClockLessThePlayoutTimestamp(t *testing.T) {
	p := &tvPlayout{}
	if _, ok := p.delay(); ok {
		t.Fatal("delay known before any report")
	}
	// The TV read its stats at pc time 10 000 (its clock: 15 000) while drawing a frame sent at 9 880.
	at := float64(pcAt.UnixMilli())
	for i, sent := range []float64{9880, 9870, 9890} {
		now := at + 10000 + float64(i)*250
		p.receive(fmt.Appendf(nil, `{"type":"playout","tvMs":%.0f,"estimatedPlayoutTimestamp":%.0f}`,
			now+tvAhead, tvNTP(at+sent+float64(i)*250)), pcAt)
	}
	if d, ok := p.delay(); !ok || d != 120*time.Millisecond {
		t.Fatalf("delay = %v, %v; want the median, 120 ms", d, ok)
	}
}

func TestPlayoutDelayFallsBackToTheTVsBufferAndDecodeTimes(t *testing.T) {
	p := &tvPlayout{}
	ping := float64(pcAt.UnixMilli())
	p.receive(fmt.Appendf(nil, `{"type":"pong","pong":%.0f,"tvMs":0}`, ping), pcAt.Add(40*time.Millisecond))
	p.receive([]byte(`{"type":"playout","tvMs":1,"jitterBufferDelay":1.0,"jitterBufferEmittedCount":10,"totalDecodeTime":0.1,"framesDecoded":10}`), pcAt)
	if _, ok := p.delay(); ok {
		t.Fatal("delay known from one report: the means need two")
	}
	// 10 more frames: 0.6 s more in the buffer (60 ms each), 0.05 s more decoding (5 ms each).
	p.receive([]byte(`{"type":"playout","tvMs":2,"jitterBufferDelay":1.6,"jitterBufferEmittedCount":20,"totalDecodeTime":0.15,"framesDecoded":20}`), pcAt)
	if d, ok := p.delay(); !ok || d != 85*time.Millisecond {
		t.Fatalf("delay = %v, %v; want 20 ms (half the round trip) + 60 + 5", d, ok)
	}
}

func TestPlayoutIgnoresNonsense(t *testing.T) {
	p := &tvPlayout{}
	for _, msg := range []string{
		`not json`,
		`{"type":"pong"}`,
		`{"type":"playout","tvMs":1000,"estimatedPlayoutTimestamp":0}`,
		`{"type":"playout","tvMs":1000,"estimatedPlayoutTimestamp":5}`,
	} {
		p.receive([]byte(msg), pcAt)
	}
	if d, ok := p.delay(); ok {
		t.Fatalf("delay = %v from nonsense", d)
	}
	if p.rtt != 0 {
		t.Fatalf("rtt = %v from a pong with no ping", p.rtt)
	}
}
