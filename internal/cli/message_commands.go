package cli

import (
	"fmt"
	"strconv"
	"time"

	"github.com/portpowered/portos-cli/internal/commands"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/spf13/cobra"
)

// MoveCliCommand wraps the move command implementation.
type MoveCliCommand struct {
	command *commands.MoveCommand
}

// NewMoveCliCommand returns a new MoveCliCommand.
func NewMoveCliCommand(command *commands.MoveCommand) *MoveCliCommand {
	return &MoveCliCommand{command: command}
}

// Generate returns the cobra command for move.
func (c *MoveCliCommand) Generate() *cobra.Command {
	command := &cobra.Command{
		Aliases: []string{"mv"},
		Short:   "Move a robot vacuum using human-readable instructions",
		Long: `Send movement instructions to a robot vacuum endpoint using the move grammar.

Instructions can specify direction and distance (forward, backward, left, right)
or rotation (rotate with degrees). Multiple instructions are comma-separated.

The command runs one remote-control session: start-session, one move per
instruction, then end-session. Each move is sent synchronously and its reply
(distanceMetres, turnedDegrees, pose) is printed. The run stops at the first
move that is not carried out (exit code 10), and the session is still ended.

Move grammar reference:
  forward <distance>     Move forward (e.g., forward 1m)
  backward <distance>    Move backward (e.g., backward 0.5m)
  left <distance>        Arc left (e.g., left 1m)
  right <distance>       Arc right (e.g., right 0.5m)
  rotate <degrees>       Rotate in place (e.g., rotate 90, rotate -45)

Distance units: m, meter, meters
Separate multiple instructions with commas.`,
		Example: `  # Move forward 1 meter
  port msg move ep/0abc "forward 1m"

  # Multi-step: forward, turn, forward
  port msg move ep/0abc "forward 1m, rotate 90, forward 0.5m"

  # Multiple arguments are joined
  port msg move ep/0abc "forward 1m" "rotate -90" "backward 0.5m"`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			params := commands.MoveParams{
				EndpointID:   args[0],
				Instructions: args[1:],
			}
			return c.command.Run(cmd.Context(), params)
		},
	}
	return command
}

// GenerateGoToPoint returns the cobra command for go-to-point, which shares the
// move command's implementation.
func (c *MoveCliCommand) GenerateGoToPoint() *cobra.Command {
	var frame string
	command := &cobra.Command{
		Short: "Send a robot vacuum to a map point by its own path planning",
		Long: `Send a robot vacuum to a point on its map, in metres, without cleaning.

Under a motion hold (pass the lease with --lease or PORTOS_LEASE) this is one
operation: the host ends remote control when it is on, sends go-to-point, waits
for the robot to arrive and prints the arrival pose. Remote control stays off
until the next move, which starts it again. The robot stops near the point, not
always on it. The frame is the relativeToGroupRouteId the robot's pose reports;
under a hold it may be left out.

Without a hold the message goes to Port OS as is. It replies once the robot has
started travelling, the robot must not be under remote control, and --frame is
required.`,
		Example: `  # Cross the room under a hold, then print the arrival pose as JSON
  port msg go-to-point ep/0abc 1.5 0 --lease "$PORTOS_LEASE" --json

  # Name the frame explicitly; put -- before a negative coordinate
  port msg go-to-point ep/0abc --frame 12345/map:0 --lease "$PORTOS_LEASE" -- -2 3.25`,
		Args: cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			x, err := strconv.ParseFloat(args[1], 64)
			if err != nil {
				return exitcode.NewInvalidArgument(fmt.Errorf("x %q is not a number of metres", args[1]))
			}
			y, err := strconv.ParseFloat(args[2], 64)
			if err != nil {
				return exitcode.NewInvalidArgument(fmt.Errorf("y %q is not a number of metres", args[2]))
			}
			return c.command.GoToPoint(cmd.Context(), commands.GoToPointParams{EndpointID: args[0], X: x, Y: y, Frame: frame})
		},
	}
	command.Flags().StringVar(&frame, "frame", "", "relativeToGroupRouteId of the frame the point uses (required without a hold)")
	return command
}

