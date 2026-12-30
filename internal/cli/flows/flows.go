// Package flows holds the Cobra commands of port flows.
package flows

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/portpowered/portos-cli/internal/cli/commandtree"
	commands "github.com/portpowered/portos-cli/internal/commands/flows"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/term"
)

// Commands wraps the commands that manage flows.
type Commands struct{ command *commands.Command }

// NewCommands returns a new Commands.
func NewCommands(command *commands.Command) *Commands { return &Commands{command: command} }

// Group returns the flows group.
func (c *Commands) Group() commandtree.CommandPath {
	group := commandtree.NewPath("flows", commandtree.Documented("port.flows", nil))
	group.AddCommand(commandtree.NewPath("create", c.create()))
	group.AddCommand(commandtree.NewPath("list", commandtree.Documented("port.flows.list", func(cmd *cobra.Command, _ []string) error {
		return c.command.List(cmd.Context(), commandtree.PageParams(cmd))
	})))
	group.AddCommand(commandtree.NewPath("show <flow-id>", commandtree.Documented("port.flows.show", func(cmd *cobra.Command, args []string) error {
		return c.command.Show(cmd.Context(), args[0])
	})))
	group.AddCommand(commandtree.NewPath("enable <flow-id>", c.turn("port.flows.enable", true)))
	group.AddCommand(commandtree.NewPath("disable <flow-id>", c.turn("port.flows.disable", false)))
	group.AddCommand(commandtree.NewPath("runs <flow-id>", commandtree.Documented("port.flows.runs", func(cmd *cobra.Command, args []string) error {
		return c.command.Runs(cmd.Context(), args[0], commandtree.PageParams(cmd))
	})))
	group.AddCommand(commandtree.NewPath("delete <flow-id>", c.delete()))
	return group
}

func (c *Commands) create() *cobra.Command {
	return commandtree.Documented("port.flows.create", func(cmd *cobra.Command, _ []string) error {
		flag := func(name string) string { return commandtree.FlagValue(cmd, name) }
		var given []string
		cmd.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
			if f.Changed && f.Name != "idempotency-key" {
				given = append(given, f.Name)
			}
		})
		return c.command.Create(cmd.Context(), commands.CreateParams{
			Name: flag("name"), When: flag("when"), Event: flag("event"), Cron: flag("cron"), Timezone: flag("timezone"),
			RunDroid: flag("run-droid"), On: flag("on"), Tell: flag("tell"), MaxTime: flag("max-time"), Cooldown: flag("cooldown"),
			File: flag("file"), IdempotencyKey: flag("idempotency-key"), Disabled: commandtree.FlagSet(cmd, "disabled"),
			Given: given, Notices: cmd.ErrOrStderr(),
		})
	})
}

func (c *Commands) turn(id string, on bool) *cobra.Command {
	return commandtree.Documented(id, func(cmd *cobra.Command, args []string) error {
		return c.command.Switch(cmd.Context(), commands.SwitchParams{
			ID: args[0], Enabled: on, IdempotencyKey: commandtree.FlagValue(cmd, "idempotency-key"), Notices: cmd.ErrOrStderr(),
		})
	})
}

// delete asks in a terminal. A script has to say --yes, as with every other delete.
func (c *Commands) delete() *cobra.Command {
	return commandtree.Documented("port.flows.delete", func(cmd *cobra.Command, args []string) error {
		params := commandtree.DeleteParams(cmd, args[0])
		if in, ok := cmd.InOrStdin().(*os.File); !params.Yes && ok && term.IsTerminal(int(in.Fd())) {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Delete flow %s? [y/N] ", args[0])
			reply, _ := bufio.NewReader(in).ReadString('\n')
			if reply = strings.ToLower(strings.TrimSpace(reply)); reply != "y" && reply != "yes" {
				return errors.New("nothing was deleted")
			}
			params.Yes = true
		}
		return c.command.Delete(cmd.Context(), params)
	})
}
