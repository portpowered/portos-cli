package serve

import (
	"errors"
	"os"

	commands "github.com/portpowered/portos-cli/internal/commands/serve"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// ServeCommand wraps the serve subcommand.
type ServeCommand struct {
	command *commands.ServeCommand
	profile *config.ManagerProvider
}

// NewServeCommand creates a new ServeCommand.
func NewServeCommand(command *commands.ServeCommand, profile *config.ManagerProvider) *ServeCommand {
	return &ServeCommand{command: command, profile: profile}
}

// Generate returns the cobra command for serve.
func (c *ServeCommand) Generate() *cobra.Command {
	var endpointID string

	cmd := &cobra.Command{
		Use:   "serve",
		Args:  cobra.NoArgs,
		Short: "Start a persistent WebSocket connection to Port OS",
		Long: `Start a persistent WebSocket connection to Port OS to receive dispatched events.

Use port auth login --device --events to pair this profile. A paired
listener prints one JSON message per line. Add --allow-send at login
to send messages by writing JSON lines on stdin. Closing stdin keeps
the listener open. The server verifies the pairing.

The connection is kept alive and is opened again after a network loss, a
server restart or sleep, for as long as it takes. A paired listener reports
that on stderr. After a gap of up to 30 minutes, one late message arrives if
a switch ended in a different state. Changes that cancelled out, and changes
in a longer gap, are not sent. A press or motion in a gap is usually lost, but
one from the last two minutes can still arrive. Read the device's current state
after a reconnect. It exits with status 3 when the pairing was revoked or
expired.

Use Ctrl+C (SIGINT) or SIGTERM to gracefully shut down.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			listener, readOnly, err := c.profile.ListenerProfile()
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("endpoint-id") {
				if endpointID == "" || (listener != "" && listener != endpointID) {
					return exitcode.NewInvalidArgument(errors.New("--endpoint-id must match this profile's listener endpoint"))
				}
				listener = endpointID
			}
			params := commands.ServeParams{
				Input: cmd.InOrStdin(), Output: cmd.OutOrStdout(), Notices: cmd.ErrOrStderr(),
				EndpointID: listener, ReadOnly: readOnly, PairCommand: c.profile.PairCommand(),
			}
			// A listener that may not send has nothing to read from a terminal, and a shell suspends a
			// background job that tries.
			if in, ok := params.Input.(*os.File); ok && readOnly && term.IsTerminal(int(in.Fd())) {
				params.Input = nil
			}
			return c.command.Serve(cmd.Context(), params)
		},
	}

	cmd.Flags().StringVar(&endpointID, "endpoint-id", "", "Use the paired endpoint message protocol for this listener")

	return cmd
}
