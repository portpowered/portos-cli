package avatar

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v4"
	"github.com/portpowered/portos-cli/internal/anam"
	"github.com/portpowered/portos-cli/internal/timeline"
	"go.uber.org/zap"
)

// anamConnectTimeout bounds the wait from the offer to the avatar's first video track.
const anamConnectTimeout = 30 * time.Second

// anamPeer is the avatar session: Anam's signalling socket, and either this machine's WebRTC peer
// to Anam's engine (forwarding, which only receives the avatar's video and audio for the TV peer)
// or none, when the TV is Anam's peer (direct).
type anamPeer struct {
	pc        *webrtc.PeerConnection
	signal    *anam.Signalling
	sessionID string
	channel   *webrtc.DataChannel
	video     *webrtc.TrackRemote
	audio     chan *webrtc.TrackRemote
	ready     chan struct{}
	readyOnce sync.Once
	// videoCodec is the negotiated video codec when no local peer receives the video.
	videoCodec string
	// send carries an interrupt to Anam's session channel when the TV holds it.
	send func(message []byte)
	// stopView ends the TV's view when the TV is Anam's peer.
	stopView func()
	record   *timeline.Recorder
}

// openAnam starts the avatar session and returns once its video track arrived.
func openAnam(ctx context.Context, p Params, failed chan error) (*anamPeer, error) {
	engine, err := startEngine(ctx, p)
	if err != nil {
		return nil, err
	}
	a := &anamPeer{sessionID: engine.SessionID, audio: make(chan *webrtc.TrackRemote, 1), ready: make(chan struct{}), record: p.Record}
	if err = a.openPeer(engine, p.Logger, failed); err != nil {
		return nil, err
	}
	videos := make(chan *webrtc.TrackRemote, 1)
	a.pc.OnTrack(func(track *webrtc.TrackRemote, receiver *webrtc.RTPReceiver) {
		p.Logger.Info("anam track", zap.String("kind", track.Kind().String()), zap.String("codec", track.Codec().MimeType))
		if p.Record != nil {
			go recordSenderReports(receiver, track.Kind().String(), p.Record)
		}
		if track.Kind() == webrtc.RTPCodecTypeVideo {
			videos <- track
		} else {
			a.audio <- track
		}
	})
	if err = a.signalOffer(ctx, engine, p.Logger, failed); err != nil {
		a.close()
		return nil, err
	}
	select {
	case a.video = <-videos:
		return a, nil
	case err = <-failed:
	case <-time.After(anamConnectTimeout):
		err = errors.New("the Anam avatar sent no video in time")
	case <-ctx.Done():
		err = ctx.Err()
	}
	a.close()
	return nil, err
}

// startEngine asks Anam for a session token and starts the avatar's engine.
func startEngine(ctx context.Context, p Params) (anam.Engine, error) {
	token, err := p.Anam.SessionToken(ctx, p.Persona)
	if err != nil {
		return anam.Engine{}, err
	}
	return p.Anam.StartEngine(ctx, token)
}

func (a *anamPeer) openPeer(engine anam.Engine, logger *zap.Logger, failed chan error) error {
	api, err := anamAPI()
	if err != nil {
		return err
	}
	config := webrtc.Configuration{ICEServers: make([]webrtc.ICEServer, 0, len(engine.ICEServers))}
	for _, s := range engine.ICEServers {
		config.ICEServers = append(config.ICEServers, webrtc.ICEServer{URLs: s.URLs, Username: s.Username, Credential: s.Credential})
	}
	if engine.ICETransportPolicy == "relay" {
		config.ICETransportPolicy = webrtc.ICETransportPolicyRelay
	}
	if a.pc, err = api.NewPeerConnection(config); err != nil {
		return fmt.Errorf("create anam peer: %w", err)
	}
	watch("anam", a.pc, a.record, logger, failed)
	negotiated := uint16(anam.SessionDataChannelID)
	yes := true
	ordered := true
	if a.channel, err = a.pc.CreateDataChannel(anam.SessionDataChannelLabel, &webrtc.DataChannelInit{Ordered: &ordered, Negotiated: &yes, ID: &negotiated}); err != nil {
		return fmt.Errorf("create anam session channel: %w", err)
	}
	recv := webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}
	if _, err = a.pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, recv); err != nil {
		return fmt.Errorf("add anam video: %w", err)
	}
	if _, err = a.pc.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, recv); err != nil {
		return fmt.Errorf("add anam audio: %w", err)
	}
	return nil
}

