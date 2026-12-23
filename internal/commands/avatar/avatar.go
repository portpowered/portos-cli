package avatar

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/portpowered/portos-cli/internal/anam"
	"github.com/portpowered/portos-cli/internal/api"
	"github.com/portpowered/portos-cli/internal/avatar"
	"github.com/portpowered/portos-cli/internal/commands/capture"
	"github.com/portpowered/portos-cli/internal/commands/mediafile"
	"github.com/portpowered/portos-cli/internal/gptlive"
	"github.com/portpowered/portos-cli/internal/logging"
	"github.com/portpowered/portos-cli/internal/output"
	"github.com/portpowered/portos-cli/internal/timeline"
	"go.uber.org/zap"
)

const (
	rtcViewerNamespace = "port1/systems/zero/capability-interfaces/rtc-viewer"
	rtcViewerShow      = "view-session-with-offer"
	rtcViewerAnswered  = "viewing-answer-generated"
	rtcViewerAsk       = "view-session-for-answer"
	rtcViewerOffered   = "viewing-offer-generated"
	rtcViewerComplete  = "complete-viewing-with-answer"
	rtcViewerAccepted  = "viewing-answer-accepted"
	rtcViewerSendData  = "send-viewing-data"
	rtcViewerStop      = "stop-viewing"
	// viewerTitle is what the TV shows while the avatar connects.
	viewerTitle = "Port OS avatar"
	// anamKeyEnv names the Anam API key when no key file is given.
	anamKeyEnv = "ANAM_API_KEY"
	// defaultAvatarPrompt keeps replies short and spoken, since the avatar says every word.
	defaultAvatarPrompt = "You are a friendly assistant shown as a person on the user's TV. You speak, you do not write: " +
		"answer in one to three short spoken sentences, without lists or markdown, and ask a short question back when it helps the conversation."
)

// AvatarParams are the inputs of `port message avatar`.
type AvatarParams struct {
	TVID        string
	AvatarID    string
	AvatarModel string
	KeyFile     string
	Microphone  string // a dshow (Windows) device name, or any ffmpeg "-f fmt -i dev" via Input
	InputFile   string // a recorded question instead of the microphone
	Voice       string
	Prompt      string
	Model       string
	CodexPath   string
	Duration    time.Duration
	RelayOnly   bool
	// Forward relays the avatar's media through this machine (phase 1), for a TV app before 0.12.0.
	Forward bool
	// LocalAudio plays the avatar's voice on this computer (headphones) and the TV shows only the
	// video. It forwards, since only this machine's peer receives Anam's audio.
	LocalAudio bool
	// SpeakerLatency is the local sound output's own delay (see avatar.Params.SpeakerLatency).
	SpeakerLatency time.Duration
	// RecordDir, when set, records the run's timing there and writes its report.
	RecordDir string
}

// AvatarCommand handles `port message avatar <tv-id>`: an Anam avatar on the TV, voiced by GPT-Live.
type AvatarCommand struct {
	recorder  *capture.Recorder
	formatter output.Formatter
	logger    *logging.LoggerRef
}

// NewAvatarCommand creates a new avatar command.
func NewAvatarCommand(recorder *capture.Recorder, formatter output.Formatter, logger *logging.LoggerRef) *AvatarCommand {
	return &AvatarCommand{recorder: recorder, formatter: formatter, logger: logger}
}

