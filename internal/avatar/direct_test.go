package avatar

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/portpowered/portos-cli/internal/anam"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// anamAnswer is the shape of Anam's ICE-lite answer: two bundled sections and no candidates.
const anamAnswer = "v=0\r\no=- 1 2 IN IP4 0.0.0.0\r\ns=-\r\nt=0 0\r\na=ice-lite\r\na=group:BUNDLE 0 1\r\n" +
	"m=video 9 UDP/TLS/RTP/SAVPF 102 96\r\nc=IN IP4 0.0.0.0\r\na=mid:0\r\na=rtpmap:102 H264/90000\r\na=rtpmap:96 VP8/90000\r\na=sendonly\r\n" +
	"m=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\nc=IN IP4 0.0.0.0\r\na=mid:1\r\na=end-of-candidates\r\n"

const hostCandidate = "candidate:1 1 udp 2130706431 203.0.113.7 3478 typ host"

func TestFoldCandidatesAddsThemToEveryMediaSection(t *testing.T) {
	folded := foldCandidates(anamAnswer, []string{hostCandidate})

	sections := strings.Split(folded, "m=")[1:]
	require.Len(t, sections, 2)
	for _, section := range sections {
		assert.Equal(t, 1, strings.Count(section, "a="+hostCandidate+"\r\n"))
		assert.Equal(t, 1, strings.Count(section, "a=end-of-candidates\r\n"), "an old marker is replaced, not repeated")
		assert.True(t, strings.HasSuffix(section, "a=end-of-candidates\r\n"))
	}
	assert.True(t, strings.HasPrefix(folded, "v=0\r\n"))
	assert.NotContains(t, strings.Split(folded, "m=")[0], "a=candidate", "the session section gets none")
}

func TestFoldCandidatesKeepsBareNewlinesAndAcceptsAnAttributePrefix(t *testing.T) {
	folded := foldCandidates("v=0\nm=audio 9 RTP 111\na=mid:0\n", []string{"a=" + hostCandidate})
	assert.Equal(t, "v=0\nm=audio 9 RTP 111\na=mid:0\na="+hostCandidate+"\na=end-of-candidates\n", folded)
}

func TestAnswerCollectorWaitsForTheTrickledCandidate(t *testing.T) {
	c := newAnswerCollector()
	go func() {
		c.answer(anamAnswer)
		time.Sleep(80 * time.Millisecond)
		c.candidate(anam.Candidate{Candidate: hostCandidate})
		c.candidate(anam.Candidate{}) // end of candidates
	}()
	folded, err := c.wait(context.Background(), time.Second)
	require.NoError(t, err)
	assert.Equal(t, 2, strings.Count(folded, "a="+hostCandidate))
}

func TestAnswerCollectorKeepsCandidatesThatCameFirst(t *testing.T) {
	c := newAnswerCollector()
	c.candidate(anam.Candidate{Candidate: hostCandidate})
	c.answer(anamAnswer)
	folded, err := c.wait(context.Background(), time.Second)
	require.NoError(t, err)
	assert.Contains(t, folded, "a="+hostCandidate)
}

func TestAnswerCollectorRefusesNoAnswerOrNoCandidate(t *testing.T) {
	_, err := newAnswerCollector().wait(context.Background(), 20*time.Millisecond)
	require.ErrorContains(t, err, "no answer")

	c := newAnswerCollector()
	c.answer(anamAnswer)
	_, err = c.wait(context.Background(), time.Second)
	require.ErrorContains(t, err, "no ICE candidate")
}

func TestVideoCodecNamesTheFirstVideoPayload(t *testing.T) {
	assert.Equal(t, "video/H264", videoCodec(anamAnswer))
	assert.Equal(t, "video/VP8", videoCodec("m=video 9 RTP 96 102\r\na=rtpmap:102 H264/90000\r\na=rtpmap:96 VP8/90000\r\n"))
	assert.Empty(t, videoCodec("m=audio 9 RTP 111\r\n"))
}

func TestInterruptGoesThroughTheTVWhenItHoldsTheChannel(t *testing.T) {
	sent := make(chan []byte, 1)
	a := &anamPeer{sessionID: "session-1", send: func(message []byte) { sent <- message }}
	a.interrupt()
	assert.Contains(t, string(<-sent), `"message_type":"interrupt"`)
}
