package credential

import (
	"github.com/portpowered/portos-cli/internal/cli/commandtree"
	commands "github.com/portpowered/portos-cli/internal/commands/credential"
	"github.com/spf13/cobra"
)

// List returns the cobra command for oauth-client list.
func (c *OAuthClientCommands) List() *cobra.Command {
	return commandtree.Documented("port.oauth-client.list", func(cmd *cobra.Command, _ []string) error {
		return c.oauthClients.List(cmd.Context(), commandtree.PageParams(cmd))
	})
}

// Show returns the cobra command for oauth-client show.
func (c *OAuthClientCommands) Show() *cobra.Command {
	return commandtree.Documented("port.oauth-client.show", func(cmd *cobra.Command, args []string) error {
		return c.oauthClients.Show(cmd.Context(), args[0])
	})
}

func oauthClientParams(cmd *cobra.Command) commands.OAuthClientParams {
	return commands.OAuthClientParams{
		File: commandtree.FlagValue(cmd, "file"), Name: commandtree.FlagValue(cmd, "name"), RedirectURIs: commandtree.FlagList(cmd, "redirect-uris"),
		GrantTypes: commandtree.FlagList(cmd, "grant-types"), AuthMethod: commandtree.FlagValue(cmd, "auth-method"), Scopes: commandtree.FlagList(cmd, "scopes"),
		AllowedOrigins: commandtree.FlagList(cmd, "allowed-origins"), Etag: commandtree.FlagValue(cmd, "etag"), IdempotencyKey: commandtree.FlagValue(cmd, "idempotency-key"),
	}
}

// Create returns the cobra command for oauth-client create.
func (c *OAuthClientCommands) Create() *cobra.Command {
	return commandtree.Documented("port.oauth-client.create", func(cmd *cobra.Command, _ []string) error {
		return c.oauthClients.Create(cmd.Context(), oauthClientParams(cmd))
	})
}

// Update returns the cobra command for oauth-client update.
func (c *OAuthClientCommands) Update() *cobra.Command {
	return commandtree.Documented("port.oauth-client.update", func(cmd *cobra.Command, args []string) error {
		return c.oauthClients.Update(cmd.Context(), args[0], oauthClientParams(cmd))
	})
}

// Delete returns the cobra command for oauth-client delete.
func (c *OAuthClientCommands) Delete() *cobra.Command {
	return commandtree.Documented("port.oauth-client.delete", func(cmd *cobra.Command, args []string) error {
		return c.oauthClients.Delete(cmd.Context(), commandtree.DeleteParams(cmd, args[0]))
	})
}

// List returns the cobra command for oauth-client secret list.
func (c *OAuthClientCommands) SecretList() *cobra.Command {
	return commandtree.Documented("port.oauth-client.secret.list", func(cmd *cobra.Command, args []string) error {
		return c.oauthClients.ListSecrets(cmd.Context(), args[0], commandtree.PageParams(cmd))
	})
}

// Create returns the cobra command for oauth-client secret create.
func (c *OAuthClientCommands) SecretCreate() *cobra.Command {
	return commandtree.Documented("port.oauth-client.secret.create", func(cmd *cobra.Command, args []string) error {
		return c.oauthClients.CreateSecret(cmd.Context(), args[0], commandtree.FlagValue(cmd, "idempotency-key"))
	})
}

// Delete returns the cobra command for oauth-client secret delete.
func (c *OAuthClientCommands) SecretDelete() *cobra.Command {
	return commandtree.Documented("port.oauth-client.secret.delete", func(cmd *cobra.Command, args []string) error {
		return c.oauthClients.DeleteSecret(cmd.Context(), args[0], commandtree.DeleteParams(cmd, args[1]))
	})
}

// OAuthClientCommands wraps the commands that manage OAuth apps and their secrets.
type OAuthClientCommands struct {
	oauthClients *commands.OAuthClientCommand
}

// NewOAuthClientCommands returns a new OAuthClientCommands.
func NewOAuthClientCommands(oauthClients *commands.OAuthClientCommand) *OAuthClientCommands {
	return &OAuthClientCommands{oauthClients: oauthClients}
}