// GenerateStepPTZ returns the cobra command for step-ptz, which shares the move
// command's implementation.
func (c *MoveCliCommand) GenerateStepPTZ() *cobra.Command {
	var degrees float64
	command := &cobra.Command{
		Short: "Turn a held camera left, right, up or down by a step or by degrees",
		Long: `Turn a camera in the session of a camera hold, by one pan or tilt step or by
about --degrees. The camera rounds degrees to whole steps and stops at the end of
its range, so --degrees 360 turns it all the way to that end.

The reply says how far the camera turned and where it now points: pan in degrees
right of the left end and tilt in degrees up from the bottom end, once the camera
has been turned to an end in this session, and from the session start before
that. Turn to an end first (LEFT --degrees 360, DOWN --degrees 360) to know
exactly where the camera points.

Pass the hold's lease with --lease or PORTOS_LEASE. The host sends the turn in
the hold's own camera session, so there is no session ID to handle. Without a
live hold behind a lease the turn is refused with hold_lease_required (exit 13).
Take a snapshot after the turn to see the new view.`,
		Example: `  port msg step-ptz ep/0abc LEFT --degrees 360 --lease "$PORTOS_LEASE"
  port msg step-ptz ep/0abc UP --degrees 30 --lease "$PORTOS_LEASE"
  port msg step-ptz ep/0abc RIGHT --lease "$PORTOS_LEASE"`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return c.command.StepPTZ(cmd.Context(), commands.StepPTZParams{EndpointID: args[0], Direction: args[1], Degrees: degrees})
		},
	}
	command.Flags().Float64Var(&degrees, "degrees", 0, "about how far to turn, 1 to 360; 360 turns to the end (default one step)")
	return command
}

// GenerateMovePTZ returns the cobra command for move-ptz, which shares the move
// command's implementation.
func (c *MoveCliCommand) GenerateMovePTZ() *cobra.Command {
	var speed, seconds float64
	command := &cobra.Command{
		Short: "Turn a held camera continuously left, right, up or down",
		Long: `Turn a camera continuously in the session of a camera hold, at --speed (a
fraction of full speed, default full) for --seconds.

With --seconds the reply comes once the camera has stopped and says how far it
turned and where it points; sub-second turns are fine. Without --seconds the reply
comes as soon as the camera turns and says the axis is still turning; it keeps
turning until stop-ptz, another move-ptz or step-ptz on that axis, or the end of
its range. A pan and a tilt can run at once, so LEFT and UP together turn the
camera diagonally. --seconds 60 turns to the end of the range in that direction.

Pass the hold's lease with --lease or PORTOS_LEASE. The host sends the turn in
the hold's own camera session, so there is no session ID to handle. Without a
live hold behind a lease the turn is refused with hold_lease_required (exit 13).`,
		Example: `  port msg move-ptz ep/0abc LEFT --seconds 60 --lease "$PORTOS_LEASE"
  port msg move-ptz ep/0abc RIGHT --seconds 0.5 --lease "$PORTOS_LEASE"
  port msg move-ptz ep/0abc UP --speed 0.5 --lease "$PORTOS_LEASE"`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return c.command.MovePTZ(cmd.Context(), commands.MovePTZParams{EndpointID: args[0], Direction: args[1], Speed: speed, Seconds: seconds})
		},
	}
	command.Flags().Float64Var(&speed, "speed", 0, "fraction of full speed, 0.1 to 1 (default full speed)")
	command.Flags().Float64Var(&seconds, "seconds", 0, "how long to turn, 0.1 to 60 (default until stop-ptz or the end of the range)")
	return command
}

// GenerateStopPTZ returns the cobra command for stop-ptz, which shares the move
// command's implementation.
func (c *MoveCliCommand) GenerateStopPTZ() *cobra.Command {
	var axis string
	command := &cobra.Command{
		Short: "Stop a held camera's continuous turn",
		Long: `Stop the continuous turn a move-ptz started on one axis, or on both without
--axis. The reply says how far the camera turned and where it now points.

Pass the hold's lease with --lease or PORTOS_LEASE.`,
		Example: `  port msg stop-ptz ep/0abc --lease "$PORTOS_LEASE"
  port msg stop-ptz ep/0abc --axis PAN --lease "$PORTOS_LEASE"`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return c.command.StopPTZ(cmd.Context(), commands.StopPTZParams{EndpointID: args[0], Axis: axis})
		},
	}
	command.Flags().StringVar(&axis, "axis", "", "PAN or TILT (default both)")
	return command
}

// SnapshotCommand wraps the snapshot command implementation.
type SnapshotCommand struct {
	command *commands.SnapshotCommand
}

