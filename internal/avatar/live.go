package avatar

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"github.com/portpowered/portos-cli/internal/gptlive"
	"go.uber.org/zap"
)

// livePeer is the GPT-Live call: the microphone goes up, the reply comes down and becomes the
// avatar's speech.
type livePeer struct {
	pc     *webrtc.PeerConnection
	call   *gptlive.Call
	mic    *microphone
	speech *speech
}

func openLive(ctx context.Context, p Params, avatar *anamPeer, count *counters, failed chan error) (*livePeer, error) {
	// Host candidates only: OpenAI's media server is reachable directly, as in portos-echo.
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, fmt.Errorf("create GPT-Live peer: %w", err)
	}
	l := &livePeer{pc: pc}
	watch("gpt-live", pc, p.Record, p.Logger, failed)
	ordered := true
	channel, err := pc.CreateDataChannel("oai-events", &webrtc.DataChannelInit{Ordered: &ordered})
	if err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("create the oai-events channel: %w", err)
	}
	micTrack, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "microphone", "portos-avatar")
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	sender, err := pc.AddTransceiverFromTrack(micTrack, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendrecv})
	if err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("add GPT-Live audio: %w", err)
	}
	go drainRTCP(sender.Sender())
	l.speech = newSpeech(avatar.signal, avatar.ready, count, p.Record, p.Logger)
	// The call's own events come on oai-events. GPT-Live v3 sends no speech_started (the app
	// server's itemAdded never fires for it): the caller starting to talk is a user turn.created.
	channel.OnMessage(func(message webrtc.DataChannelMessage) {
		var event struct {
			Type string `json:"type"`
			Turn struct {
				Role string `json:"role"`
			} `json:"turn"`
		}
		if json.Unmarshal(message.Data, &event) != nil {
			return
		}
		p.Logger.Debug("oai event", zap.String("type", event.Type), zap.String("role", event.Turn.Role))
		p.Record.Mark("gptlive.events", event.Type, "role", event.Turn.Role)
		if callerSpeaks(event.Type, event.Turn.Role) {
			l.bargeIn(p, avatar, count, event.Type)
		}
	})
	pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Kind() == webrtc.RTPCodecTypeAudio {
			go l.speech.receive(track)
		}
	})
	offer, err := gather(ctx, pc)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	call, answer, err := gptlive.Start(ctx, p.Live, offer)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	l.call = call
	if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		l.close(ctx)
		return nil, fmt.Errorf("apply the GPT-Live answer: %w", err)
	}
	go l.events(p, avatar, count, failed)
	if l.mic, err = startMicrophone(ctx, p.Input, p.Record.Audio("mic", 48000), func(opus []byte) {
		if micTrack.WriteSample(media.Sample{Data: opus, Duration: frameDuration}) == nil {
			count.mic.Add(1)
		}
	}, p.Logger); err != nil {
		l.close(ctx)
		return nil, err
	}
	return l, nil
}

// events follows the call: transcripts go to the transcript, the caller speaking interrupts the
// avatar, and the end of an assistant transcript lets the avatar's sequence end.
func (l *livePeer) events(p Params, avatar *anamPeer, count *counters, failed chan error) {
	for event := range l.call.Events() {
		p.Logger.Debug("GPT-Live event", zap.Int("kind", int(event.Kind)), zap.String("role", event.Role))
		if event.Kind != gptlive.TranscriptDelta {
			p.Record.Mark("gptlive.call", event.Kind.String(), "role", event.Role, "text", event.Text)
		}
		switch event.Kind {
		case gptlive.SpeechStarted:
			l.bargeIn(p, avatar, count, "app server")
		case gptlive.TranscriptDone:
			text := strings.TrimSpace(event.Text)
			if text != "" {
				_, _ = fmt.Fprintf(p.Transcript, "%s %s: %s\n", time.Now().Format("15:04:05"), event.Role, text)
			}
			if event.Role == "assistant" {
				l.speech.replyDone()
			}
		case gptlive.Errored:
			p.Logger.Warn("GPT-Live error", zap.String("message", event.Text))
		case gptlive.Closed:
			report(failed, "the GPT-Live call closed: %s", event.Text)
			return
		default:
		}
	}
}

// callerSpeaks reports an oai-events event that means the caller started talking. Not
// input_transcript.added: transcripts lag the voice and keep coming, and would cut the reply that
// answers them.
func callerSpeaks(eventType, role string) bool {
	switch eventType {
	case "input_audio_buffer.speech_started":
		return true
	case "turn.created":
		return role == "user"
	}
	return false
}

// bargeIn stops the avatar when the caller starts speaking over it; a second report of the same
// start finds it already stopped.
func (l *livePeer) bargeIn(p Params, avatar *anamPeer, count *counters, source string) {
	if l.speech.interrupt() {
		avatar.interrupt()
		count.interrupts.Add(1)
		p.Record.Mark("gate", "interrupt", "source", source)
		p.Logger.Info("barge-in: the avatar stops", zap.String("source", source))
	}
}

func (l *livePeer) close(ctx context.Context) {
	if l.mic != nil {
		l.mic.stop()
	}
	if l.call != nil {
		l.call.Stop(ctx)
	}
	_ = l.pc.Close()
	if l.speech != nil {
		l.speech.stop()
	}
}
