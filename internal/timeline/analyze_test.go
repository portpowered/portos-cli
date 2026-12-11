package timeline

import (
	"math"
	"testing"
	"time"
)

func TestEnvelopeSpreadsEachLevelOverTheTimeBeforeIt(t *testing.T) {
	r, advance := openFake(t)
	audio := r.Audio("voice", 1000)
	advance(40 * time.Millisecond)
	audio.Write(bytes16(20, 1000)) // covers 20-40 ms: bins 2 and 3
	advance(60 * time.Millisecond)
	env := load(t, r).Envelope("voice")
	for b, v := range env {
		want := 0.0
		if b == 2 || b == 3 {
			want = 1000
		}
		if math.Abs(v-want) > 1e-6 {
			t.Fatalf("bin %d = %v, want %v (envelope %v)", b, v, want, env)
		}
	}
}

func TestVoicedJoinsShortGapsAndDropsShortSpans(t *testing.T) {
	env := make([]float64, 100)
	fill := func(from, to int) {
		for b := from; b < to; b++ {
			env[b] = 100
		}
	}
	fill(10, 20) // 100-200 ms
	fill(22, 30) // a 20 ms gap: joined
	fill(60, 61) // 10 ms: too short
	fill(80, 95) // 800-950 ms
	got := Voiced(env, 50, 30, 50)
	want := []Span{{100, 300}, {800, 950}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("Voiced = %v, want %v", got, want)
	}
	if Total(got) != 350 {
		t.Fatalf("Total = %v", Total(got))
	}
}

func TestLagFindsHowFarOneEnvelopeTrailsAnother(t *testing.T) {
	a := make([]float64, 400)
	for i := range a {
		a[i] = 30 + 1000*math.Abs(math.Sin(float64(i)/7)*math.Sin(float64(i)/23))
	}
	b := make([]float64, len(a))
	copy(b[7:], a) // b is a, 70 ms later
	lag, corr := Lag(a, b, 30, 300)
	if lag != 70 || corr < 0.99 {
		t.Fatalf("Lag = %v ms (match %.2f), want 70 ms", lag, corr)
	}
	if lag, corr = Lag(b, a, 30, 300); lag != -70 {
		t.Fatalf("reversed Lag = %v ms (match %.2f), want -70 ms", lag, corr)
	}
	if lag, corr = Lag(a, make([]float64, len(a)), 30, 300); lag != 0 || corr != 0 {
		t.Fatalf("Lag against silence = %v, %v; want no match", lag, corr)
	}
}

func TestMedian(t *testing.T) {
	if m := Median([]float64{5, 1, 3}); m != 3 {
		t.Fatalf("odd median %v", m)
	}
	if m := Median([]float64{4, 1, 3, 2}); m != 2.5 {
		t.Fatalf("even median %v", m)
	}
	if !math.IsNaN(Median(nil)) {
		t.Fatal("the median of nothing should be NaN")
	}
}

func TestFindMouthPicksTheCellsMovingWithTheVoice(t *testing.T) {
	const frames, frameMS = 300, 40.0
	sound := make([]float64, frames*int(frameMS/Bin))
	for b := range sound {
		// syllables: a loudness that rises and falls about four times a second
		sound[b] = 30 + 3000*math.Pow(math.Sin(float64(b)*Bin/1000*math.Pi*4), 2)*(1+math.Sin(float64(b)/37))
	}
	pic := &Picture{}
	change := LoudnessChange(sound, 30)
	const lagFrames = 2 // the mouth moves 80 ms after the sound
	for f := range frames {
		pic.Times = append(pic.Times, float64(f)*frameMS)
		cells := make([]float64, Grid*Grid)
		for c := range cells {
			cells[c] = math.Mod(float64(c*f), 3) // still noise
		}
		if src := (f - lagFrames) * int(frameMS/Bin); src >= 0 {
			for _, c := range []int{77, 78, 89, 90} {
				cells[c] = change[src] * 10
			}
		}
		pic.Change = append(pic.Change, cells)
	}
	mouth := pic.FindMouth(sound, 30, 500)
	if math.Abs(mouth.LagMS-80) > 20 || mouth.Corr < 0.5 {
		t.Fatalf("mouth lag %v ms (match %.2f), want about 80 ms", mouth.LagMS, mouth.Corr)
	}
	found := map[int]bool{}
	for _, c := range mouth.Cells {
		found[c] = true
	}
	for _, c := range []int{77, 78, 89, 90} {
		if !found[c] {
			t.Fatalf("mouth cells %v miss cell %d", mouth.Cells, c)
		}
	}
}