// NewSnapshotCommand returns a new SnapshotCommand.
func NewSnapshotCommand(command *commands.SnapshotCommand) *SnapshotCommand {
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

			params := commands.SnapshotParams{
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

// PlayAudioCliCommand wraps the play-audio command implementation.
type PlayAudioCliCommand struct {
	command *commands.PlayAudioCommand
}

// NewPlayAudioCliCommand returns a new PlayAudioCliCommand.
func NewPlayAudioCliCommand(command *commands.PlayAudioCommand) *PlayAudioCliCommand {
	return &PlayAudioCliCommand{command: command}
}

// Generate returns the cobra command for play-audio.
func (c *PlayAudioCliCommand) Generate() *cobra.Command {
	command := &cobra.Command{
		Short: "Play audio on an endpoint, and record what it hears back",
		Long: `Plays audio on an endpoint's speaker: a file (--file) or speech generated from text (--text,
by --speech-model on --speech-endpoint, an endpoint with speech-audio-generation).

Under a camera hold (session hold --camera, with the lease) the clip goes through the held camera
session: the CLI converts it to Ogg/Opus with ffmpeg when it is not Ogg already, and the reply
comes once it starts. A shared camera hold plays only with --talk. Otherwise it is the
media-player/play-audio message, and Port OS converts the audio. Clips are at most 60 seconds on
a robot; a second clip while one plays is refused as busy (exit 12).

--listen N records the camera's microphone from the moment the clip is sent until N seconds after
it ends, to --output, and reports when the clip started and ended, when the first audio arrived,
and the recording's mean and peak level. It needs a hold opened with --listen.

Before 09:00 local time play-audio refuses (exit 2) so an overnight script stays quiet; pass
--allow-quiet-hours to play anyway.`,
		Example: `port message play-audio ep/a1b2c3d4 --file ./hello.ogg
port message play-audio ep/a1b2c3d4 --text "Alexa, what time is it?" --speech-endpoint ep/tts --speech-model tts-1 --listen 10 --output reply.wav`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			flags := cmd.Flags()
			params := commands.PlayAudioParams{EndpointID: args[0]}
			params.FilePath, _ = flags.GetString("file")
			params.Title, _ = flags.GetString("title")
			params.Text, _ = flags.GetString("text")
			params.Voice, _ = flags.GetString("voice")
			params.SpeechEndpoint, _ = flags.GetString("speech-endpoint")
			params.SpeechModel, _ = flags.GetString("speech-model")
			params.OutputPath, _ = flags.GetString("output")
			params.AllowQuietHours, _ = flags.GetBool("allow-quiet-hours")
			listen, _ := flags.GetFloat64("listen")
			params.Listen = time.Duration(listen * float64(time.Second))
			return c.command.Run(cmd.Context(), params)
		},
	}
	command.Flags().StringP("file", "f", "", "Audio file to play (.ogg, .opus, .mp3, .wav, .m4a, .aac, .flac)")
	command.Flags().String("text", "", "Text to speak, generated by --speech-model on --speech-endpoint")
	command.Flags().String("voice", "", "Voice for --text, as the speech model names it")
	command.Flags().String("speech-endpoint", "", "Endpoint with speech-audio-generation that speaks --text")
	command.Flags().String("speech-model", "", "Speech model for --text (see query-models on the speech endpoint)")
	command.Flags().String("title", "", "Now-playing name for endpoints with a display")
	command.Flags().Float64("listen", 0, "Under a listening camera hold, record the camera's microphone until this many seconds after the clip ends (at most 300)")
	command.Flags().StringP("output", "o", "", "Where --listen writes what the camera heard (.ogg, .opus, .wav, .mp3, .m4a, .flac)")
	command.Flags().Bool("allow-quiet-hours", false, "Play before 09:00 local time")
	return command
}

// RecordCommand wraps the record command implementation.
type RecordCommand struct {
	command *commands.RecordCommand
}

// NewRecordCommand returns a new RecordCommand.
func NewRecordCommand(command *commands.RecordCommand) *RecordCommand {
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

			params := commands.RecordParams{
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

// BridgeCommand wraps the bridge command implementation.
type BridgeCommand struct {
	command *commands.BridgeCommand
}

// NewBridgeCommand returns a new BridgeCommand.
func NewBridgeCommand(command *commands.BridgeCommand) *BridgeCommand {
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
			return c.command.Run(cmd.Context(), commands.BridgeParams{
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

// AvatarCommand wraps the avatar command implementation.
type AvatarCommand struct {
	command *commands.AvatarCommand
}

// NewAvatarCommand returns a new AvatarCommand.
func NewAvatarCommand(command *commands.AvatarCommand) *AvatarCommand {
	return &AvatarCommand{command: command}
}

// Generate returns the cobra command for avatar.
func (c *AvatarCommand) Generate() *cobra.Command {
	command := &cobra.Command{
		Short:   "Talk with an Anam avatar on a TV, voiced by GPT-Live through the local Codex",
		Long:    `Plays an Anam avatar full screen on the TV's rtc-viewer and voices it with a GPT-Live call made by the local codex app-server (signed in with ChatGPT). The microphone (or a recorded question) goes to GPT-Live; GPT-Live's reply is decoded and sent to Anam, which lip-syncs the avatar to it (audio passthrough). The TV connects to Anam itself: it makes the offer, this computer passes it to Anam and returns Anam's answer, and the avatar's video and voice go from Anam to the TV without passing through this computer (Port OS TV app 0.12.0 or later). --forward makes this computer Anam's peer and relays the avatar's media to the TV instead, for an older TV app. --local-audio plays the avatar's voice on this computer's default sound output (headphones, with their microphone as --microphone) and the TV shows only the video; it forwards, and with Port OS TV app 0.13.0 or later it holds each sound until the TV draws the matching picture (the TV reports its video delay on a playout data channel; --speaker-latency subtracts the sound output's own delay). The Anam API key comes from --anam-key-file or ANAM_API_KEY. Needs ffmpeg for the voice input, and ffplay for --local-audio. --record DIR records when each stream's audio, video and events arrived (the voice input, GPT-Live's reply and events, the audio sent to Anam, and with --forward the avatar's audio and video) and writes DIR/report.html: a timing graph, each turn's delays and lip-sync checks; --report-only with --record DIR analyses an earlier recording again. Runs for --duration seconds or until Ctrl-C. Keep the microphone away from the TV's speakers, or GPT-Live hears the avatar and interrupts it.`,
		Example: `port msg avatar <tv-endpoint> --anam-key-file ./anam.key --microphone "Microphone (USB Audio)" --duration 300`,
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			flags := cmd.Flags()
			str := func(name string) string { v, _ := flags.GetString(name); return v }
			if reportOnly, _ := flags.GetBool("report-only"); reportOnly {
				return c.command.Report(str("record"))
			}
			if len(args) != 1 {
				return fmt.Errorf("name the TV endpoint")
			}
			durationSec, _ := flags.GetInt("duration")
			relayOnly, _ := flags.GetBool("relay-only")
			forward, _ := flags.GetBool("forward")
			localAudio, _ := flags.GetBool("local-audio")
			speakerLatency, _ := flags.GetInt("speaker-latency")
			return c.command.Run(cmd.Context(), commands.AvatarParams{
				TVID: args[0], AvatarID: str("avatar"), AvatarModel: str("avatar-model"), KeyFile: str("anam-key-file"),
				Microphone: str("microphone"), InputFile: str("input-file"), Voice: str("voice"), Prompt: str("prompt"),
				Model: str("model"), CodexPath: str("codex"), Duration: time.Duration(durationSec) * time.Second, RelayOnly: relayOnly,
				Forward: forward, LocalAudio: localAudio, RecordDir: str("record"),
				SpeakerLatency: time.Duration(speakerLatency) * time.Millisecond,
			})
		},
	}
	flags := command.Flags()
	flags.String("avatar", "30fa96d0-26c4-4e55-94a0-517025942e18", "Anam avatar ID (default: Cara, desk)")
	flags.String("avatar-model", "", "Anam avatar model (default: cara-4.1-express)")
	flags.String("anam-key-file", "", "File holding the Anam API key (default: ANAM_API_KEY)")
	flags.String("microphone", "", "Microphone device name (Windows dshow), as ffmpeg -list_devices true -f dshow -i dummy lists it")
	flags.String("input-file", "", "A recorded question to send instead of the microphone; silence follows it")
	flags.String("voice", "", "GPT-Live v3 voice (default: the model's)")
	flags.String("prompt", "", "Instructions for the voice model (default: short spoken replies)")
	flags.String("model", "", "GPT-Live model (default: gpt-live-1.1-codex)")
	flags.String("codex", "", "The codex binary (default: codex on PATH)")
	flags.IntP("duration", "d", 300, "How long to talk, in seconds")
	flags.Bool("forward", false, "Relay the avatar's media through this computer (for a TV app before 0.12.0)")
	flags.Bool("local-audio", false, "Play the avatar's voice on this computer's default sound output; the TV shows only the video (implies --forward)")
	flags.Int("speaker-latency", 0, "With --local-audio, the sound output's own delay in ms (a wireless headset's, say): the voice waits that much less for the TV's picture")
	flags.Bool("relay-only", false, "With --forward, reach the TV only through the Port OS relay")
	flags.String("record", "", "Record every stream's timing, audio and video into this directory and write report.html, a timing graph with sync checks")
	flags.Bool("report-only", false, "Analyse the recording in --record again and rewrite its report, without running the avatar or naming a TV")
	return command
}
