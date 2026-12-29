package droid

import (
	"github.com/portpowered/portos-cli/internal/cli/commandtree"
	commands "github.com/portpowered/portos-cli/internal/commands/droid"
	"github.com/spf13/cobra"
)

// DroidCommands wraps the commands that control droid sessions.
type DroidCommands struct {
	droids *commands.DroidCommand
}

// NewDroidCommands returns a new DroidCommands.
func NewDroidCommands(droids *commands.DroidCommand) *DroidCommands {
	return &DroidCommands{droids: droids}
}

// Start returns the cobra command for droid start.
func (c *DroidCommands) Start() *cobra.Command {
	return commandtree.Documented("port.droid.start", func(cmd *cobra.Command, args []string) error {
		params := commands.StartParams{Endpoint: args[0], Progress: cmd.ErrOrStderr()}
		if cmd.Flags().Changed("tell") {
			instruction := commandtree.FlagValue(cmd, "tell")
			params.Instruction = &instruction
		}
		return c.droids.Start(cmd.Context(), params)
	})
}

// Status returns the cobra command for droid status.
func (c *DroidCommands) Status() *cobra.Command {
	return commandtree.Documented("port.droid.status", func(cmd *cobra.Command, args []string) error {
		if len(args) == 1 {
			return c.droids.Show(cmd.Context(), args[0])
		}
		return c.droids.List(cmd.Context(), commandtree.PageParams(cmd))
	})
}

// Tell returns the cobra command for droid tell.
func (c *DroidCommands) Tell() *cobra.Command {
	return commandtree.Documented("port.droid.tell", func(cmd *cobra.Command, args []string) error {
		return c.droids.Tell(cmd.Context(), args[0], args[1])
	})
}

// Stop returns the cobra command for droid stop.
func (c *DroidCommands) Stop() *cobra.Command {
	return commandtree.Documented("port.droid.stop", func(cmd *cobra.Command, args []string) error {
		return c.droids.Stop(cmd.Context(), args[0])
	})
}
