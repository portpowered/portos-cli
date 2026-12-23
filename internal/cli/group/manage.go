package group

import (
	"github.com/portpowered/portos-cli/internal/api"
	"github.com/portpowered/portos-cli/internal/cli/commandtree"
	commands "github.com/portpowered/portos-cli/internal/commands/group"
	"github.com/spf13/cobra"
)

// GroupManageCommands wraps the commands that show and change groups.
type GroupManageCommands struct {
	groups *commands.GroupCommand
}

// NewGroupManageCommands returns a new GroupManageCommands.
func NewGroupManageCommands(groups *commands.GroupCommand) *GroupManageCommands {
	return &GroupManageCommands{groups: groups}
}

func groupOptions(cmd *cobra.Command) commands.GroupChangeOptions {
	return commands.GroupChangeOptions{
		ProviderSync: commandtree.FlagValue(cmd, "provider-sync"), DryRun: commandtree.FlagSet(cmd, "dry-run"), IdempotencyKey: commandtree.FlagValue(cmd, "idempotency-key"),
	}
}

// Show returns the cobra command for group show.
func (c *GroupManageCommands) Show() *cobra.Command {
	return commandtree.Documented("port.group.show", func(cmd *cobra.Command, args []string) error {
		return c.groups.Show(cmd.Context(), args[0])
	})
}

// Create returns the cobra command for group create.
func (c *GroupManageCommands) Create() *cobra.Command {
	return commandtree.Documented("port.group.create", func(cmd *cobra.Command, args []string) error {
		return c.groups.Create(cmd.Context(), args[0], args[1:], groupOptions(cmd))
	})
}

// Rename returns the cobra command for group rename.
func (c *GroupManageCommands) Rename() *cobra.Command {
	return commandtree.Documented("port.group.rename", func(cmd *cobra.Command, args []string) error {
		return c.groups.Rename(cmd.Context(), args[0], args[1], groupOptions(cmd))
	})
}

// AddMembers returns the cobra command for group add-members.
func (c *GroupManageCommands) AddMembers() *cobra.Command {
	return commandtree.Documented("port.group.add-members", func(cmd *cobra.Command, args []string) error {
		return c.groups.AddMembers(cmd.Context(), args[0], args[1:], groupOptions(cmd))
	})
}

// RemoveMembers returns the cobra command for group remove-members.
func (c *GroupManageCommands) RemoveMembers() *cobra.Command {
	return commandtree.Documented("port.group.remove-members", func(cmd *cobra.Command, args []string) error {
		return c.groups.RemoveMembers(cmd.Context(), args[0], args[1:], groupOptions(cmd))
	})
}

// MoveMember returns the cobra command for group move-member.
func (c *GroupManageCommands) MoveMember() *cobra.Command {
	return commandtree.Documented("port.group.move-member", func(cmd *cobra.Command, args []string) error {
		return c.groups.MoveMember(cmd.Context(), args[0], args[1], args[2], groupOptions(cmd))
	})
}

// Merge returns the cobra command for group merge.
func (c *GroupManageCommands) Merge() *cobra.Command {
	return commandtree.Documented("port.group.merge", func(cmd *cobra.Command, args []string) error {
		return c.groups.Merge(cmd.Context(), args[0], args[1:], commandtree.FlagSet(cmd, "yes"), groupOptions(cmd))
	})
}

// Enable returns the cobra command for group enable.
func (c *GroupManageCommands) Enable() *cobra.Command {
	return c.enablement("port.group.enable", api.EnablementENABLED)
}

// Disable returns the cobra command for group disable.
func (c *GroupManageCommands) Disable() *cobra.Command {
	return c.enablement("port.group.disable", api.EnablementDISABLED)
}

func (c *GroupManageCommands) enablement(id string, enablement api.Enablement) *cobra.Command {
	return commandtree.Documented(id, func(cmd *cobra.Command, args []string) error {
		return c.groups.SetEnablement(cmd.Context(), args[0], enablement, groupOptions(cmd))
	})
}

// Delete returns the cobra command for group delete.
func (c *GroupManageCommands) Delete() *cobra.Command {
	return commandtree.Documented("port.group.delete", func(cmd *cobra.Command, args []string) error {
		return c.groups.Delete(cmd.Context(), args[0], commandtree.FlagSet(cmd, "yes"), groupOptions(cmd))
	})
}
