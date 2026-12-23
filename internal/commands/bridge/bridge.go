package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	"github.com/portpowered/portos-cli/internal/commands/capture"
	"github.com/portpowered/portos-cli/internal/commands/held"
	"go.uber.org/zap"
)

// BridgeParams configure Bridge: a short-lived relay (a two-peer SFU) that connects a camera to
// an RTC receiver endpoint, such as a Port OS Desktop computer. The camera's video and microphone
// go to the receiver; the receiver's audio goes to the camera's speaker.
type BridgeParams struct {
	CameraID      string
	SessionDomain string
	Duration      time.Duration
	RelayOnly     bool
	// ReceiverID is the receiver endpoint, reached through Port OS like the camera.
	ReceiverID string
	// LocalReceiver, instead of ReceiverID, is a Port OS Desktop device target on this computer,
	// reached with `portos devices control`. PortosPath is the portos binary (default: on PATH).
	LocalReceiver string
	PortosPath    string
}

// BridgeStats count what the bridge relayed.
type BridgeStats struct {
	VideoPackets   uint64 `json:"videoPackets"`
	CameraAudio    uint64 `json:"cameraAudioPackets"`
	ReceiverAudio  uint64 `json:"receiverAudioPackets"`
	KeyframeAsks   uint64 `json:"keyframeRequests"`
	VideoCodec     string `json:"videoCodec"`
	DurationSecond int    `json:"durationSeconds"`
}

// bridge holds both peers of a running bridge.
type bridge struct {
	r      *capture.Recorder
	params BridgeParams
	logger *zap.Logger
	api    *webrtc.API
	config webrtc.Configuration

	camera   *webrtc.PeerConnection
	receiver *webrtc.PeerConnection

	cameraTalk         *webrtc.TrackLocalStaticRTP // receiver audio, sent to the camera's speaker
	receiverVideoTrack *webrtc.TrackLocalStaticRTP // camera video, sent to the receiver
	receiverAudioTrack *webrtc.TrackLocalStaticRTP // camera audio, sent to the receiver
	videoSender        *webrtc.RTPSender

	cameraVideoTracks, cameraAudioTracks chan *webrtc.TrackRemote
	failed                               chan error

	cameraSession, receiverSession string

	videoPackets, cameraAudio, receiverAudio, keyframeAsks atomic.Uint64
}

// Bridge connects the camera to the receiver and relays media until the duration ends, ctx ends,
// or either side goes away.
func Bridge(ctx context.Context, r *capture.Recorder, params BridgeParams) (BridgeStats, error) {
	if err := params.validate(); err != nil {
		return BridgeStats{}, err
	}
	config, err := r.ICEConfiguration(ctx, params.RelayOnly)
	if err != nil {
		return BridgeStats{}, err
	}
	b := &bridge{
		r: r, params: params, logger: r.Logger.Logger(), api: r.PeerConnectionAPI(ctx), config: config,
		cameraVideoTracks: make(chan *webrtc.TrackRemote, 1), cameraAudioTracks: make(chan *webrtc.TrackRemote, 1), failed: make(chan error, 2),
	}
	defer b.close()
	if err = b.openCamera(); err != nil {
		return BridgeStats{}, err
	}
	defer b.disconnectCamera(ctx)
	if err = b.startCameraSession(ctx); err != nil {
		return BridgeStats{}, err
	}
	video, err := b.awaitCameraVideo(ctx)
	if err != nil {
		return BridgeStats{}, err
	}
	if err = b.openReceiver(video); err != nil {
		return BridgeStats{}, err
	}
	if err = b.startReceiverSession(ctx); err != nil {
		return BridgeStats{}, err
	}
	b.startRelays(ctx, video)
	return b.run(ctx, video)
}

func (p BridgeParams) validate() error {
	if p.CameraID == "" || (p.ReceiverID == "") == (p.LocalReceiver == "") {
		return errors.New("a camera and exactly one receiver (an endpoint or a local target) are required")
	}
	if p.Duration < time.Second {
		return errors.New("the bridge duration must be at least a second")
	}
	return nil
}