// Run talks until the duration ends or ctx is cancelled (Ctrl-C).
func (c *AvatarCommand) Run(ctx context.Context, params AvatarParams) error {
	key, err := anamKey(params.KeyFile)
	if err != nil {
		return err
	}
	input, err := voiceInput(params)
	if err != nil {
		return err
	}
	if params.LocalAudio {
		params.Forward = true
	}
	if params.RelayOnly && !params.Forward {
		return errors.New("--relay-only applies only with --forward: without it the TV connects to Anam itself")
	}
	tv := avatar.Params{TV: viewerTV{c: c, endpointID: params.TVID}, Forward: params.Forward, LocalAudio: params.LocalAudio}
	if params.Forward {
		if tv.TVConfig, err = c.recorder.ICEConfiguration(ctx, params.RelayOnly); err != nil {
			return err
		}
		tv.TVAPI = c.recorder.PeerConnectionAPI(ctx)
	}
	prompt := params.Prompt
	if prompt == "" {
		prompt = defaultAvatarPrompt
	}
	logger := c.logger.Logger()
	var record *timeline.Recorder
	if params.RecordDir != "" {
		if record, err = timeline.Open(params.RecordDir); err != nil {
			return err
		}
	}
	stats, err := avatar.Run(ctx, avatar.Params{
		Anam:    anam.Client{APIKey: key},
		Persona: anam.Persona{AvatarID: params.AvatarID, AvatarModel: params.AvatarModel, MaxSessionLength: int((params.Duration + time.Minute).Seconds())},
		Live:    gptlive.Options{CodexPath: params.CodexPath, Model: params.Model, Voice: params.Voice, Prompt: prompt},
		TV:      tv.TV, Forward: tv.Forward, LocalAudio: tv.LocalAudio, SpeakerLatency: params.SpeakerLatency, TVAPI: tv.TVAPI, TVConfig: tv.TVConfig,
		Input: input, Duration: params.Duration, Logger: logger, Transcript: os.Stderr, Record: record,
	})
	if record != nil {
		writeAvatarReport(record, logger)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		logger.Warn("avatar ended", zap.Error(err))
		if stats.Seconds == 0 {
			return err
		}
	}
	if c.formatter.IsJSON() {
		return c.formatter.Print(stats)
	}
	return c.formatter.Print(avatarSummary(stats, params.Forward))
}

// Report analyses an earlier --record directory again, rewrites its report and prints the checks.
// It fails when a check fails, so a script can gate on it.
func (c *AvatarCommand) Report(dir string) error {
	if dir == "" {
		return errors.New("--report-only needs --record DIR, the recording to analyse")
	}
	report, err := avatar.Report(dir)
	if err != nil {
		return err
	}
	if err := timeline.WriteReport(dir, report); err != nil {
		return err
	}
	result := avatarReportResult{Report: filepath.Join(dir, timeline.ReportFile), Passed: report.Passed(), Checks: report.Checks}
	if c.formatter.IsJSON() {
		err = c.formatter.Print(result)
	} else {
		err = c.formatter.Print(result.String())
	}
	if err == nil && !result.Passed {
		err = fmt.Errorf("timing checks fail: see %s", result.Report)
	}
	return err
}

// avatarReportResult is what --report-only prints.
type avatarReportResult struct {
	Report string           `json:"report"`
	Passed bool             `json:"passed"`
	Checks []timeline.Check `json:"checks"`
}

func (r avatarReportResult) String() string {
	var b strings.Builder
	for _, check := range r.Checks {
		mark := "pass"
		if !check.Pass {
			mark = "FAIL"
		}
		fmt.Fprintf(&b, "%s  %s: %s (limit: %s)\n", mark, check.Name, check.Value, check.Limit)
	}
	b.WriteString("Report: " + r.Report)
	return b.String()
}

// writeAvatarReport finishes the recording and writes its timing report.
func writeAvatarReport(record *timeline.Recorder, logger *zap.Logger) {
	if err := record.Close(); err != nil {
		logger.Warn("finish the recording", zap.Error(err))
	}
	report, err := avatar.Report(record.Dir())
	if err == nil {
		err = timeline.WriteReport(record.Dir(), report)
	}
	if err != nil {
		logger.Warn("write the timing report", zap.Error(err))
		return
	}
	for _, check := range report.Checks {
		logger.Info("timing check", zap.Bool("pass", check.Pass), zap.String("check", check.Name), zap.String("measured", check.Value))
	}
	logger.Info("timing report written", zap.String("report", filepath.Join(record.Dir(), timeline.ReportFile)), zap.Bool("allPass", report.Passed()))
}

