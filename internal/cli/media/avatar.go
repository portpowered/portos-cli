package media

import (
	"fmt"
	"time"

	"github.com/portpowered/portos-cli/internal/commands/avatar"
	"github.com/spf13/cobra"
)

// AvatarCommand wraps the avatar command implementation.
type AvatarCommand struct {
	command *avatar.AvatarCommand
}

// NewAvatarCommand returns a new AvatarCommand.
func NewAvatarCommand(command *avatar.AvatarCommand) *AvatarCommand {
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
			return c.command.Run(cmd.Context(), avatar.AvatarParams{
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
