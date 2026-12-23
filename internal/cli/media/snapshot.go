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
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			outputPath, _ := cmd.Flags().GetString("output")
			relayOnly, _ := cmd.Flags().GetBool("relay-only")

			params := record.SnapshotParams{
				EndpointID: args[0],
				OutputPath: outputPath,
				RelayOnly:  relayOnly,
			}
			return c.command.Run(ctx, params)
		},
	}

	command.Flags().StringP("output", "o", "", "Output path for the snapshot")
	command.Flags().Bool("relay-only", false, "Connect only through the Port OS relay (for networks without UDP)")

	return command
}