// openCamera creates the camera peer: it receives video, and audio both ways.
func (b *bridge) openCamera() error {
	var err error
	if b.camera, err = b.api.NewPeerConnection(b.config); err != nil {
		return fmt.Errorf("create camera peer: %w", err)
	}
	if _, err = b.camera.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		return fmt.Errorf("add camera video: %w", err)
	}
	if b.cameraTalk, err = opusTrack("talkback"); err != nil {
		return fmt.Errorf("create camera talkback track: %w", err)
	}
	talk, err := b.camera.AddTransceiverFromTrack(b.cameraTalk, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendrecv})
	if err != nil {
		return fmt.Errorf("add camera audio: %w", err)
	}
	go drainRTCP(talk.Sender())
	b.camera.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		b.logger.Info("camera track", zap.String("kind", track.Kind().String()), zap.String("codec", track.Codec().MimeType), zap.String("fmtp", track.Codec().SDPFmtpLine))
		if track.Kind() == webrtc.RTPCodecTypeVideo {
			b.cameraVideoTracks <- track
		} else {
			b.cameraAudioTracks <- track
		}
	})
	b.watch("camera", b.camera)
	return nil
}

func opusTrack(id string) (*webrtc.TrackLocalStaticRTP, error) {
	return webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: held.TalkbackClockRate, Channels: held.TalkbackChannels}, id, "portos-bridge")
}

// watch reports the peer's failure, closing or disconnection on b.failed.
func (b *bridge) watch(name string, pc *webrtc.PeerConnection) {
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		b.logger.Info("peer state", zap.String("peer", name), zap.String("state", state.String()))
		if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateClosed || state == webrtc.PeerConnectionStateDisconnected {
			select {
			case b.failed <- fmt.Errorf("the %s connection is %s", name, state):
			default:
			}
		}
	})
}

// startCameraSession sends the camera its offer through Port OS and applies its answer.
func (b *bridge) startCameraSession(ctx context.Context) error {
	offer, err := capture.GatherOffer(ctx, b.camera)
	if err != nil {
		return err
	}
	session := fmt.Sprintf("bridge-camera-%d", time.Now().UnixNano())
	// The camera session outlives the relay by the time it takes to connect both sides.
	lifetime := b.params.Duration + capture.ICEGatherTimeout + capture.FrameWaitTimeout
	response, err := b.r.APIClient.Messages().Send(ctx, capture.SessionRequest(b.params.CameraID, b.params.SessionDomain, session, lifetime, offer))
	if err != nil {
		return fmt.Errorf("send camera initiate session: %w", err)
	}
	b.cameraSession = session
	return b.r.ApplyAnswer(b.camera, response)
}

// disconnectCamera ends the camera session, if one was started.
func (b *bridge) disconnectCamera(ctx context.Context) {
	if b.cameraSession == "" {
		return
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), capture.SessionCleanupTimeout)
	defer cancel()
	if err := b.r.SendDisconnect(cleanup, b.params.CameraID, b.cameraSession); err != nil {
		b.logger.Warn("disconnect camera session", zap.Error(err))
	}
}

