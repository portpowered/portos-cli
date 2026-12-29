package subscriptions

import (
	"os"

	"github.com/portpowered/portos-cli/internal/cli/commandtree"
	commands "github.com/portpowered/portos-cli/internal/commands/subscriptions"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

type Commands struct{ command *commands.Command }

func NewCommands(command *commands.Command) *Commands { return &Commands{command: command} }

func (c *Commands) Group() commandtree.CommandPath {
	group := commandtree.NewPath("subscriptions", commandtree.Documented("port.subscriptions", nil))
	group.AddCommand(commandtree.NewPath("list", commandtree.Documented("port.subscriptions.list", func(cmd *cobra.Command, _ []string) error {
		return c.command.List(cmd.Context(), commandtree.PageParams(cmd))
	})))
	group.AddCommand(commandtree.NewPath("show <subscription-id>", commandtree.Documented("port.subscriptions.show", func(cmd *cobra.Command, args []string) error {
		return c.command.Show(cmd.Context(), args[0])
	})))
	group.AddCommand(commandtree.NewPath("delete <subscription-id>", commandtree.Documented("port.subscriptions.delete", func(cmd *cobra.Command, args []string) error {
		return c.command.Delete(cmd.Context(), commandtree.DeleteParams(cmd, args[0]))
	})))
	group.AddCommand(commandtree.NewPath("create [endpoint-id]", c.save(false)))
	group.AddCommand(commandtree.NewPath("replace <subscription-id> [endpoint-id]", c.save(true)))
	return group
}

func (c *Commands) save(replace bool) *cobra.Command {
	id := "port.subscriptions.create"
	if replace {
		id = "port.subscriptions.replace"
	}
	return commandtree.Documented(id, func(cmd *cobra.Command, args []string) error {
		flag := func(name string) string { return commandtree.FlagValue(cmd, name) }
		p := commands.SaveParams{Event: flag("event"), QueryFile: flag("query-file"), Name: flag("name"), Target: flag("target"), IdempotencyKey: flag("idempotency-key"), Notices: cmd.ErrOrStderr()}
		if replace {
			p.ID, p.Etag, args = args[0], flag("etag"), args[1:]
		}
		if len(args) > 0 {
			p.Source = args[0]
		}
		jsonOutput, _ := cmd.Flags().GetBool("json")
		in, ok := cmd.InOrStdin().(*os.File)
		if !jsonOutput && p.Event == "" && p.Source != "" && p.QueryFile == "" && ok && term.IsTerminal(int(in.Fd())) {
			event, err := c.command.ChooseEvent(cmd.Context(), p.Source, in, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			p.Event = event
		}
		return c.command.Save(cmd.Context(), p)
	})
}