// signalOffer opens the signalling socket, trickles the offer and its candidates, and applies the
// answer and the engine's candidates (held until the answer is set).
func (a *anamPeer) signalOffer(ctx context.Context, engine anam.Engine, logger *zap.Logger, failed chan error) error {
	var mu sync.Mutex
	var pending []webrtc.ICECandidateInit
	answered := false
	events := anam.Events{
		Answer: func(sdp string) {
			mu.Lock()
			defer mu.Unlock()
			if err := a.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: sdp}); err != nil {
				report(failed, "apply the anam answer: %w", err)
				return
			}
			answered = true
			for _, c := range pending {
				_ = a.pc.AddICECandidate(c)
			}
			pending = nil
		},
		Candidate: func(c anam.Candidate) {
			init := webrtc.ICECandidateInit{Candidate: c.Candidate, SDPMid: c.SDPMid, SDPMLineIndex: c.SDPMLineIndex, UsernameFragment: c.UsernameFragment}
			mu.Lock()
			defer mu.Unlock()
			if !answered {
				pending = append(pending, init)
				return
			}
			_ = a.pc.AddICECandidate(init)
		},
		SessionReady: func() {
			logger.Info("anam session ready")
			a.record.Mark("anam.signal", "session-ready")
			a.readyOnce.Do(func() { close(a.ready) })
		},
		Warning: func(text string) { logger.Warn("anam warning", zap.String("warning", text)) },
		Ended:   func(reason string) { report(failed, "anam: %s", reason) },
	}
	signal, err := anam.Dial(ctx, engine, events)
	if err != nil {
		return err
	}
	a.signal = signal
	a.pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		j := c.ToJSON()
		_ = signal.Candidate(anam.Candidate{Candidate: j.Candidate, SDPMid: j.SDPMid, SDPMLineIndex: j.SDPMLineIndex, UsernameFragment: j.UsernameFragment})
	})
	offer, err := a.pc.CreateOffer(nil)
	if err != nil {
		return fmt.Errorf("create anam offer: %w", err)
	}
	if err = a.pc.SetLocalDescription(offer); err != nil {
		return fmt.Errorf("set anam offer: %w", err)
	}
	return signal.Offer(offer.SDP)
}

// interrupt stops the avatar mid-sentence, through the session channel this machine or the TV holds.
func (a *anamPeer) interrupt() {
	message := anam.InterruptMessage(a.sessionID, time.Now())
	a.record.Mark("anam.signal", "interrupt")
	switch {
	case a.send != nil:
		a.send(message)
	case a.channel != nil && a.channel.ReadyState() == webrtc.DataChannelStateOpen:
		_ = a.channel.Send(message)
	}
}

// codec is the avatar's video codec, such as video/H264.
func (a *anamPeer) codec() string {
	if a.video != nil {
		return a.video.Codec().MimeType
	}
	return a.videoCodec
}

func (a *anamPeer) close() {
	if a.stopView != nil {
		a.stopView()
	}
	if a.signal != nil {
		a.signal.Close()
	}
	if a.pc != nil {
		_ = a.pc.Close()
	}
}

// anamAPI prefers H264 for the avatar's video, which TVs decode in hardware, then VP8.
func anamAPI() (*webrtc.API, error) {
	m := &webrtc.MediaEngine{}
	feedback := []webrtc.RTCPFeedback{{Type: "goog-remb"}, {Type: "ccm", Parameter: "fir"}, {Type: "nack"}, {Type: "nack", Parameter: "pli"}}
	videos := []webrtc.RTPCodecParameters{
		{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f", RTCPFeedback: feedback}, PayloadType: 102},
		{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f", RTCPFeedback: feedback}, PayloadType: 104},
		{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=640032", RTCPFeedback: feedback}, PayloadType: 112},
		{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000, RTCPFeedback: feedback}, PayloadType: 96},
	}
	for _, codec := range videos {
		if err := m.RegisterCodec(codec, webrtc.RTPCodecTypeVideo); err != nil {
			return nil, err
		}
	}
	opus := webrtc.RTPCodecParameters{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: "minptime=10;useinbandfec=1"}, PayloadType: 111}
	if err := m.RegisterCodec(opus, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	registry := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, registry); err != nil {
		return nil, err
	}
	return webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(registry)), nil
}
