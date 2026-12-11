package commands

import (
	"strings"
	"testing"
)

func TestLocalAnswerSDPFindsTheAnswerWhereverTheBodySits(t *testing.T) {
	for name, out := range map[string]string{
		"top level": `{"answer":{"format":"SDP","value":{"sdp":"v=0 answer"}}}`,
		"nested":    `{"route":"live/receiver","response":{"header":{"name":"answer-generated-for-session"},"body":{"answer":{"format":"SDP","value":{"sdp":"v=0 answer"}}}}}`,
		"in a list": `{"responses":[{"body":{}},{"body":{"answer":{"format":"SDP","value":{"sdp":"v=0 answer"}}}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			sdp, err := localAnswerSDP([]byte(out))
			if err != nil || sdp != "v=0 answer" {
				t.Fatalf("got %q, %v; want the answer", sdp, err)
			}
		})
	}
}

func TestLocalAnswerSDPRefusesOutputWithoutAnAnswer(t *testing.T) {
	for name, out := range map[string]string{
		"not json":     `portos: no such device`,
		"no answer":    `{"body":{"items":[]}}`,
		"answer shape": `{"answer":{"format":"SDP","value":"v=0 as a string"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if sdp, err := localAnswerSDP([]byte(out)); err == nil {
				t.Fatalf("got %q, want an error", sdp)
			}
		})
	}
}

func TestLimitedBufferKeepsTheFirst4KiB(t *testing.T) {
	var b limitedBuffer
	chunk := []byte(strings.Repeat("x", 3000))
	for range 3 {
		if n, err := b.Write(chunk); n != len(chunk) || err != nil {
			t.Fatalf("Write returned %d, %v; want the whole chunk taken", n, err)
		}
	}
	if len(b.String()) != 4096 {
		t.Fatalf("kept %d bytes, want 4096", len(b.String()))
	}
}
