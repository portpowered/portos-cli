package bridge

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/portpowered/portos-cli/internal/commands/capture"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/logging"
	"github.com/portpowered/portos-cli/internal/output"
	"go.uber.org/zap"
)

// BridgeCommand handles `port message bridge <camera-id> --to <endpoint> | --to-local <target>`.
type BridgeCommand struct {
	recorder       *capture.Recorder
	formatter      output.Formatter
	logger         *logging.LoggerRef
	configProvider *config.ManagerProvider
}

// NewBridgeCommand creates a new bridge command.
func NewBridgeCommand(recorder *capture.Recorder, formatter output.Formatter, logger *logging.LoggerRef, configProvider *config.ManagerProvider) *BridgeCommand {
	return &BridgeCommand{recorder: recorder, formatter: formatter, logger: logger, configProvider: configProvider}
}

// Run relays the camera to the receiver until the duration ends or ctx is cancelled (Ctrl-C).
func (c *BridgeCommand) Run(ctx context.Context, params BridgeParams) error {
	params.SessionDomain = "cli"
	if manager, err := c.configProvider.GetManager(); err == nil {
		if cfg, err := manager.LoadConfig(); err == nil && cfg.APIBaseURL != "" {
			if u, err := url.Parse(cfg.APIBaseURL); err == nil && u.Host != "" {
				params.SessionDomain = u.Hostname()
			}
		}
	}
	c.logger.Logger().Info("starting bridge", zap.String("camera", params.CameraID), zap.String("receiver", params.ReceiverID),
		zap.String("local_receiver", params.LocalReceiver), zap.Duration("duration", params.Duration))
	stats, err := Bridge(ctx, c.recorder, params)
	if err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	if c.formatter.IsJSON() {
		return c.formatter.Print(stats)
	}
	return c.formatter.Print(fmt.Sprintf("Bridged %s for %s: %d video packets (%s), %d camera audio packets, %d receiver audio packets, %d keyframe requests",
		params.CameraID, time.Duration(stats.DurationSecond)*time.Second, stats.VideoPackets, stats.VideoCodec, stats.CameraAudio, stats.ReceiverAudio, stats.KeyframeAsks))
}