// avatarSummary describes a run. Only a forwarded run counts the avatar's media: in direct mode it
// goes from Anam to the TV without passing through this computer.
func avatarSummary(stats avatar.Stats, forward bool) string {
	media := fmt.Sprintf("%s from Anam to the TV directly", stats.VideoCodec)
	if forward {
		media = fmt.Sprintf("%d video packets (%s), %d avatar audio packets (%d voiced)",
			stats.VideoPackets, stats.VideoCodec, stats.AvatarAudioPackets, stats.AvatarVoicedPackets)
	}
	return fmt.Sprintf("Avatar ran %ds: %s, %d microphone frames, %d replies (%d chunks), %d interrupts",
		stats.Seconds, media, stats.MicrophoneFrames, stats.Replies, stats.ReplyChunks, stats.Interrupts)
}

func anamKey(file string) (string, error) {
	if file != "" {
		data, err := os.ReadFile(file) //nolint:gosec // the operator names their own key file
		if err != nil {
			return "", fmt.Errorf("read the Anam key file: %w", err)
		}
		return strings.TrimSpace(string(data)), nil
	}
	if key := strings.TrimSpace(os.Getenv(anamKeyEnv)); key != "" {
		return key, nil
	}
	return "", fmt.Errorf("an Anam API key is required: --anam-key-file or %s", anamKeyEnv)
}

// voiceInput is ffmpeg's input for the voice: a file played in real time, or a microphone.
func voiceInput(params AvatarParams) ([]string, error) {
	switch {
	case params.InputFile != "" && params.Microphone != "":
		return nil, errors.New("give either --input-file or --microphone, not both")
	case params.InputFile != "":
		return []string{"-re", "-i", mediafile.SafePathArg(params.InputFile)}, nil
	case params.Microphone != "":
		return []string{"-f", "dshow", "-audio_buffer_size", "20", "-i", "audio=" + params.Microphone}, nil
	}
	return nil, errors.New("a voice is required: --microphone <device> (list them with ffmpeg -list_devices true -f dshow -i dummy) or --input-file")
}

// viewerTV plays the avatar on a TV's rtc-viewer through Port OS.
type viewerTV struct {
	c          *AvatarCommand
	endpointID string
}

func (t viewerTV) Show(ctx context.Context, viewID, offerSDP string, maxDuration time.Duration) (string, error) {
	response, err := t.c.recorder.APIClient.Messages().Send(ctx, viewerRequest(t.endpointID, rtcViewerShow, map[string]any{
		"viewId": viewID, "title": viewerTitle, "maxDuration": viewSeconds(maxDuration),
		"offer": map[string]any{"format": api.RtcOfferFormatSdp, "value": offerSDP},
	}, true))
	if err != nil {
		return "", err
	}
	return viewerAnswer(response)
}

func (t viewerTV) RequestOffer(ctx context.Context, viewID string, maxDuration time.Duration, channels []avatar.DataChannel) (string, error) {
	response, err := t.c.recorder.APIClient.Messages().Send(ctx, viewerOfferRequest(t.endpointID, viewID, maxDuration, channels))
	if err != nil {
		return "", err
	}
	return viewerOffer(response)
}

func (t viewerTV) Answer(ctx context.Context, viewID, answerSDP string) error {
	response, err := t.c.recorder.APIClient.Messages().Send(ctx, viewerRequest(t.endpointID, rtcViewerComplete, map[string]any{
		"viewId": viewID, "answer": map[string]any{"format": api.RtcOfferFormatSdp, "value": map[string]any{"sdp": answerSDP}},
	}, true))
	if err != nil {
		return err
	}
	_, err = viewerReply(response, rtcViewerAccepted)
	return err
}

