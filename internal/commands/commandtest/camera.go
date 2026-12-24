package commandtest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"github.com/pion/webrtc/v4/pkg/media/h264reader"
	"github.com/pion/webrtc/v4/pkg/media/oggreader"
	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
)

// clipSource is the media a fake camera sends: one entry per video access unit (Annex B) and per
// 20 ms Opus packet.
type clipSource struct {
	Video [][]byte
	audio [][]byte
	fps   int
}

var startCode = []byte{0, 0, 0, 1}

const opusFrame = 20 * time.Millisecond

func NAL(header byte, payload ...byte) []byte {
	return append(append(append([]byte{}, startCode...), header), payload...)
}

// SyntheticSource has valid-looking NAL framing but no decodable pictures: enough for the
// recorder, which only repackages packets.
func SyntheticSource(seconds, fps int) clipSource {
	src := clipSource{fps: fps}
	for i := 0; i < seconds*fps; i++ {
		var unit []byte
		if i%fps == 0 {
			unit = append(append(NAL(0x67, 0x42, 0xe0, 0x1f, 0xac), NAL(0x68, 0xce, 0x3c, 0x80)...), NAL(0x65, 0x88, 0x84, 0x00)...)
		} else {
			unit = NAL(0x41, 0x9a, 0x24, 0x6c)
		}
		src.Video = append(src.Video, unit)
	}
	for i := 0; i < seconds*50; i++ {
		src.audio = append(src.audio, []byte{0xfc, 0xff, 0xfe, byte(i)})
	}
	return src
}

// FFmpegSource encodes real H264 and Opus so the muxed file can be probed.
func FFmpegSource(t *testing.T, seconds, fps int) clipSource {
	t.Helper()
	NeedFFmpeg(t)
	dir := t.TempDir()
	d := strconv.Itoa(seconds)
	run := func(args ...string) {
		if out, err := exec.Command("ffmpeg", append([]string{"-hide_banner", "-loglevel", "error", "-y"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg %v: %v\n%s", args, err, out)
		}
	}
	h264Path, oggPath := filepath.Join(dir, "v.h264"), filepath.Join(dir, "a.ogg")
	run("-f", "lavfi", "-i", "testsrc=s=320x240:r="+strconv.Itoa(fps)+":d="+d, "-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency",
		"-g", strconv.Itoa(fps), "-x264-params", "repeat-headers=1:threads=1:slices=1", "-f", "h264", h264Path)
	run("-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:d="+d, "-ac", "2", "-c:a", "libopus", "-frame_duration", "20", "-page_duration", "20000", oggPath)

	src := clipSource{fps: fps}
	data, err := os.ReadFile(h264Path)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := h264reader.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	var prefix []byte
	for {
		unit, err := reader.NextNAL()
		if err != nil {
			break
		}
		wire := append(append([]byte{}, startCode...), unit.Data...)
		if code := unit.Data[0] & 31; code == 1 || code == 5 {
			src.Video = append(src.Video, append(prefix, wire...))
			prefix = nil
		} else {
			prefix = append(prefix, wire...)
		}
	}
	file, err := os.Open(oggPath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	ogg, _, err := oggreader.NewWith(file)
	if err != nil {
		t.Fatal(err)
	}
	for {
		page, _, err := ogg.ParseNextPage()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if len(page) > 0 && !bytes.HasPrefix(page, []byte("OpusTags")) {
			src.audio = append(src.audio, page)
		}
	}
	if len(src.Video) < seconds*fps-2 || len(src.audio) < seconds*45 {
		t.Fatalf("source too short: %d frames, %d audio packets", len(src.Video), len(src.audio))
	}
	return src
}

// PionCamera answers the recorder's offer in-process and streams src once connected.
type PionCamera struct {
	T          *testing.T
	Source     clipSource
	WithAudio  bool
	AudioDelay time.Duration
	// dropEvery skips every Nth frame but keeps the RTP clock moving, like a camera that stamps
	// 25 fps and delivers fewer frames.
	DropEvery int
	// heard counts the audio packets the client sends the camera (talkback), and talkback keeps
	// their RTP headers and arrival times in arrival order.
	Heard    atomic.Int64
	talkMu   sync.Mutex
	talkback []rtp.Header
	talkAt   []time.Time
}

// talkbackHeaders copies the RTP headers of the talkback packets the camera has received.
func (c *PionCamera) TalkbackHeaders() []rtp.Header {
	c.talkMu.Lock()
	defer c.talkMu.Unlock()
	return append([]rtp.Header(nil), c.talkback...)
}

// talkbackArrivals copies when each talkback packet reached the camera.
func (c *PionCamera) TalkbackArrivals() []time.Time {
	c.talkMu.Lock()
	defer c.talkMu.Unlock()
	return append([]time.Time(nil), c.talkAt...)
}

func (c *PionCamera) Send(ctx context.Context, request *api.CreateMessageRequest, _ ...string) (*api.MessageRequest, error) {
	if request.Message.Header.Name != api.INTERFACE_PORTOS_RTC_SESSION_INITIATE_SESSION_WITH_OFFER {
		return &api.MessageRequest{Id: "disconnect", Status: api.MessageRequestStatusSUCCEEDED}, nil
	}
	offer := request.Message.Body["offer"].(map[string]interface{})["value"].(string)
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, err
	}
	video, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{
		MimeType: webrtc.MimeTypeH264, ClockRate: 90000,
		SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
	}, "video", "camera")
	if err != nil {
		return nil, err
	}
	if _, err = pc.AddTrack(video); err != nil {
		return nil, err
	}
	var audio *webrtc.TrackLocalStaticSample
	if c.WithAudio {
		if audio, err = webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "camera"); err != nil {
			return nil, err
		}
		if _, err = pc.AddTrack(audio); err != nil {
			return nil, err
		}
	}
	started := make(chan struct{})
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateConnected {
			close(started)
		}
	})
	pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Kind() != webrtc.RTPCodecTypeAudio {
			return
		}
		for {
			packet, _, err := track.ReadRTP()
			if err != nil {
				return
			}
			c.talkMu.Lock()
			c.talkback = append(c.talkback, packet.Header)
			c.talkAt = append(c.talkAt, time.Now())
			c.talkMu.Unlock()
			c.Heard.Add(1)
		}
	})
	if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}); err != nil {
		return nil, err
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return nil, err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err = pc.SetLocalDescription(answer); err != nil {
		return nil, err
	}
	<-gathered
	c.T.Cleanup(func() { _ = pc.Close() })
	go c.pump(started, video, audio)
	return &api.MessageRequest{Id: "initiate", Status: api.MessageRequestStatusSUCCEEDED, Results: []api.MessageRequestResult{{Message: &api.Message{
		Header: &api.MessageHeader{Namespace: api.INTERFACE_PORTOS_RTC_SESSION, Name: api.INTERFACE_PORTOS_RTC_SESSION_ANSWER_GENERATED_FOR_SESSION, Version: "1.0"},
		Body:   map[string]interface{}{"answer": map[string]interface{}{"value": pc.LocalDescription().SDP}},
	}}}}, nil
}

