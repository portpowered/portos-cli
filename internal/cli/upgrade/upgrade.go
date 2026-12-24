// Package upgrade wires `port upgrade` into the command tree.
package upgrade

import (
	"github.com/portpowered/portos-cli/internal/cli/commandtree"
	commands "github.com/portpowered/portos-cli/internal/commands/upgrade"
	"github.com/spf13/cobra"
)

// UpgradeCommand wraps the upgrade command implementation.
type UpgradeCommand struct {
	command *commands.UpgradeCommand
}

// NewUpgradeCommand returns a new UpgradeCommand.
func NewUpgradeCommand(command *commands.UpgradeCommand) *UpgradeCommand {
	return &UpgradeCommand{command: command}
}

// Generate returns the cobra command for upgrade.
func (c *UpgradeCommand) Generate() *cobra.Command {
	return commandtree.Documented("port.upgrade", func(cmd *cobra.Command, args []string) error {
		params := commands.Params{Current: cmd.Root().Version, Check: commandtree.FlagSet(cmd, "check")}
		if len(args) > 0 {
			params.Target = args[0]
		}
		return c.command.Run(cmd.Context(), params)
	})
}
