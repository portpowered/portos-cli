// Package avatar puts a talking avatar on a TV: an Anam avatar, in audio-passthrough mode, speaks
// what a GPT-Live call (through the local `codex app-server`) says, and the TV plays the avatar
// full screen through its rtc-viewer.
//
//	microphone ──► GPT-Live peer ──Opus──► OpenAI (call made by codex app-server)
//	                     │ reply Opus
//	                     ▼ decode to 24 kHz PCM, gate on speech
//	               Anam signalling (agentaudioinput) ──► Anam renders the avatar
//	                                                          │ WebRTC video + audio
//	TV rtc-viewer ◄───────────── WebRTC, direct ──────────────┘
//
// By default the TV is Anam's peer: the TV makes the offer (rtc-viewer ENDPOINT_OFFER), this
// machine passes it to Anam's signalling and returns Anam's answer, and the avatar's media never
// passes through this machine. With Forward, this machine is Anam's peer and forwards the avatar's
// RTP to the TV packet by packet, for a TV app that cannot make offers. Either way nothing is
// decoded or rendered here except the reply audio Anam needs as PCM.
package avatar

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/portpowered/portos-cli/internal/anam"
	"github.com/portpowered/portos-cli/internal/gptlive"
	"github.com/portpowered/portos-cli/internal/timeline"
	"go.uber.org/zap"
)

// TV is the rtc-viewer the avatar plays on.
type TV interface {
	// Show sends a full offer to the TV's rtc-viewer and returns its full answer (forwarding).
	Show(ctx context.Context, viewID, offerSDP string, maxDuration time.Duration) (string, error)
	// RequestOffer asks the TV's rtc-viewer for its full offer, with channels pre-negotiated
	// (direct).
	RequestOffer(ctx context.Context, viewID string, maxDuration time.Duration, channels []DataChannel) (string, error)
	// Answer completes a view the TV offered with the far peer's full answer.
	Answer(ctx context.Context, viewID, answerSDP string) error
	// SendData sends text on one of the view's pre-negotiated data channels.
	SendData(ctx context.Context, viewID, channel, data string) error
	// Stop ends the view.
	Stop(ctx context.Context, viewID string) error
}

// DataChannel is a data channel the TV's offer pre-negotiates.
type DataChannel struct {
	Label string
	ID    int
}

// Params configure a run.
type Params struct {
	Anam    anam.Client
	Persona anam.Persona
	Live    gptlive.Options
	TV      TV
	// Forward makes this machine Anam's peer and forwards the avatar's media to the TV, for a TV
	// app that cannot make offers (before Port OS TV app 0.12.0).
	Forward bool
	// LocalAudio plays the avatar's voice on this computer's default sound output (headphones)
	// and sends the TV only the video. It needs Forward: only this machine's peer gets Anam's audio.
	LocalAudio bool
	// SpeakerLatency is how long this computer's sound output takes to play what it is given;
	// with LocalAudio the voice waits that much less for the TV's picture.
	SpeakerLatency time.Duration
	// TVAPI and TVConfig make the TV's peer when forwarding (Port OS relay, proxy tunnel).
	TVAPI    *webrtc.API
	TVConfig webrtc.Configuration
	// Input is the ffmpeg input arguments for the voice sent to GPT-Live, such as
	// ["-f", "dshow", "-i", "audio=Microphone"], or ["-re", "-i", "question.wav"]. After a file
	// ends, silence follows, so GPT-Live hears the turn end.
	Input    []string
	Duration time.Duration
	Logger   *zap.Logger
	// Transcript receives the conversation as text, one line per finished utterance.
	Transcript io.Writer
	// Record, when set, records every stream's timing (and its audio and video) for a report.
	Record *timeline.Recorder
}

// Stats count what a run did.
type Stats struct {
	VideoPackets, AvatarAudioPackets uint64
	// AvatarVoicedPackets are the avatar audio packets that carry speech (about 20 ms each).
	AvatarVoicedPackets  uint64
	MicrophoneFrames     uint64
	ReplyChunks, Replies uint64
	Interrupts           uint64
	VideoCodec           string
	Seconds              int
}

