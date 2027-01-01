package droid

import (
	"fmt"
	"time"

	"github.com/portpowered/portos-cli/internal/cli/commandtree"
	commands "github.com/portpowered/portos-cli/internal/commands/droid"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/spf13/cobra"
)

// DroidCommands wraps the commands that control droids and their sessions.
type DroidCommands struct {
	droids *commands.DroidCommand
}

// NewDroidCommands returns a new DroidCommands.
func NewDroidCommands(droids *commands.DroidCommand) *DroidCommands {
	return &DroidCommands{droids: droids}
}

// Create returns the cobra command for droid create.
func (c *DroidCommands) Create() *cobra.Command {
	return commandtree.Documented("port.droid.create", func(cmd *cobra.Command, _ []string) error {
		return c.droids.Create(cmd.Context(), commands.CreateParams{
			Settings: settings(cmd), Runtime: commandtree.FlagValue(cmd, "runtime"), IdempotencyKey: commandtree.FlagValue(cmd, "idempotency-key"),
		})
	})
}

// List returns the cobra command for droid list.
func (c *DroidCommands) List() *cobra.Command {
	return commandtree.Documented("port.droid.list", func(cmd *cobra.Command, _ []string) error {
		return c.droids.ListDroids(cmd.Context(), commandtree.PageParams(cmd))
	})
}

// Show returns the cobra command for droid show.
func (c *DroidCommands) Show() *cobra.Command {
	return commandtree.Documented("port.droid.show", func(cmd *cobra.Command, args []string) error {
		return c.droids.ShowDroid(cmd.Context(), args[0])
	})
}

// Edit returns the cobra command for droid edit.
func (c *DroidCommands) Edit() *cobra.Command {
	return commandtree.Documented("port.droid.edit", func(cmd *cobra.Command, args []string) error {
		return c.droids.Edit(cmd.Context(), commands.EditParams{
			Settings: settings(cmd), ID: args[0], IdempotencyKey: commandtree.FlagValue(cmd, "idempotency-key"),
		})
	})
}

// Delete returns the cobra command for droid delete.
func (c *DroidCommands) Delete() *cobra.Command {
	return commandtree.Documented("port.droid.delete", func(cmd *cobra.Command, args []string) error {
		return c.droids.Delete(cmd.Context(), commandtree.DeleteParams(cmd, args[0]))
	})
}

// settings reads the flags that droid create and edit share.
func settings(cmd *cobra.Command) commands.Settings {
	given := func(name string) *string {
		if !cmd.Flags().Changed(name) {
			return nil
		}
		value := commandtree.FlagValue(cmd, name)
		return &value
	}
	return commands.Settings{
		Name: given("name"), Instructions: given("instructions"), InstructionsFile: given("instructions-file"), Effort: given("effort"),
		Apps: given("apps"), Account: given("account"),
		Greeting: given("greeting"), Voice: given("voice"), SpeechEagerness: given("speech-eagerness"),
	}
}

// Start returns the cobra command for droid start.
func (c *DroidCommands) Start() *cobra.Command {
	return commandtree.Documented("port.droid.start", func(cmd *cobra.Command, args []string) error {
		params := commands.StartParams{Endpoint: args[0], Droid: commandtree.FlagValue(cmd, "droid"), Progress: cmd.ErrOrStderr()}
		if cmd.Flags().Changed("tell") {
			instruction := commandtree.FlagValue(cmd, "tell")
			params.Instruction = &instruction
		}
		if value := commandtree.FlagValue(cmd, "max-time"); value != "" {
			var err error
			if params.MaxTime, err = time.ParseDuration(value); err != nil || params.MaxTime <= 0 {
				return exitcode.NewInvalidArgument(fmt.Errorf("--max-time must be a duration such as 3m or 24h, not %q", value))
			}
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
		return c.droids.List(cmd.Context(), commands.ListParams{
			PageParams: commandtree.PageParams(cmd), All: commandtree.FlagSet(cmd, "all"), Droid: commandtree.FlagValue(cmd, "droid"),
		})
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

// Pause returns the cobra command for droid pause.
func (c *DroidCommands) Pause() *cobra.Command {
	return commandtree.Documented("port.droid.pause", func(cmd *cobra.Command, args []string) error {
		return c.droids.Pause(cmd.Context(), args[0])
	})
}

// Resume returns the cobra command for droid resume.
func (c *DroidCommands) Resume() *cobra.Command {
	return commandtree.Documented("port.droid.resume", func(cmd *cobra.Command, args []string) error {
		return c.droids.Resume(cmd.Context(), args[0])
	})
}
