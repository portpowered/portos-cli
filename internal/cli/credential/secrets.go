package credential

import (
	"github.com/portpowered/portos-cli/internal/cli/commandtree"
	commands "github.com/portpowered/portos-cli/internal/commands/credential"
	"github.com/spf13/cobra"
)

// List returns the cobra command for secret list.
func (c *SecretCommands) List() *cobra.Command {
	return commandtree.Documented("port.secret.list", func(cmd *cobra.Command, _ []string) error {
		return c.secrets.List(cmd.Context(), commandtree.PageParams(cmd))
	})
}

// Create returns the cobra command for secret create.
func (c *SecretCommands) Create() *cobra.Command {
	return commandtree.Documented("port.secret.create", func(cmd *cobra.Command, args []string) error {
		return c.secrets.Create(cmd.Context(), commands.SecretCreateParams{
			Type: args[0], File: commandtree.FlagValue(cmd, "file"), EndpointURL: commandtree.FlagValue(cmd, "endpoint-url"), ClientID: commandtree.FlagValue(cmd, "client-id"),
			Replace: commandtree.FlagValue(cmd, "replace"), IdempotencyKey: commandtree.FlagValue(cmd, "idempotency-key"),
		})
	})
}

// Delete returns the cobra command for secret delete.
func (c *SecretCommands) Delete() *cobra.Command {
	return commandtree.Documented("port.secret.delete", func(cmd *cobra.Command, args []string) error {
		return c.secrets.Delete(cmd.Context(), commandtree.DeleteParams(cmd, args[0]))
	})
}

// SecretCommands wraps the commands that manage stored secrets.
type SecretCommands struct {
	secrets *commands.SecretCommand
}

// NewSecretCommands returns a new SecretCommands.
func NewSecretCommands(secrets *commands.SecretCommand) *SecretCommands {
	return &SecretCommands{secrets: secrets}
}
