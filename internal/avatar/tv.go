package avatar

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"github.com/pion/opus"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"github.com/portpowered/portos-cli/internal/anam"
	"github.com/portpowered/portos-cli/internal/timeline"
)

const (
	tvGatherTimeout = 30 * time.Second
	tvStopTimeout   = 5 * time.Second
	// keyframeGap keeps the TV's keyframe requests from flooding Anam.
	keyframeGap = 500 * time.Millisecond
)

// tvPeer sends the avatar's video and audio to the TV as they arrive from Anam (no transcoding).
// With a speaker the audio plays on this computer instead, and the TV gets only the video; the
// speaker holds each sound until the TV draws the matching picture, as the TV reports on its
// playout channel.
type tvPeer struct {
	pc      *webrtc.PeerConnection
	viewID  string
	video   *webrtc.TrackLocalStaticRTP
	audio   *webrtc.TrackLocalStaticRTP
	speaker *speaker
	// playout says when the TV draws the video, so the speaker waits for it (local audio only).
	playout *tvPlayout
}

func openTV(ctx context.Context, p Params, avatar *anamPeer, count *counters, failed chan error) (*tvPeer, error) {
	pc, err := p.TVAPI.NewPeerConnection(p.TVConfig)
	if err != nil {
		return nil, fmt.Errorf("create tv peer: %w", err)
	}
	t := &tvPeer{pc: pc, viewID: newViewID()}
	watch("tv", pc, p.Record, p.Logger, failed)
	if p.LocalAudio {
		if t.speaker, err = startSpeaker(ctx, p.Record, p.SpeakerLatency, p.Logger); err != nil {
			_ = pc.Close()
			return nil, err
		}
		if t.playout, err = openPlayout(pc, p.Record, p.Logger); err != nil {
			t.closeSpeaker()
			_ = pc.Close()
			return nil, err
		}
		t.speaker.hold.tv = t.playout.delay
	}
	if err = t.addTracks(avatar); err != nil {
		t.closeSpeaker()
		_ = pc.Close()
		return nil, err
	}
	offer, err := gather(ctx, pc)
	if err != nil {
		t.closeSpeaker()
		_ = pc.Close()
		return nil, err
	}
	p.Record.Mark("tv", "offer sent")
	answer, err := p.TV.Show(ctx, t.viewID, offer, p.Duration+time.Minute)
	p.Record.Mark("tv", "answered")
	if err != nil {
		t.closeSpeaker()
		_ = pc.Close()
		return nil, fmt.Errorf("show the avatar on the tv: %w", err)
	}
	if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		t.close(p)
		return nil, fmt.Errorf("apply the tv answer: %w", err)
	}
	video := p.Record.Video("anam.video")
	go relay(avatar.video, t.video, &count.video, func(packet *rtp.Packet) { video.WriteRTP(packet) })
	go func() {
		select {
		case track := <-avatar.audio:
			if t.speaker != nil {
				t.speaker.play(track, count, p.Record.Audio("anam.audio", speakerRate), p.Logger)
				return
			}
			relay(track, t.audio, &count.avatarAudio, voiceMeter(&count.avatarVoiced, p.Record.Audio("anam.audio", anam.AudioSampleRate)))
		case <-ctx.Done():
		}
	}()
	return t, nil
}

func (t *tvPeer) addTracks(avatar *anamPeer) error {
	var err error
	if t.video, err = webrtc.NewTrackLocalStaticRTP(avatar.video.Codec().RTPCodecCapability, "video", "portos-avatar"); err != nil {
		return fmt.Errorf("create tv video track: %w", err)
	}
	videoSender, err := t.pc.AddTrack(t.video)
	if err != nil {
		return fmt.Errorf("add tv video: %w", err)
	}
	go forwardKeyframeRequests(videoSender, avatar)
	if t.speaker != nil {
		return nil
	}
	opus := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}
	if t.audio, err = webrtc.NewTrackLocalStaticRTP(opus, "audio", "portos-avatar"); err != nil {
		return fmt.Errorf("create tv audio track: %w", err)
	}
	audioSender, err := t.pc.AddTrack(t.audio)
	if err != nil {
		return fmt.Errorf("add tv audio: %w", err)
	}
	go drainRTCP(audioSender)
	return nil
}

func (t *tvPeer) close(p Params) {
	stopView(p, t.viewID)
	_ = t.pc.Close()
	t.closeSpeaker()
}

func (t *tvPeer) closeSpeaker() {
	if t.speaker != nil {
		t.speaker.close()
		t.speaker = nil
	}
}

// gather makes a full (non-trickle) offer: the TV's rtc-viewer answers once, with every candidate.
func gather(ctx context.Context, pc *webrtc.PeerConnection) (string, error) {
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		return "", fmt.Errorf("create offer: %w", err)
	}
	if err = pc.SetLocalDescription(offer); err != nil {
		return "", fmt.Errorf("set offer: %w", err)
	}
	select {
	case <-webrtc.GatheringCompletePromise(pc):
		return pc.LocalDescription().SDP, nil
	case <-time.After(tvGatherTimeout):
		return "", errors.New("ICE gathering timed out")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// relay copies RTP from a remote track to a local one, which rewrites payload type and SSRC.
// relay forwards a track's packets as they are; meter, when set, sees each forwarded packet.
func relay(from *webrtc.TrackRemote, to *webrtc.TrackLocalStaticRTP, count *atomic.Uint64, meter func(packet *rtp.Packet)) {
	for {
		packet, _, err := from.ReadRTP()
		if err != nil {
			return
		}
		if err = to.WriteRTP(packet); err != nil && !errors.Is(err, io.ErrClosedPipe) {
			return
		}
		count.Add(1)
		if meter != nil {
			meter(packet)
		}
	}
}

// voiceMeter counts the avatar's audio packets that carry speech, so a run reports how long the
// avatar spoke (lip-synced audio from Anam), not only that its audio flowed. heard, when not nil,
// records the audio as it arrived.
func voiceMeter(voiced *atomic.Uint64, heard *timeline.AudioStream) func(*rtp.Packet) {
	decoder, err := opus.NewDecoderWithOutput(anam.AudioSampleRate, 1)
	if err != nil {
		return nil
	}
	samples := make([]int16, maxOpusFrame)
	pcm := make([]byte, 0, maxOpusFrame*2)
	return func(packet *rtp.Packet) {
		n, err := decoder.DecodeToInt16(packet.Payload, samples)
		if err != nil || n == 0 {
			return
		}
		pcm = pcm[:0]
		for _, v := range samples[:n] {
			pcm = binary.LittleEndian.AppendUint16(pcm, uint16(v))
		}
		heard.WriteS16LE(pcm, "rtp", packet.Timestamp)
		if rms(pcm) >= voicedRMS {
			voiced.Add(1)
		}
	}
}

// forwardKeyframeRequests asks Anam for a keyframe whenever the TV does.
func forwardKeyframeRequests(sender *webrtc.RTPSender, avatar *anamPeer) {
	var last time.Time
	for {
		packets, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, packet := range packets {
			switch packet.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				if time.Since(last) > keyframeGap {
					last = time.Now()
					_ = avatar.pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: uint32(avatar.video.SSRC())}})
				}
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
