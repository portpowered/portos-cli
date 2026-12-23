package simulator

import (
	"github.com/portpowered/portos-cli/internal/cli/commandtree"
	commands "github.com/portpowered/portos-cli/internal/commands/simulator"
	"github.com/spf13/cobra"
)

// SimulatorCommands wraps the commands that manage simulated devices.
type SimulatorCommands struct {
	simulators *commands.SimulatorCommand
}

// NewSimulatorCommands returns a new SimulatorCommands.
func NewSimulatorCommands(simulators *commands.SimulatorCommand) *SimulatorCommands {
	return &SimulatorCommands{simulators: simulators}
}

// List returns the cobra command for simulator list.
func (c *SimulatorCommands) List() *cobra.Command {
	return commandtree.Documented("port.simulator.list", func(cmd *cobra.Command, _ []string) error {
		return c.simulators.List(cmd.Context(), commandtree.PageParams(cmd))
	})
}

// Show returns the cobra command for simulator show.
func (c *SimulatorCommands) Show() *cobra.Command {
	return commandtree.Documented("port.simulator.show", func(cmd *cobra.Command, args []string) error {
		return c.simulators.Show(cmd.Context(), args[0])
	})
}

// Create returns the cobra command for simulator create.
func (c *SimulatorCommands) Create() *cobra.Command {
	return commandtree.Documented("port.simulator.create", func(cmd *cobra.Command, args []string) error {
		return c.simulators.Create(cmd.Context(), commands.SimulatorCreateParams{
			Name: args[0], DeviceType: args[1], Configuration: commandtree.FlagValue(cmd, "configuration"), IdempotencyKey: commandtree.FlagValue(cmd, "idempotency-key"),
		})
	})
}

// Delete returns the cobra command for simulator delete.
func (c *SimulatorCommands) Delete() *cobra.Command {
	return commandtree.Documented("port.simulator.delete", func(cmd *cobra.Command, args []string) error {
		return c.simulators.Delete(cmd.Context(), commandtree.DeleteParams(cmd, args[0]))
	})
}
