package commands

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	"github.com/portpowered/portos-cli/internal/avatar"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func viewerResponse(t *testing.T, raw string) *api.MessageRequest {
	t.Helper()
	var response api.MessageRequest
	require.NoError(t, json.Unmarshal([]byte(raw), &response))
	return &response
}

func TestViewerAnswerReadsTheAnswerSDP(t *testing.T) {
	response := viewerResponse(t, `{"id":"r1","status":"SUCCEEDED","errors":[],"results":[{"routeId":"x","targetId":"tv","message":{
		"header":{"namespace":"port1/systems/zero/capability-interfaces/rtc-viewer","name":"viewing-answer-generated","version":"1.0"},
		"body":{"viewId":"avatar-1","answer":{"format":"SDP","value":{"sdp":"v=0 answer"}}}}}]}`)
	sdp, err := viewerAnswer(response)
	require.NoError(t, err)
	assert.Equal(t, "v=0 answer", sdp)
}

func TestViewerAnswerRefusesOtherReplies(t *testing.T) {
	cases := map[string]string{
		"failed":    `{"id":"r1","status":"FAILED","errors":[{"code":"PROVIDER_TIMEOUT"}],"results":[]}`,
		"no answer": `{"id":"r1","status":"SUCCEEDED","errors":[],"results":[{"routeId":"x","targetId":"tv"}]}`,
		"no sdp": `{"id":"r1","status":"SUCCEEDED","errors":[],"results":[{"routeId":"x","targetId":"tv","message":{
			"header":{"namespace":"port1/systems/zero/capability-interfaces/rtc-viewer","name":"viewing-answer-generated","version":"1.0"},
			"body":{"viewId":"avatar-1","answer":{"format":"SDP","value":{}}}}}]}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := viewerAnswer(viewerResponse(t, raw))
			require.Error(t, err)
		})
	}
	_, err := viewerAnswer(nil)
	require.Error(t, err)
}

func TestViewerRequest(t *testing.T) {
	request := viewerRequest("tv", rtcViewerShow, map[string]any{"viewId": "v"}, true)
	assert.Equal(t, "tv", request.Target.Id)
	assert.Equal(t, rtcViewerNamespace, request.Message.Header.Namespace)
	assert.Equal(t, rtcViewerShow, request.Message.Header.Name)
	require.NotNil(t, request.ResponseType)
	assert.Equal(t, api.SyncResponseType, *request.ResponseType)
	assert.Nil(t, viewerRequest("tv", rtcViewerStop, map[string]any{}, false).ResponseType)
}

func TestAnamKeyComesFromTheFileOrTheEnvironment(t *testing.T) {
	file := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(file, []byte(" from-file \n"), 0o600))
	key, err := anamKey(file)
	require.NoError(t, err)
	assert.Equal(t, "from-file", key)

	t.Setenv(anamKeyEnv, "from-env")
	key, err = anamKey("")
	require.NoError(t, err)
	assert.Equal(t, "from-env", key)

	t.Setenv(anamKeyEnv, "")
	_, err = anamKey("")
	require.Error(t, err)
}

func TestVoiceInput(t *testing.T) {
	input, err := voiceInput(AvatarParams{InputFile: "-q.wav"})
	require.NoError(t, err)
	assert.Equal(t, []string{"-re", "-i", "./-q.wav"}, input)
	input, err = voiceInput(AvatarParams{Microphone: "Mic (USB)"})
	require.NoError(t, err)
	assert.Equal(t, "audio=Mic (USB)", input[len(input)-1])
	_, err = voiceInput(AvatarParams{InputFile: "a.wav", Microphone: "m"})
	require.Error(t, err)
	_, err = voiceInput(AvatarParams{})
	require.Error(t, err)
}

func TestViewerOfferRequestAsksForTheTVsOffer(t *testing.T) {
	request := viewerOfferRequest("tv", "avatar-1", 90*time.Second, []avatar.DataChannel{{Label: "session", ID: 0}})
	assert.Equal(t, rtcViewerAsk, request.Message.Header.Name)
	require.NotNil(t, request.ResponseType)
	assert.Equal(t, map[string]any{
		"viewId": "avatar-1", "title": viewerTitle, "maxDuration": 90,
		"dataChannels": []map[string]any{{"label": "session", "id": 0}},
	}, request.Message.Body)
}

func TestViewerOfferReadsTheOfferSDP(t *testing.T) {
	response := viewerResponse(t, `{"id":"r1","status":"SUCCEEDED","errors":[],"results":[{"routeId":"x","targetId":"tv","message":{
		"header":{"namespace":"port1/systems/zero/capability-interfaces/rtc-viewer","name":"viewing-offer-generated","version":"1.0"},
		"body":{"viewId":"avatar-1","offer":{"format":"SDP","value":"v=0 offer"},"answerDeadline":"2026-12-07T10:00:30Z"}}}]}`)
	sdp, err := viewerOffer(response)
	require.NoError(t, err)
	assert.Equal(t, "v=0 offer", sdp)

	_, err = viewerOffer(viewerResponse(t, `{"id":"r1","status":"SUCCEEDED","errors":[],"results":[{"routeId":"x","targetId":"tv","message":{
		"header":{"namespace":"port1/systems/zero/capability-interfaces/rtc-viewer","name":"viewing-offer-generated","version":"1.0"},
		"body":{"viewId":"avatar-1","offer":{"format":"SDP","value":""}}}}]}`))
	require.Error(t, err)
}

func TestViewerReplyNeedsTheNamedReply(t *testing.T) {
	accepted := viewerResponse(t, `{"id":"r1","status":"SUCCEEDED","errors":[],"results":[{"routeId":"x","targetId":"tv","message":{
		"header":{"namespace":"port1/systems/zero/capability-interfaces/rtc-viewer","name":"viewing-answer-accepted","version":"1.0"},
		"body":{"viewId":"avatar-1"}}}]}`)
	body, err := viewerReply(accepted, rtcViewerAccepted)
	require.NoError(t, err)
	assert.Equal(t, "avatar-1", body["viewId"])
	_, err = viewerReply(accepted, rtcViewerOffered)
	require.ErrorContains(t, err, rtcViewerOffered)
	_, err = viewerReply(viewerResponse(t, `{"id":"r1","status":"FAILED","errors":[{"code":"INVALID_VALUE"}],"results":[]}`), rtcViewerAccepted)
	require.Error(t, err)
}

func TestRelayOnlyNeedsForward(t *testing.T) {
	file := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(file, []byte("key"), 0o600))
	err := (&AvatarCommand{}).Run(t.Context(), AvatarParams{KeyFile: file, InputFile: "q.wav", RelayOnly: true})
	require.ErrorContains(t, err, "--forward")
}

func TestAvatarSummaryCountsMediaOnlyWhenForwarding(t *testing.T) {
	stats := avatar.Stats{Seconds: 25, VideoPackets: 900, VideoCodec: "video/H264", AvatarAudioPackets: 400, AvatarVoicedPackets: 120, MicrophoneFrames: 1274, Replies: 1, ReplyChunks: 233, Interrupts: 1}
	direct := avatarSummary(stats, false)
	if direct != "Avatar ran 25s: video/H264 from Anam to the TV directly, 1274 microphone frames, 1 replies (233 chunks), 1 interrupts" {
		t.Fatalf("direct summary = %q", direct)
	}
	forwarded := avatarSummary(stats, true)
	if forwarded != "Avatar ran 25s: 900 video packets (video/H264), 400 avatar audio packets (120 voiced), 1274 microphone frames, 1 replies (233 chunks), 1 interrupts" {
		t.Fatalf("forwarded summary = %q", forwarded)
	}
}

func TestReportOnlyNeedsTheRecording(t *testing.T) {
	require.ErrorContains(t, (&AvatarCommand{}).Report(""), "--record")
	require.ErrorContains(t, (&AvatarCommand{}).Report(t.TempDir()), "timeline")
}
