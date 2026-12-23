package credential

import (
	"fmt"
	"time"

	"github.com/portpowered/portos-cli/internal/cli/commandtree"
	commands "github.com/portpowered/portos-cli/internal/commands/credential"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/spf13/cobra"
)

// List returns the cobra command for token list.
func (c *TokenCommands) List() *cobra.Command {
	return commandtree.Documented("port.token.list", func(cmd *cobra.Command, _ []string) error {
		return c.tokens.List(cmd.Context(), commandtree.PageParams(cmd))
	})
}

// Show returns the cobra command for token show.
func (c *TokenCommands) Show() *cobra.Command {
	return commandtree.Documented("port.token.show", func(cmd *cobra.Command, args []string) error {
		return c.tokens.Show(cmd.Context(), args[0])
	})
}

// Create returns the cobra command for token create.
func (c *TokenCommands) Create() *cobra.Command {
	return commandtree.Documented("port.token.create", func(cmd *cobra.Command, _ []string) error {
		var lifetime time.Duration
		if value := commandtree.FlagValue(cmd, "expires-in"); value != "" {
			var err error
			if lifetime, err = time.ParseDuration(value); err != nil {
				return exitcode.NewInvalidArgument(fmt.Errorf("--expires-in must be a duration such as 90m or 24h: %w", err))
			}
		}
		return c.tokens.Create(cmd.Context(), commands.TokenCreateParams{
			Label: commandtree.FlagValue(cmd, "label"), Purpose: commandtree.FlagValue(cmd, "purpose"), Scopes: commandtree.FlagList(cmd, "scopes"),
			ExpiresIn: lifetime, IdempotencyKey: commandtree.FlagValue(cmd, "idempotency-key"),
		})
	})
}

// Rename returns the cobra command for token rename.
func (c *TokenCommands) Rename() *cobra.Command {
	return commandtree.Documented("port.token.rename", func(cmd *cobra.Command, args []string) error {
		return c.tokens.Rename(cmd.Context(), args[0], args[1], commandtree.FlagValue(cmd, "idempotency-key"))
	})
}

// Revoke returns the cobra command for token revoke.
func (c *TokenCommands) Revoke() *cobra.Command {
	return commandtree.Documented("port.token.revoke", func(cmd *cobra.Command, args []string) error {
		return c.tokens.Revoke(cmd.Context(), commandtree.DeleteParams(cmd, args[0]))
	})
}

// TokenCommands wraps the commands that manage access tokens.
type TokenCommands struct {
	tokens *commands.TokenCommand
}

// NewTokenCommands returns a new TokenCommands.
func NewTokenCommands(tokens *commands.TokenCommand) *TokenCommands {
	return &TokenCommands{tokens: tokens}
}
