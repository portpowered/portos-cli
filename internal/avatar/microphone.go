package avatar

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"

	"github.com/pion/opus"
	"github.com/portpowered/portos-cli/internal/timeline"
	"go.uber.org/zap"
)

const (
	frameDuration = 20 * time.Millisecond
	// frameBytes is 20 ms of 48 kHz mono 16-bit PCM, the one frame the Opus encoder takes.
	frameBytes  = 48000 / 50 * 2
	micBitrate  = 32000
	maxOpusSize = 1500
)

// microphone runs ffmpeg on the voice input and sends 20 ms Opus frames. When a file input ends,
// it keeps sending silence in real time, so GPT-Live hears the turn end and the call stays fed.
type microphone struct {
	cmd    *exec.Cmd
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

// record, when not nil, gets the PCM as it is encoded.
func startMicrophone(ctx context.Context, input []string, record *timeline.AudioStream, send func(opus []byte), logger *zap.Logger) (*microphone, error) {
	encoder, err := opus.NewEncoder(opus.WithSampleRate(48000), opus.WithChannels(1), opus.WithBitrate(micBitrate), opus.WithApplication(opus.ApplicationVoIP))
	if err != nil {
		return nil, fmt.Errorf("opus encoder: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	args := append([]string{"-hide_banner", "-loglevel", "error", "-nostdin"}, input...)
	args = append(args, "-ac", "1", "-ar", "48000", "-f", "s16le", "pipe:1")
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("start ffmpeg for the voice input: %w", err)
	}
	m := &microphone{cmd: cmd, cancel: cancel, done: make(chan struct{})}
	go m.pump(ctx, bufio.NewReaderSize(stdout, frameBytes*8), encoder, record, send, logger)
	return m, nil
}

func (m *microphone) pump(ctx context.Context, in io.Reader, encoder *opus.Encoder, record *timeline.AudioStream, send func([]byte), logger *zap.Logger) {
	defer close(m.done)
	frame := make([]byte, frameBytes)
	out := make([]byte, maxOpusSize)
	encode := func() {
		record.WriteS16LE(frame)
		n, err := encoder.Encode(frame, out)
		if err == nil && n > 0 {
			send(append([]byte(nil), out[:n]...))
		}
	}
	for {
		if _, err := io.ReadFull(in, frame); err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) && ctx.Err() == nil {
				logger.Warn("voice input", zap.Error(err))
			}
			break
		}
		encode()
	}
	if ctx.Err() != nil {
		return
	}
	logger.Info("voice input ended: sending silence")
	clear(frame)
	ticker := time.NewTicker(frameDuration)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			encode()
		}
	}
}

func (m *microphone) stop() {
	m.once.Do(func() {
		m.cancel()
		_ = m.cmd.Wait()
		<-m.done
	})
}
