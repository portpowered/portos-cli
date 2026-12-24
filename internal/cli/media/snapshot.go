package media

import (
	"github.com/portpowered/portos-cli/internal/commands/record"
	"github.com/spf13/cobra"
)

// SnapshotCommand wraps the snapshot command implementation.
type SnapshotCommand struct {
	command *record.SnapshotCommand
}

// NewSnapshotCommand returns a new SnapshotCommand.
func NewSnapshotCommand(command *record.SnapshotCommand) *SnapshotCommand {
	return &SnapshotCommand{command: command}
}

// Generate returns the cobra command for snapshot.
func (c *SnapshotCommand) Generate() *cobra.Command {
	command := &cobra.Command{
		Aliases: []string{"snap"},
		Short:   "Capture snapshots from endpoints",
		Long: `Attempts to take a snapshot image for an endpoint.

Under a camera hold, a snapshot sent while a play-audio clip plays waits until the clip has
finished, because one taken mid-clip garbles what the camera's speaker says.`,
		Example: `port msg snap ep-123`,
		Args:    cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			relayOnly, _ := cmd.Flags().GetBool("relay-only")

			params := record.SnapshotParams{
				EndpointID: args[0],
				OutputPath: snapshotOutputPath(cmd, args),
				RelayOnly:  relayOnly,
			}
			return c.command.Run(ctx, params)
		},
	}

	command.Flags().StringP("output", "o", "", "Output path for the snapshot")
	command.Flags().Bool("relay-only", false, "Connect only through the Port OS relay (for networks without UDP)")

	return command
}

// snapshotOutputPath is --output, or else the argument after the endpoint; empty means stdout.
func snapshotOutputPath(cmd *cobra.Command, args []string) string {
	path, _ := cmd.Flags().GetString("output")
	if path == "" && len(args) > 1 {
		return args[1]
	}
	return path
}
