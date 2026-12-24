package playaudio

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	"github.com/portpowered/portos-cli/internal/commands/commandtest"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/hostclient"
	"github.com/portpowered/portos-cli/internal/logging"
	"github.com/portpowered/portos-cli/internal/transport"
)

func newPlayAudio(sender transport.Sender, formatter *commandtest.RecordingFormatter) *PlayAudioCommand {
	return NewPlayAudioCommand(commandtest.FixedResolver{Sender: sender}, formatter, logging.NewLoggerRef())
}

// listeningHost is a held sender whose hold listens: Capture writes the prepared Ogg file.
type listeningHost struct {
	commandtest.HeldSender
	ogg      []byte
	from     time.Time
	duration time.Duration
}

func (h *listeningHost) Capture(_ context.Context, _ string, from time.Time, d time.Duration) (hostclient.AudioCapture, error) {
	h.from, h.duration = from, d
	file, err := os.CreateTemp("", "listen-*.ogg")
	if err != nil {
		return hostclient.AudioCapture{}, err
	}
	_, _ = file.Write(h.ogg)
	_ = file.Close()
	return hostclient.AudioCapture{Path: file.Name(), From: from, Until: from.Add(d), FirstPacketAt: from.Add(30 * time.Millisecond), Packets: 25}, nil
}

func TestPlayAudioChecksItsFlags(t *testing.T) {
	cmd := newPlayAudio(commandtest.CloudSender{Script: &commandtest.ScriptedMessages{}}, &commandtest.RecordingFormatter{})
	ogg := commandtest.WriteFile(t, "hi.ogg", []byte("OggS"))
	for name, params := range map[string]PlayAudioParams{
		"no audio":             {EndpointID: "ep/1"},
		"two sources":          {EndpointID: "ep/1", FilePath: ogg, Text: "hi", SpeechEndpoint: "ep/tts", SpeechModel: "tts-1"},
		"text without a model": {EndpointID: "ep/1", Text: "hi", SpeechEndpoint: "ep/tts"},
		"voice without text":   {EndpointID: "ep/1", FilePath: ogg, Voice: "alloy"},
		"listen without out":   {EndpointID: "ep/1", FilePath: ogg, Listen: time.Second},
		"out without listen":   {EndpointID: "ep/1", FilePath: ogg, OutputPath: "x.wav"},
		"listen too long":      {EndpointID: "ep/1", FilePath: ogg, Listen: ListenMax + time.Second, OutputPath: "x.wav"},
		"bad output":           {EndpointID: "ep/1", FilePath: ogg, Listen: time.Second, OutputPath: "x.txt"},
		"listen with no hold":  {EndpointID: "ep/1", FilePath: ogg, Listen: time.Second, OutputPath: "x.wav"},
	} {
		if err := cmd.Run(t.Context(), params); exitcode.Code(err) != exitcode.ExitInvalid {
			t.Errorf("%s: %v (exit %d), want exit %d", name, err, exitcode.Code(err), exitcode.ExitInvalid)
		}
	}
}

func audioGenerated(data []byte, mime string) *api.MessageRequest {
	return &api.MessageRequest{Id: "tts", Status: api.MessageRequestStatusSUCCEEDED, Results: []api.MessageRequestResult{{
		RouteId: "route-1", TargetId: "ep/tts",
		Message: &api.CapabilityResponseMessage{
			Header: &api.MessageHeader{Namespace: api.INTERFACE_PORTOS_SPEECH_AUDIO_GENERATION, Name: api.INTERFACE_PORTOS_SPEECH_AUDIO_GENERATION_AUDIO_GENERATED, Version: "1.0"},
			Body:   map[string]interface{}{"audio": map[string]interface{}{"data": base64.StdEncoding.EncodeToString(data), "mimeType": mime}},
		},
	}}}
}

