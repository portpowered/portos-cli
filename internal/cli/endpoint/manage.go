package endpoint

import (
	"github.com/portpowered/portos-cli/internal/api"
	"github.com/portpowered/portos-cli/internal/cli/commandtree"
	commands "github.com/portpowered/portos-cli/internal/commands/endpoint"
	"github.com/spf13/cobra"
)

// EndpointManageCommands wraps the commands that find and change endpoints.
type EndpointManageCommands struct {
	endpoints *commands.EndpointCommand
}

// NewEndpointManageCommands returns a new EndpointManageCommands.
func NewEndpointManageCommands(endpoints *commands.EndpointCommand) *EndpointManageCommands {
	return &EndpointManageCommands{endpoints: endpoints}
}

// Query returns the cobra command for endpoint query.
func (c *EndpointManageCommands) Query() *cobra.Command {
	return commandtree.Documented("port.endpoint.query", func(cmd *cobra.Command, args []string) error {
		page := commandtree.PageParams(cmd)
		params := commands.EndpointQueryParams{
			Filter: commands.EndpointFilter{
				Name: commandtree.FlagValue(cmd, "name"), Type: commandtree.FlagValue(cmd, "type"), Manufacturer: commandtree.FlagValue(cmd, "manufacturer"),
				Model: commandtree.FlagValue(cmd, "model"), SerialNumber: commandtree.FlagValue(cmd, "serial-number"), Interface: commandtree.FlagValue(cmd, "interface"),
				Group: commandtree.FlagValue(cmd, "group"), Owner: commandtree.FlagValue(cmd, "owner"), Enablement: commandtree.FlagValue(cmd, "enablement"),
			},
			Attributes: commandtree.FlagSet(cmd, "attributes"), Force: commandtree.FlagSet(cmd, "force"),
			IncludeChildEndpoints: commandtree.FlagSet(cmd, "include-child-endpoints"),
			MaxResults:            page.MaxResults, NextToken: page.NextToken,
		}
		if len(args) == 1 {
			params.Query = args[0]
		}
		return c.endpoints.Query(cmd.Context(), params)
	})
}

// Rename returns the cobra command for endpoint rename.
func (c *EndpointManageCommands) Rename() *cobra.Command {
	return commandtree.Documented("port.endpoint.rename", func(cmd *cobra.Command, args []string) error {
		return c.endpoints.Change(cmd.Context(), commands.EndpointChangeParams{
			EndpointID: args[0], Name: args[1], Etag: commandtree.FlagValue(cmd, "etag"), IdempotencyKey: commandtree.FlagValue(cmd, "idempotency-key"),
		})
	})
}

// Enable returns the cobra command for endpoint enable.
func (c *EndpointManageCommands) Enable() *cobra.Command {
	return c.enablement("port.endpoint.enable", api.EnablementENABLED)
}

// Disable returns the cobra command for endpoint disable.
func (c *EndpointManageCommands) Disable() *cobra.Command {
	return c.enablement("port.endpoint.disable", api.EnablementDISABLED)
}

func (c *EndpointManageCommands) enablement(id string, enablement api.Enablement) *cobra.Command {
	return commandtree.Documented(id, func(cmd *cobra.Command, args []string) error {
		return c.endpoints.Change(cmd.Context(), commands.EndpointChangeParams{
			EndpointID: args[0], Enablement: enablement, Etag: commandtree.FlagValue(cmd, "etag"), IdempotencyKey: commandtree.FlagValue(cmd, "idempotency-key"),
		})
	})
}

// Merge returns the cobra command for endpoint merge.
func (c *EndpointManageCommands) Merge() *cobra.Command {
	return commandtree.Documented("port.endpoint.merge", func(cmd *cobra.Command, args []string) error {
		return c.endpoints.Merge(cmd.Context(), commands.EndpointMergeParams{
			SourceID: args[0], TargetID: args[1], Yes: commandtree.FlagSet(cmd, "yes"), IdempotencyKey: commandtree.FlagValue(cmd, "idempotency-key"),
		})
	})
}

// Delete returns the cobra command for endpoint delete.
func (c *EndpointManageCommands) Delete() *cobra.Command {
	return commandtree.Documented("port.endpoint.delete", func(cmd *cobra.Command, args []string) error {
		return c.endpoints.Delete(cmd.Context(), commandtree.DeleteParams(cmd, args[0]))
	})
}