// Hold waits until the caller gives up, as a real session hold does while the subscriber is attached.
func (c *PionCamera) Hold(ctx context.Context, _ string) (*api.MessageRequestHoldEnd, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// pump sends each sample at its own time from the start, so the RTP clock keeps up with the wall
// clock. A ticker drops the ticks a loaded machine misses, which shortened the recorded clip.
func (c *PionCamera) pump(started <-chan struct{}, video, audio *webrtc.TrackLocalStaticSample) {
	<-started
	frame := time.Second / time.Duration(c.Source.fps)
	go func() {
		start := time.Now()
		pending := time.Duration(0)
		for i, unit := range c.Source.Video {
			time.Sleep(time.Until(start.Add(time.Duration(i+1) * frame)))
			pending += frame
			if c.DropEvery > 0 && i%c.DropEvery == c.DropEvery-1 {
				continue
			}
			if video.WriteSample(media.Sample{Data: unit, Duration: pending}) != nil {
				return
			}
			pending = 0
		}
	}()
	if audio == nil {
		return
	}
	time.Sleep(c.AudioDelay)
	start := time.Now()
	for i, packet := range c.Source.audio {
		time.Sleep(time.Until(start.Add(time.Duration(i+1) * opusFrame)))
		if audio.WriteSample(media.Sample{Data: packet, Duration: opusFrame}) != nil {
			return
		}
	}
}

type CameraClient struct {
	apiclient.Client
	Camera *PionCamera
}

func (c CameraClient) Messages() apiclient.MessagesClient { return c.Camera }

// Relay reports no relay, so the in-process camera connects directly.
func (c CameraClient) Relay() apiclient.RelayClient {
	return RelayClient{Err: errors.New("no relay in tests")}
}