type counters struct {
	video, avatarAudio, avatarVoiced, mic, chunks, replies, interrupts atomic.Uint64
}

// Run connects Anam, the TV and GPT-Live, and talks until the duration ends, ctx ends or a side
// goes away.
func Run(ctx context.Context, p Params) (Stats, error) {
	if err := p.validate(); err != nil {
		return Stats{}, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	failed := make(chan error, 4)
	var count counters

	avatar, err := openAvatar(ctx, p, &count, failed)
	if err != nil {
		return Stats{}, err
	}
	defer avatar.close()

	live, err := openLive(ctx, p, avatar, &count, failed)
	if err != nil {
		return Stats{}, err
	}
	defer live.close(ctx)
	p.Logger.Info("GPT-Live call connected: talk to the avatar")

	started := time.Now()
	timer := time.NewTimer(p.Duration)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	case err = <-failed:
	}
	return Stats{
		VideoPackets: count.video.Load(), AvatarAudioPackets: count.avatarAudio.Load(), AvatarVoicedPackets: count.avatarVoiced.Load(), MicrophoneFrames: count.mic.Load(),
		ReplyChunks: count.chunks.Load(), Replies: count.replies.Load(), Interrupts: count.interrupts.Load(),
		VideoCodec: avatar.codec(), Seconds: int(time.Since(started).Seconds()),
	}, err
}

// openAvatar puts the avatar on the TV: directly, or forwarded through this machine.
func openAvatar(ctx context.Context, p Params, count *counters, failed chan error) (*anamPeer, error) {
	if !p.Forward {
		avatar, err := openDirect(ctx, p, failed)
		if err != nil {
			return nil, err
		}
		p.Logger.Info("tv playing the avatar from anam directly", zap.String("videoCodec", avatar.codec()))
		return avatar, nil
	}
	avatar, err := openAnam(ctx, p, failed)
	if err != nil {
		return nil, err
	}
	p.Logger.Info("anam avatar connected", zap.String("videoCodec", avatar.codec()))
	tv, err := openTV(ctx, p, avatar, count, failed)
	if err != nil {
		avatar.close()
		return nil, err
	}
	avatar.stopView = func() { tv.close(p) }
	p.Logger.Info("tv playing the forwarded avatar", zap.String("view", tv.viewID))
	return avatar, nil
}

func (p *Params) validate() error {
	switch {
	case p.Anam.APIKey == "":
		return errors.New("an Anam API key is required")
	case p.Persona.AvatarID == "":
		return errors.New("an Anam avatar id is required")
	case p.TV == nil || (p.Forward && p.TVAPI == nil):
		return errors.New("a TV is required")
	case p.LocalAudio && !p.Forward:
		return errors.New("local audio needs Forward: only this machine's peer receives Anam's audio")
	case len(p.Input) == 0:
		return errors.New("a voice input (microphone or file) is required")
	case p.Duration < time.Second:
		return errors.New("the duration must be at least a second")
	}
	if p.Logger == nil {
		p.Logger = zap.NewNop()
	}
	if p.Transcript == nil {
		p.Transcript = io.Discard
	}
	return nil
}

// report sends err on failed unless a failure is already waiting.
func report(failed chan error, format string, args ...any) {
	select {
	case failed <- fmt.Errorf(format, args...):
	default:
	}
}

// watch reports a peer that failed, closed or disconnected.
func watch(name string, pc *webrtc.PeerConnection, record *timeline.Recorder, logger *zap.Logger, failed chan error) {
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		logger.Info("peer state", zap.String("peer", name), zap.String("state", state.String()))
		record.Mark("peers", name+" "+state.String())
		switch state {
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed, webrtc.PeerConnectionStateDisconnected:
			report(failed, "the %s connection is %s", name, state)
		default:
		}
	})
}
