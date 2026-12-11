package avatar

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/portpowered/portos-cli/internal/anam"
	"go.uber.org/zap"
)

const (
	// anamAnswerTimeout bounds the wait from the offer to Anam's answer.
	anamAnswerTimeout = 10 * time.Second
	// candidateQuiet is how long no new candidate must arrive after the answer before the answer
	// is complete; Anam trickles its one host candidate with the answer, about 80 ms apart.
	candidateQuiet = 300 * time.Millisecond
	// candidateWait caps the wait for candidates after the answer.
	candidateWait = 3 * time.Second
	// viewerDataTimeout bounds one send-viewing-data request (an interrupt).
	viewerDataTimeout = 5 * time.Second
)

// openDirect starts the avatar session with the TV as Anam's peer: the TV makes the offer, Anam
// answers through the signalling socket, and the avatar's media goes from Anam to the TV without
// passing through this machine. It returns once Anam reports the session ready.
func openDirect(ctx context.Context, p Params, failed chan error) (*anamPeer, error) {
	engine, err := startEngine(ctx, p)
	if err != nil {
		return nil, err
	}
	a := &anamPeer{sessionID: engine.SessionID, ready: make(chan struct{}), record: p.Record}
	answers := newAnswerCollector()
	signal, err := anam.Dial(ctx, engine, anam.Events{
		Answer:    answers.answer,
		Candidate: answers.candidate,
		SessionReady: func() {
			p.Logger.Info("anam session ready")
			a.record.Mark("anam.signal", "session-ready")
			a.readyOnce.Do(func() { close(a.ready) })
		},
		Warning: func(text string) { p.Logger.Warn("anam warning", zap.String("warning", text)) },
		Ended:   func(reason string) { report(failed, "anam: %s", reason) },
	})
	if err != nil {
		return nil, err
	}
	a.signal = signal
	viewID := newViewID()
	a.stopView = func() { stopView(p, viewID) }
	if err = a.connectTV(ctx, p, viewID, answers, failed); err != nil {
		a.close()
		return nil, err
	}
	a.send = func(message []byte) {
		go func() {
			sendCtx, cancel := context.WithTimeout(context.Background(), viewerDataTimeout)
			defer cancel()
			if err := p.TV.SendData(sendCtx, viewID, anam.SessionDataChannelLabel, string(message)); err != nil {
				p.Logger.Warn("send the interrupt to the tv", zap.Error(err))
			}
		}()
	}
	return a, nil
}

// connectTV asks the TV for its offer, passes it to Anam, completes the view with Anam's folded
// answer and waits for Anam's sessionready.
func (a *anamPeer) connectTV(ctx context.Context, p Params, viewID string, answers *answerCollector, failed chan error) error {
	channels := []DataChannel{{Label: anam.SessionDataChannelLabel, ID: anam.SessionDataChannelID}}
	offer, err := p.TV.RequestOffer(ctx, viewID, p.Duration+time.Minute, channels)
	if err != nil {
		return fmt.Errorf("ask the tv for its offer: %w", err)
	}
	if err = a.signal.Offer(offer); err != nil {
		return fmt.Errorf("send the tv's offer to anam: %w", err)
	}
	answer, err := answers.wait(ctx, anamAnswerTimeout)
	if err != nil {
		return err
	}
	a.videoCodec = videoCodec(answer)
	if err = p.TV.Answer(ctx, viewID, answer); err != nil {
		return fmt.Errorf("give the tv anam's answer: %w", err)
	}
	select {
	case <-a.ready:
		return nil
	case err = <-failed:
		return err
	case <-time.After(anamConnectTimeout):
		return errors.New("the TV and Anam did not connect in time")
	case <-ctx.Done():
		return ctx.Err()
	}
}

// answerCollector holds Anam's answer and the candidates it trickles. Anam's engine is ICE-lite:
// its answer has no candidates and its one host candidate arrives on the socket beside it, so a
// peer that takes one full answer (the TV's rtc-viewer) needs them folded in.
type answerCollector struct {
	mu         sync.Mutex
	sdp        string
	candidates []string
	changed    chan struct{}
}

