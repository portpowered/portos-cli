package session

import (
	"time"

	commands "github.com/portpowered/portos-cli/internal/commands/session"
	"github.com/spf13/cobra"
)

// SessionGroupCommand is the `port session` group.
type SessionGroupCommand struct{}

// NewSessionGroupCommand creates the session group.
func NewSessionGroupCommand() *SessionGroupCommand { return &SessionGroupCommand{} }

// Generate returns the cobra command for the session group.
func (c *SessionGroupCommand) Generate() *cobra.Command {
	return &cobra.Command{
		Short: "Hold an endpoint through the local session host",
		Long: `Hold an endpoint through the local session host.

A hold owns a robot's remote-control session between commands: the first move
starts it, the host keeps it alive while the agent thinks, and the release ends
it, so an agent can send move after move without a start-session and
end-session each time. The hold prints a lease; pass it as --lease or PORTOS_LEASE.`,
	}
}

// SessionHoldCommand wraps `port session hold`.
type SessionHoldCommand struct {
	command *commands.SessionCommand
}

// NewSessionHoldCommand creates the hold command wrapper.
func NewSessionHoldCommand(command *commands.SessionCommand) *SessionHoldCommand {
	return &SessionHoldCommand{command: command}
}

// Generate returns the cobra command for hold.
func (c *SessionHoldCommand) Generate() *cobra.Command {
	var motion, camera, shared, listen, talk bool
	var deadMan time.Duration
	cmd := &cobra.Command{
		Short: "Open a hold on an endpoint and print its lease",
		Long: `Start the session host if needed, open a hold on the endpoint and print
{holdId, lease, endpointId, kinds, pose}.

The host ends the hold, sending the robot home, when no command arrives for
--dead-man, when the machine sleeps, or when the robot leaves remote control.`,
		Example: `  port session hold ep/AZAAAAAAcACAAAAAAAAAAQ --motion --dead-man 10m`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return c.command.Hold(cmd.Context(), commands.HoldParams{
				EndpointID: args[0], Motion: motion, Camera: camera, Shared: shared, Listen: listen, Talk: talk, DeadMan: deadMan,
			})
		},
	}
	cmd.Flags().BoolVar(&motion, "motion", false, "Hold the endpoint's remote-control session")
	cmd.Flags().BoolVar(&camera, "camera", false, "Hold the endpoint's camera session, so snapshots and play-audio under the lease skip opening a new one")
	cmd.Flags().BoolVar(&shared, "shared", false, "With --camera, attach to the endpoint's shared session so a call and this hold watch one camera; the hold has no talkback unless --talk, and ends when the session does")
	cmd.Flags().BoolVar(&listen, "listen", false, "With --camera, receive the camera's microphone and keep the last 2 minutes, so record adds sound and play-audio --listen records the reply")
	cmd.Flags().BoolVar(&talk, "talk", false, "With --camera --shared, send talkback into the shared session so play-audio works; refused as shared_audio_publisher_busy while a call already talks")
	cmd.Flags().DurationVar(&deadMan, "dead-man", 0, "End the hold after this long without a command (default 10m)")
	return cmd
}

// SessionStatusCommand wraps `port session status`.
type SessionStatusCommand struct {
	command *commands.SessionCommand
}

// NewSessionStatusCommand creates the status command wrapper.
func NewSessionStatusCommand(command *commands.SessionCommand) *SessionStatusCommand {
	return &SessionStatusCommand{command: command}
}

// Generate returns the cobra command for status.
func (c *SessionStatusCommand) Generate() *cobra.Command {
	return &cobra.Command{
		Short:   "Show the holds, with motion and camera state and how ended ones ended",
		Example: `  port session status`,
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := ""
			if len(args) == 1 {
				id = args[0]
			}
			return c.command.Status(cmd.Context(), id)
		},
	}
}

// SessionReleaseCommand wraps `port session release`.
type SessionReleaseCommand struct {
	command *commands.SessionCommand
}

// NewSessionReleaseCommand creates the release command wrapper.
func NewSessionReleaseCommand(command *commands.SessionCommand) *SessionReleaseCommand {
	return &SessionReleaseCommand{command: command}
}

// Generate returns the cobra command for release.
func (c *SessionReleaseCommand) Generate() *cobra.Command {
	return &cobra.Command{
		Short:   "Release a hold and send the robot home",
		Example: `  port session release hold-1`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return c.command.Release(cmd.Context(), args[0])
		},
	}
}