func (b *bridge) awaitCameraVideo(ctx context.Context) (*webrtc.TrackRemote, error) {
	select {
	case video := <-b.cameraVideoTracks:
		return video, nil
	case err := <-b.failed:
		return nil, err
	case <-time.After(capture.FrameWaitTimeout):
		return nil, errors.New("the camera sent no video in time")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// openReceiver creates the receiver peer: it sends the camera's video as it is (no transcoding),
// and audio both ways.
func (b *bridge) openReceiver(video *webrtc.TrackRemote) error {
	var err error
	if b.receiver, err = b.api.NewPeerConnection(b.config); err != nil {
		return fmt.Errorf("create receiver peer: %w", err)
	}
	b.watch("receiver", b.receiver)
	if b.receiverVideoTrack, err = webrtc.NewTrackLocalStaticRTP(video.Codec().RTPCodecCapability, "video", "portos-bridge"); err != nil {
		return fmt.Errorf("create receiver video track: %w", err)
	}
	videoTransceiver, err := b.receiver.AddTransceiverFromTrack(b.receiverVideoTrack, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
	if err != nil {
		return fmt.Errorf("add receiver video: %w", err)
	}
	b.videoSender = videoTransceiver.Sender()
	if b.receiverAudioTrack, err = opusTrack("audio"); err != nil {
		return fmt.Errorf("create receiver audio track: %w", err)
	}
	audioTransceiver, err := b.receiver.AddTransceiverFromTrack(b.receiverAudioTrack, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendrecv})
	if err != nil {
		return fmt.Errorf("add receiver audio: %w", err)
	}
	go drainRTCP(audioTransceiver.Sender())
	b.receiver.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Kind() == webrtc.RTPCodecTypeAudio {
			go b.relay(track, b.cameraTalk, &b.receiverAudio)
		}
	})
	return nil
}

// startReceiverSession sends the receiver its offer and applies its answer.
func (b *bridge) startReceiverSession(ctx context.Context) error {
	offer, err := capture.GatherOffer(ctx, b.receiver)
	if err != nil {
		return err
	}
	b.receiverSession = fmt.Sprintf("bridge-receiver-%d", time.Now().UnixNano())
	answer, err := b.answerReceiver(ctx, b.receiverSession, offer)
	if err != nil {
		return err
	}
	if err = b.receiver.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		return fmt.Errorf("apply receiver answer: %w", err)
	}
	return nil
}

// startRelays sends the camera's video and audio to the receiver; the receiver's keyframe requests
// go back to the camera.
func (b *bridge) startRelays(ctx context.Context, video *webrtc.TrackRemote) {
	go b.relay(video, b.receiverVideoTrack, &b.videoPackets)
	go b.forwardKeyframeRequests(b.videoSender, video.SSRC())
	go func() {
		select {
		case track := <-b.cameraAudioTracks:
			b.relay(track, b.receiverAudioTrack, &b.cameraAudio)
		case <-ctx.Done():
		}
	}()
}

// run relays until the duration ends, ctx ends or a peer fails, then reports what was relayed.
func (b *bridge) run(ctx context.Context, video *webrtc.TrackRemote) (BridgeStats, error) {
	b.logger.Info("bridge running", zap.Duration("duration", b.params.Duration))
	started := time.Now()
	timer := time.NewTimer(b.params.Duration)
	defer timer.Stop()
	var err error
	select {
	case <-timer.C:
	case <-ctx.Done():
	case err = <-b.failed:
	}
	stats := BridgeStats{
		VideoPackets: b.videoPackets.Load(), CameraAudio: b.cameraAudio.Load(), ReceiverAudio: b.receiverAudio.Load(),
		KeyframeAsks: b.keyframeAsks.Load(), VideoCodec: video.Codec().MimeType, DurationSecond: int(time.Since(started).Seconds()),
	}
	if b.params.LocalReceiver != "" {
		b.disconnectLocal(b.receiverSession)
	}
	return stats, err
}

// close closes whichever peers were opened, the receiver first.
func (b *bridge) close() {
	if b.receiver != nil {
		_ = b.receiver.Close()
	}
	if b.camera != nil {
		_ = b.camera.Close()
	}
}

// relay copies RTP from a remote track to a local one. TrackLocalStaticRTP rewrites the payload
// type and SSRC for the peer it is bound to.
func (b *bridge) relay(from *webrtc.TrackRemote, to *webrtc.TrackLocalStaticRTP, count *atomic.Uint64) {
	for {
		packet, _, err := from.ReadRTP()
		if err != nil {
			return
		}
		if err = to.WriteRTP(packet); err != nil && !errors.Is(err, io.ErrClosedPipe) {
			return
		}
		count.Add(1)
	}
}

