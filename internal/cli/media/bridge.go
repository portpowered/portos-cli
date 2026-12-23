package media

import (
	"time"

	"github.com/portpowered/portos-cli/internal/commands/bridge"
	"github.com/spf13/cobra"
)

// BridgeCommand wraps the bridge command implementation.
type BridgeCommand struct {
	command *bridge.BridgeCommand
}

// NewBridgeCommand returns a new BridgeCommand.
func NewBridgeCommand(command *bridge.BridgeCommand) *BridgeCommand {
	return &BridgeCommand{command: command}
}

// Generate returns the cobra command for bridge.
func (c *BridgeCommand) Generate() *cobra.Command {
	command := &cobra.Command{
		Short:   "Relay a camera's live view to an RTC receiver, such as a Port OS Desktop computer",
		Long:    `Opens an RTC session with the camera and a second one with the receiver, and relays between them: the camera's video and microphone go to the receiver, and the receiver's audio goes to the camera's speaker. Video is relayed as it is, without transcoding. The receiver is an endpoint (--to) or a Port OS Desktop device on this computer (--to-local, reached with portos devices control). Runs for --duration seconds or until Ctrl-C. A short-lived testing relay, not a media server.`,
		Example: `port msg bridge ep0 --to-local "This computer (live view)" --duration 120`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			to, _ := cmd.Flags().GetString("to")
			toLocal, _ := cmd.Flags().GetString("to-local")
			portos, _ := cmd.Flags().GetString("portos")
			durationSec, _ := cmd.Flags().GetInt("duration")
			relayOnly, _ := cmd.Flags().GetBool("relay-only")
			return c.command.Run(cmd.Context(), bridge.BridgeParams{
				CameraID: args[0], ReceiverID: to, LocalReceiver: toLocal, PortosPath: portos,
				Duration: time.Duration(durationSec) * time.Second, RelayOnly: relayOnly,
			})
		},
	}
	command.Flags().String("to", "", "Receiver endpoint ID")
	command.Flags().String("to-local", "", "Receiver device target on this computer's Port OS Desktop")
	command.Flags().String("portos", "", "The portos binary for --to-local (default: portos on PATH)")
	command.Flags().IntP("duration", "d", 120, "How long to relay, in seconds")
	command.Flags().Bool("relay-only", false, "Connect only through the Port OS relay (for networks without UDP)")
	return command
}
