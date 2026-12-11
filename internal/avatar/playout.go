package avatar

import (
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/portpowered/portos-cli/internal/timeline"
	"go.uber.org/zap"
)

const (
	// playoutChannel is the data channel on which the TV app (0.13.0 or later) says when it draws
	// the video: it answers pings and sends a playout report about every 250 ms.
	playoutChannel = "playout"
	streamPlayout  = "tv.playout"
	playoutPing    = time.Second
	// playoutWindow is how many recent reports (about 2 s) the TV's delay is the median of.
	playoutWindow = 8
	// ntpUnixMS is the NTP epoch (1900) to the Unix epoch (1970), in ms.
	ntpUnixMS = 2208988800000.0
	// maxTVDelayMS bounds a believable TV video delay; a report outside it is a clock mix-up.
	maxTVDelayMS = 3000.0
)

// tvPlayout learns how long the TV takes from receiving the avatar's video to drawing it, so
// audio played on this computer can wait for the matching picture.
//
// The TV's estimatedPlayoutTimestamp is the NTP time of the frame on screen in the TV's own
// clock: libwebrtc maps the frame's RTP time to this computer's clock with our RTCP sender
// reports, then to the TV's clock with its clock-offset estimate. The TV's wall clock when it
// read the stats (tvMs) less that time is the TV's delay. When the TV gives no such timestamp,
// the delay is estimated as half the round trip plus the jitter buffer's and the decoder's mean
// delays since the last report.
type tvPlayout struct {
	record *timeline.Recorder
	now    func() time.Time

	mu     sync.Mutex
	rtt    float64 // ms, smoothed; 0 before the first pong
	delays []float64
	last   playoutMessage
}

// playoutMessage is a pong or a playout report from the TV app (numbers as libwebrtc names them).
type playoutMessage struct {
	Type                      string   `json:"type"`
	Pong                      *float64 `json:"pong"`
	TVMs                      float64  `json:"tvMs"`
	EstimatedPlayoutTimestamp *float64 `json:"estimatedPlayoutTimestamp"`
	JitterBufferDelay         float64  `json:"jitterBufferDelay"`        // s, summed over emitted frames
	JitterBufferEmittedCount  float64  `json:"jitterBufferEmittedCount"` //
	TotalDecodeTime           float64  `json:"totalDecodeTime"`          // s, summed over decoded frames
	FramesDecoded             float64  `json:"framesDecoded"`
	FramesDropped             float64  `json:"framesDropped"`
}

// openPlayout adds the playout channel to pc (before the offer) and listens on it.
func openPlayout(pc *webrtc.PeerConnection, record *timeline.Recorder, logger *zap.Logger) (*tvPlayout, error) {
	ordered, retransmits := false, uint16(0)
	channel, err := pc.CreateDataChannel(playoutChannel, &webrtc.DataChannelInit{Ordered: &ordered, MaxRetransmits: &retransmits})
	if err != nil {
		return nil, fmt.Errorf("create the tv playout channel: %w", err)
	}
	p := &tvPlayout{record: record, now: time.Now}
	closed := make(chan struct{})
	channel.OnClose(func() { close(closed) })
	channel.OnOpen(func() {
		record.Mark(streamPlayout, "open")
		go p.ping(channel, closed, logger)
	})
	channel.OnMessage(func(msg webrtc.DataChannelMessage) { p.receive(msg.Data, p.now()) })
	return p, nil
}

func (p *tvPlayout) ping(channel *webrtc.DataChannel, closed <-chan struct{}, logger *zap.Logger) {
	ticker := time.NewTicker(playoutPing)
	defer ticker.Stop()
	for {
		if err := channel.SendText(fmt.Sprintf(`{"ping":%.3f}`, unixMS(p.now()))); err != nil {
			logger.Debug("ping the tv", zap.Error(err))
		}
		select {
		case <-ticker.C:
		case <-closed:
			return
		}
	}
}

func unixMS(t time.Time) float64 { return float64(t.UnixMicro()) / 1000 }

// receive takes one message from the TV that arrived at.
func (p *tvPlayout) receive(data []byte, at time.Time) {
	var m playoutMessage
	if json.Unmarshal(data, &m) != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case m.Type == "pong" && m.Pong != nil:
		rtt := unixMS(at) - *m.Pong
		if rtt < 0 || rtt > maxTVDelayMS {
			return
		}
		if p.rtt == 0 {
			p.rtt = rtt
		} else {
			p.rtt = (3*p.rtt + rtt) / 4
		}
		// offset: the TV's clock less this computer's, if the pong took half the round trip.
		p.record.MarkAt(at, streamPlayout, "pong", "rtt_ms", rtt, "offset_ms", m.TVMs-(*m.Pong+rtt/2))
	case m.Type == "playout":
		p.report(m, at)
	}
}

// report takes a playout report; p.mu is held.
func (p *tvPlayout) report(m playoutMessage, at time.Time) {
	fields := []any{}
	estimate, estimated := p.estimate(m)
	if estimated {
		fields = append(fields, "estimate_ms", estimate)
	}
	delay, via := estimate, "estimate"
	if e := m.EstimatedPlayoutTimestamp; e != nil && *e > 0 {
		played := m.TVMs - (*e - ntpUnixMS)
		fields = append(fields, "playout_ms", played)
		if played >= 0 && played <= maxTVDelayMS {
			delay, via = played, "playout timestamp"
		}
	}
	p.last = m
	if via == "estimate" && !estimated {
		p.record.MarkAt(at, streamPlayout, "report", fields...)
		return
	}
	p.delays = append(p.delays, delay)
	if len(p.delays) > playoutWindow {
		p.delays = p.delays[1:]
	}
	p.record.MarkAt(at, streamPlayout, "report", append(fields, "delay_ms", delay, "via", via, "dropped", m.FramesDropped)...)
}

// estimate is half the round trip plus the mean jitter-buffer and decode delays since the last
// report, in ms; p.mu is held.
func (p *tvPlayout) estimate(m playoutMessage) (float64, bool) {
	emitted := m.JitterBufferEmittedCount - p.last.JitterBufferEmittedCount
	decoded := m.FramesDecoded - p.last.FramesDecoded
	if p.rtt == 0 || emitted <= 0 || decoded <= 0 || p.last.Type == "" {
		return 0, false
	}
	buffer := (m.JitterBufferDelay - p.last.JitterBufferDelay) * 1000 / emitted
	decode := (m.TotalDecodeTime - p.last.TotalDecodeTime) * 1000 / decoded
	return p.rtt/2 + buffer + decode, true
}

// delay is the TV's video delay now (the median of the recent reports), and whether it is known.
func (p *tvPlayout) delay() (time.Duration, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.delays) == 0 {
		return 0, false
	}
	return time.Duration(timeline.Median(p.delays) * float64(time.Millisecond)), true
}