func (t viewerTV) SendData(ctx context.Context, viewID, channel, data string) error {
	_, err := t.c.recorder.APIClient.Messages().Send(ctx, viewerRequest(t.endpointID, rtcViewerSendData, map[string]any{
		"viewId": viewID, "channel": channel, "data": data,
	}, false))
	return err
}

// viewSeconds is a view's maxDuration in whole seconds, at most an hour.
func viewSeconds(d time.Duration) int {
	return int(math.Min(3600, math.Ceil(d.Seconds())))
}

// viewerOfferRequest asks the TV's rtc-viewer for its own offer (ENDPOINT_OFFER).
func viewerOfferRequest(endpointID, viewID string, maxDuration time.Duration, channels []avatar.DataChannel) *api.CreateMessageRequest {
	list := make([]map[string]any, 0, len(channels))
	for _, channel := range channels {
		list = append(list, map[string]any{"label": channel.Label, "id": channel.ID})
	}
	return viewerRequest(endpointID, rtcViewerAsk, map[string]any{
		"viewId": viewID, "title": viewerTitle, "maxDuration": viewSeconds(maxDuration), "dataChannels": list,
	}, true)
}

func (t viewerTV) Stop(ctx context.Context, viewID string) error {
	_, err := t.c.recorder.APIClient.Messages().Send(ctx, viewerRequest(t.endpointID, rtcViewerStop, map[string]any{"viewId": viewID}, false))
	return err
}

func viewerRequest(endpointID, name string, body map[string]any, sync bool) *api.CreateMessageRequest {
	msgType := rtcViewerNamespace + "/" + name
	request := &api.CreateMessageRequest{
		Target: api.CreateMessageTarget{Type: api.EndpointTarget, Id: endpointID},
		Message: api.Message{
			Type:   &msgType,
			Header: &api.MessageHeader{Namespace: rtcViewerNamespace, Name: name, Version: "1.0"},
			Body:   body,
		},
	}
	if sync {
		t := api.SyncResponseType
		request.ResponseType = &t
	}
	return request
}

// viewerAnswer reads viewing-answer-generated's answer.value.sdp.
func viewerAnswer(response *api.MessageRequest) (string, error) {
	body, err := viewerReply(response, rtcViewerAnswered)
	if err != nil {
		return "", err
	}
	answer, _ := body["answer"].(map[string]any)
	value, _ := answer["value"].(map[string]any) // RtcAnswerValue: {sdp, ...}
	if sdp, ok := value["sdp"].(string); ok && sdp != "" {
		return sdp, nil
	}
	return "", errors.New("the tv's answer has no SDP")
}

// viewerOffer reads viewing-offer-generated's offer.value, the TV's full offer.
func viewerOffer(response *api.MessageRequest) (string, error) {
	body, err := viewerReply(response, rtcViewerOffered)
	if err != nil {
		return "", err
	}
	offer, _ := body["offer"].(map[string]any)
	if sdp, ok := offer["value"].(string); ok && sdp != "" {
		return sdp, nil
	}
	return "", errors.New("the tv's offer has no SDP")
}

// viewerReply returns the body of the rtc-viewer reply named name in a synchronous response.
func viewerReply(response *api.MessageRequest, name string) (map[string]any, error) {
	if response == nil {
		return nil, errors.New("the tv sent no response")
	}
	if response.Status != "SUCCEEDED" || len(response.Errors) > 0 {
		return nil, fmt.Errorf("the tv's view request %s ended %s: %v", response.Id, response.Status, response.Errors)
	}
	for _, result := range response.Results {
		msg := result.Message
		if msg != nil && msg.Header != nil && msg.Header.Namespace == rtcViewerNamespace && msg.Header.Name == name {
			return msg.Body, nil
		}
	}
	return nil, fmt.Errorf("the tv did not reply with %s", name)
}
