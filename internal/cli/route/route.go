package route

import (
	"github.com/portpowered/portos-cli/internal/cli/commandtree"
	commands "github.com/portpowered/portos-cli/internal/commands/route"
	"github.com/spf13/cobra"
)

// RouteCommands wraps the commands that read and delete control routes, and read relationships.
type RouteCommands struct {
	routes *commands.RouteCommand
}

// NewRouteCommands returns a new RouteCommands.
func NewRouteCommands(routes *commands.RouteCommand) *RouteCommands {
	return &RouteCommands{routes: routes}
}

// List returns the cobra command for route list.
func (c *RouteCommands) List() *cobra.Command {
	return commandtree.Documented("port.route.list", func(cmd *cobra.Command, _ []string) error {
		return c.routes.List(cmd.Context(), commandtree.PageParams(cmd))
	})
}

// Show returns the cobra command for route show.
func (c *RouteCommands) Show() *cobra.Command {
	return commandtree.Documented("port.route.show", func(cmd *cobra.Command, args []string) error {
		return c.routes.Show(cmd.Context(), args[0])
	})
}

// Delete returns the cobra command for route delete.
func (c *RouteCommands) Delete() *cobra.Command {
	return commandtree.Documented("port.route.delete", func(cmd *cobra.Command, args []string) error {
		return c.routes.Delete(cmd.Context(), commandtree.DeleteParams(cmd, args[0]))
	})
}

// Relationships returns the cobra command for relationship list.
func (c *RouteCommands) Relationships() *cobra.Command {
	return commandtree.Documented("port.relationship.list", func(cmd *cobra.Command, _ []string) error {
		return c.routes.ListRelationships(cmd.Context(), commands.RelationshipListParams{
			Page: commandtree.PageParams(cmd), GroupID: commandtree.FlagValue(cmd, "group"), RouteID: commandtree.FlagValue(cmd, "route"), EndpointID: commandtree.FlagValue(cmd, "endpoint"),
			VertexID: commandtree.FlagValue(cmd, "vertex"), ParentID: commandtree.FlagValue(cmd, "parent"), Type: commandtree.FlagValue(cmd, "type"),
		})
	})
}
