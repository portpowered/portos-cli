// Package linkedaccount wraps the commands for connected provider accounts.
package linkedaccount

import (
	"github.com/portpowered/portos-cli/internal/cli/commandtree"
	commands "github.com/portpowered/portos-cli/internal/commands/linkedaccount"
	"github.com/spf13/cobra"
)

// Commands builds the account command group.
type Commands struct{ command *commands.Command }

// NewCommands returns the account command group.
func NewCommands(command *commands.Command) *Commands { return &Commands{command: command} }

// Group returns the account group with its subcommands.
func (c *Commands) Group() commandtree.CommandPath {
	group := commandtree.NewPath("account", commandtree.Documented("port.account", nil))
	group.AddCommand(commandtree.NewPath("list", commandtree.Documented("port.account.list", func(cmd *cobra.Command, _ []string) error {
		return c.command.List(cmd.Context(), commandtree.PageParams(cmd))
	})))
	group.AddCommand(commandtree.NewPath("enable-events <account-id>", c.events("port.account.enable-events", true)))
	group.AddCommand(commandtree.NewPath("disable-events <account-id>", c.events("port.account.disable-events", false)))
	return group
}

func (c *Commands) events(id string, enabled bool) *cobra.Command {
	return commandtree.Documented(id, func(cmd *cobra.Command, args []string) error {
		return c.command.SetEvents(cmd.Context(), commands.EventsParams{ID: args[0], Enabled: enabled, IdempotencyKey: commandtree.FlagValue(cmd, "idempotency-key")})
	})
}