func TestPlayAudioSpeaksText(t *testing.T) {
	speech := []byte("ID3 spoken")
	sent := &commandtest.ScriptedMessages{Responses: []*api.MessageRequest{audioGenerated(speech, "audio/mpeg")}}
	cmd := newPlayAudio(commandtest.CloudSender{Script: sent}, &commandtest.RecordingFormatter{JSON: true})
	err := cmd.Run(t.Context(), PlayAudioParams{EndpointID: "ep/1", Text: "Alexa, what time is it?", Voice: "alloy", SpeechEndpoint: "ep/tts", SpeechModel: "tts-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sent.Sent) != 2 {
		t.Fatalf("sent %d messages, want generate-speech then play-audio", len(sent.Sent))
	}
	ask := sent.Sent[0]
	if ask.Target.Id != "ep/tts" || ask.Message.Header.Name != api.INTERFACE_PORTOS_SPEECH_AUDIO_GENERATION_GENERATE_SPEECH {
		t.Fatalf("first message = %+v to %s", ask.Message.Header, ask.Target.Id)
	}
	body := ask.Message.Body
	if body["model"] != "tts-1" || body["text"] != "Alexa, what time is it?" || body["voice"] != "alloy" || body["responseFormat"] != string(api.BinaryResponseFormatBase64) {
		t.Fatalf("generate-speech body = %v", body)
	}
	sent.Sent = sent.Sent[1:]
	data, mime := sentAudio(t, sent)
	if mime != "audio/mpeg" || string(data) != string(speech) {
		t.Fatalf("played %q as %s, want the speech", data, mime)
	}
}

func TestGeneratedSpeechReadsTheInlineAudio(t *testing.T) {
	data, mime, err := generatedSpeech(audioGenerated([]byte("opus"), "audio/opus; codecs=opus"))
	if err != nil || string(data) != "opus" || mime != "audio/ogg" {
		t.Fatalf("got %q %s %v", data, mime, err)
	}
	if _, _, err := generatedSpeech(audioGenerated(nil, "audio/mpeg")); err == nil {
		t.Fatal("an empty reply was accepted")
	}
	if _, _, err := generatedSpeech(&api.MessageRequest{}); err == nil {
		t.Fatal("a reply without audio-generated was accepted")
	}
}

func TestPlayAudioListensForTheReply(t *testing.T) {
	clip := commandtest.OggClip(t, 1)
	host := &listeningHost{HeldSender: commandtest.HeldSender{Script: &commandtest.ScriptedMessages{}}, ogg: clip}
	formatter := &commandtest.RecordingFormatter{JSON: true}
	out := filepath.Join(t.TempDir(), "reply.ogg")
	before := time.Now()
	err := newPlayAudio(host, formatter).Run(t.Context(), PlayAudioParams{EndpointID: "ep/1", FilePath: commandtest.WriteFile(t, "hi.ogg", clip), Listen: 3 * time.Second, OutputPath: out})
	if err != nil {
		t.Fatal(err)
	}
	if host.from.Before(before) || host.from.After(time.Now()) {
		t.Fatalf("captured from %v, want the moment the clip was sent", host.from)
	}
	if host.duration < 4*time.Second || host.duration > 4500*time.Millisecond {
		t.Fatalf("captured %v, want the 1 s clip plus 3 s", host.duration)
	}
	result := formatter.Printed[0].(PlayAudioResult)
	listen := result.ListenResult
	if listen == nil || listen.OutputPath != out || listen.AudioPackets != 25 || listen.FirstAudioAt == nil {
		t.Fatalf("listen = %+v", listen)
	}
	if result.PlayStartedAt == nil || listen.RecordStartedAt.After(*result.PlayStartedAt) || listen.RecordEndedAt.Before(*result.PlayEndedAt) {
		t.Fatalf("the recording %v..%v does not cover the clip %v..%v", listen.RecordStartedAt, listen.RecordEndedAt, result.PlayStartedAt, result.PlayEndedAt)
	}
	if listen.MaxVolumeDB == nil {
		t.Fatal("no peak level measured")
	}
	written, err := os.ReadFile(out)
	if err != nil || string(written) != string(clip) {
		t.Fatalf("the output is not the captured Ogg: %v", err)
	}
}

func TestParseVolumes(t *testing.T) {
	mean, peak := parseVolumes("[Parsed_volumedetect_0 @ 0x1] mean_volume: -27.3 dB\n[Parsed_volumedetect_0 @ 0x1] max_volume: -6.0 dB\n")
	if mean == nil || peak == nil || *mean != -27.3 || *peak != -6.0 {
		t.Fatalf("mean=%v peak=%v", mean, peak)
	}
	mean, peak = parseVolumes("mean_volume: -inf dB\nmax_volume: -inf dB\n")
	if mean != nil || peak != nil {
		t.Fatal("a silent file reported a level")
	}
}
