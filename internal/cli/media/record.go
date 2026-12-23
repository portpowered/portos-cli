package media

import (
	"time"

	"github.com/portpowered/portos-cli/internal/commands/record"
	"github.com/spf13/cobra"
)

// RecordCommand wraps the record command implementation.
type RecordCommand struct {
	command *record.RecordCommand
}

// NewRecordCommand returns a new RecordCommand.
func NewRecordCommand(command *record.RecordCommand) *RecordCommand {
	return &RecordCommand{command: command}
}

// Generate returns the cobra command for record.
func (c *RecordCommand) Generate() *cobra.Command {
	command := &cobra.Command{
		Aliases: []string{"rec"},
		Short:   "Record video and audio from an endpoint",
		Long:    `Establishes an RTC session and records video, with sound when the device sends it, for the specified duration to a file. Playback runs at real speed for the true length. The container follows the extension: .mp4 and .mov (audio encoded as AAC), .mkv (everything copied), .webm (VP8 video only). A device with no audio track is saved video-only and the result says so. Under a camera hold (session hold --camera, with the lease) it records the held camera instead, without opening a camera session of its own, for at most 600 seconds; the clip has sound only when the hold listens (session hold --camera --listen), because otherwise the held camera never turns the microphone on. --audio-only writes just the sound to an audio file (.ogg, .opus, .wav, .mp3, .m4a, .flac). While a camera hold is live, record needs its lease.`,
		Example: `port msg record ep0 --output ./file.mp4 --duration 30
port msg record ep0 --audio-only --output ./room.wav --duration 10`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			outputPath, _ := cmd.Flags().GetString("output")
			durationSec, _ := cmd.Flags().GetInt("duration")
			relayOnly, _ := cmd.Flags().GetBool("relay-only")
			audioOnly, _ := cmd.Flags().GetBool("audio-only")

			params := record.RecordParams{
				EndpointID: args[0],
				OutputPath: outputPath,
				Duration:   time.Duration(durationSec) * time.Second,
				RelayOnly:  relayOnly,
				AudioOnly:  audioOnly,
			}
			return c.command.Run(ctx, params)
		},
	}

	command.Flags().StringP("output", "o", "", "Output path for the recording; the extension picks the container (.mp4, .mov, .mkv, .webm)")
	command.MarkFlagRequired("output")
	command.Flags().IntP("duration", "d", 0, "Recording duration in seconds")
	command.MarkFlagRequired("duration")
	command.Flags().Bool("relay-only", false, "Connect only through the Port OS relay (for networks without UDP)")
	command.Flags().Bool("audio-only", false, "Write only the sound, to .ogg, .opus, .wav, .mp3, .m4a or .flac; under a camera hold the hold must listen (session hold --camera --listen)")

	return command
}