// forwardKeyframeRequests asks the camera for a keyframe whenever the receiver does.
func (b *bridge) forwardKeyframeRequests(sender *webrtc.RTPSender, cameraSSRC webrtc.SSRC) {
	var mu sync.Mutex
	last := time.Time{}
	for {
		packets, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, p := range packets {
			switch p.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				mu.Lock()
				// The camera needs a moment to send one; do not flood it.
				if time.Since(last) > 500*time.Millisecond {
					last = time.Now()
					_ = b.camera.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: uint32(cameraSSRC)}})
					b.keyframeAsks.Add(1)
				}
				mu.Unlock()
			}
		}
	}
}

func drainRTCP(sender *webrtc.RTPSender) {
	for {
		if _, _, err := sender.ReadRTCP(); err != nil {
			return
		}
	}
}

// answerReceiver sends the receiver's offer and returns its SDP answer.
func (b *bridge) answerReceiver(ctx context.Context, sessionID, offer string) (string, error) {
	if b.params.ReceiverID != "" {
		response, err := b.r.APIClient.Messages().Send(ctx, capture.SessionRequest(b.params.ReceiverID, b.params.SessionDomain, sessionID, b.params.Duration+capture.FrameWaitTimeout, offer))
		if err != nil {
			return "", fmt.Errorf("send receiver initiate session: %w", err)
		}
		return capture.ExtractAnswerSDP(response)
	}
	body := map[string]any{
		"sessionId":       sessionID,
		"sessionDomain":   b.params.SessionDomain,
		"sessionDuration": int((b.params.Duration + capture.FrameWaitTimeout).Seconds()),
		"offer":           map[string]any{"format": "SDP", "value": offer},
	}
	out, err := b.portos(ctx, body, "initiate-session-with-offer")
	if err != nil {
		return "", err
	}
	return localAnswerSDP(out)
}

func (b *bridge) disconnectLocal(sessionID string) {
	ctx, cancel := context.WithTimeout(context.Background(), capture.SessionCleanupTimeout)
	defer cancel()
	if _, err := b.portos(ctx, map[string]any{"sessionId": sessionID}, "disconnect-session"); err != nil {
		b.r.Logger.Logger().Debug("disconnect local receiver", zap.Error(err))
	}
}

// portos runs `portos devices control <target> rtc-session <message> --body-file <f> --json`.
func (b *bridge) portos(ctx context.Context, body map[string]any, message string) ([]byte, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "portos-bridge-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "body.json")
	if err = os.WriteFile(file, data, 0o600); err != nil {
		return nil, err
	}
	bin := b.params.PortosPath
	if bin == "" {
		bin = "portos"
	}
	cmd := exec.CommandContext(ctx, bin, "devices", "control", b.params.LocalReceiver, "rtc-session", message, "--body-file", file, "--json")
	var stderr limitedBuffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("portos devices control %s: %w: %s %s", message, err, out, stderr.String())
	}
	return out, nil
}

// localAnswerSDP finds answer.value.sdp in `portos devices control --json` output, wherever the
// response body sits in it.
func localAnswerSDP(out []byte) (string, error) {
	var doc any
	if err := json.Unmarshal(out, &doc); err != nil {
		return "", fmt.Errorf("read portos output: %w", err)
	}
	var find func(v any) string
	find = func(v any) string {
		switch t := v.(type) {
		case map[string]any:
			if answer, ok := t["answer"].(map[string]any); ok {
				if value, ok := answer["value"].(map[string]any); ok {
					if sdp, ok := value["sdp"].(string); ok {
						return sdp
					}
				}
			}
			for _, child := range t {
				if s := find(child); s != "" {
					return s
				}
			}
		case []any:
			for _, child := range t {
				if s := find(child); s != "" {
					return s
				}
			}
		}
		return ""
	}
	if sdp := find(doc); sdp != "" {
		return sdp, nil
	}
	return "", fmt.Errorf("the receiver answered without an SDP answer: %s", out)
}

// limitedBuffer keeps the first 4 KiB written to it.
type limitedBuffer struct{ data []byte }

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := 4096 - len(l.data); room > 0 {
		if len(p) < room {
			room = len(p)
		}
		l.data = append(l.data, p[:room]...)
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string { return string(l.data) }