func newAnswerCollector() *answerCollector {
	return &answerCollector{changed: make(chan struct{}, 1)}
}

func (c *answerCollector) answer(sdp string) {
	c.mu.Lock()
	c.sdp = sdp
	c.mu.Unlock()
	c.notify()
}

func (c *answerCollector) candidate(candidate anam.Candidate) {
	if strings.TrimSpace(candidate.Candidate) == "" {
		return // an end-of-candidates marker
	}
	c.mu.Lock()
	c.candidates = append(c.candidates, candidate.Candidate)
	c.mu.Unlock()
	c.notify()
}

func (c *answerCollector) notify() {
	select {
	case c.changed <- struct{}{}:
	default:
	}
}

// wait returns the folded answer: it waits up to timeout for the answer, then until no candidate
// arrived for candidateQuiet (candidateWait at most), and refuses an answer with no candidate.
func (c *answerCollector) wait(ctx context.Context, timeout time.Duration) (string, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for !c.answered() {
		select {
		case <-c.changed:
		case <-deadline.C:
			return "", errors.New("anam sent no answer in time")
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	limit := time.NewTimer(candidateWait)
	defer limit.Stop()
	for {
		quiet := time.NewTimer(candidateQuiet)
		select {
		case <-c.changed:
			quiet.Stop()
			continue
		case <-quiet.C:
		case <-limit.C:
			quiet.Stop()
		case <-ctx.Done():
			quiet.Stop()
			return "", ctx.Err()
		}
		break
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.candidates) == 0 && !strings.Contains(c.sdp, "a=candidate:") {
		return "", errors.New("anam sent no ICE candidate with its answer")
	}
	return foldCandidates(c.sdp, c.candidates), nil
}

func (c *answerCollector) answered() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sdp != ""
}

// foldCandidates adds the candidates and end-of-candidates to every media section of sdp. With
// BUNDLE every section shares one transport, so each gets the same candidates.
func foldCandidates(sdp string, candidates []string) string {
	newline := "\r\n"
	if !strings.Contains(sdp, "\r\n") {
		newline = "\n"
	}
	lines := strings.Split(strings.TrimRight(sdp, "\r\n"), newline)
	attributes := make([]string, 0, len(candidates)+1)
	for _, candidate := range candidates {
		attributes = append(attributes, "a="+strings.TrimPrefix(strings.TrimSpace(candidate), "a="))
	}
	attributes = append(attributes, "a=end-of-candidates")
	out := make([]string, 0, len(lines)+4*len(attributes))
	inMedia := false
	for _, line := range lines {
		if strings.HasPrefix(line, "m=") {
			if inMedia {
				out = append(out, attributes...)
			}
			inMedia = true
		}
		if line == "a=end-of-candidates" {
			continue
		}
		out = append(out, line)
	}
	if inMedia {
		out = append(out, attributes...)
	}
	return strings.Join(out, newline) + newline
}

// videoCodec names the first video codec an SDP lists, such as video/H264, for the run's stats.
func videoCodec(sdp string) string {
	var payload string
	for _, line := range strings.Split(sdp, "\n") {
		line = strings.TrimSpace(line)
		if fields := strings.Fields(line); payload == "" && strings.HasPrefix(line, "m=video ") && len(fields) > 3 {
			payload = fields[3]
			continue
		}
		if payload != "" && strings.HasPrefix(line, "a=rtpmap:"+payload+" ") {
			name, _, _ := strings.Cut(strings.Fields(line)[1], "/")
			return "video/" + name
		}
	}
	return ""
}

func newViewID() string { return fmt.Sprintf("avatar-%d", time.Now().UnixNano()) }

func stopView(p Params, viewID string) {
	ctx, cancel := context.WithTimeout(context.Background(), tvStopTimeout)
	defer cancel()
	if err := p.TV.Stop(ctx, viewID); err != nil {
		p.Logger.Warn("stop the tv view", zap.Error(err))
	}
}
