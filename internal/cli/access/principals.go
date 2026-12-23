package access

import (
	commands "github.com/portpowered/portos-cli/internal/commands/access"
	"github.com/spf13/cobra"
)

// PrincipalsGroupCommand is the "principals" group.
type PrincipalsGroupCommand struct{}

// NewPrincipalsGroupCommand returns the principals group command.
func NewPrincipalsGroupCommand() *PrincipalsGroupCommand { return &PrincipalsGroupCommand{} }

// Generate returns the cobra command for the principals group.
func (c *PrincipalsGroupCommand) Generate() *cobra.Command {
	return &cobra.Command{
		Short: "Read and erase principals (operators)",
		Long: `Read the principals of every customer of an environment, and erase an account.

Every subcommand requires --environment, the name of an entry under environments in the CLI config,
and an operator token whose rules include principal-read on port1/principals/*/principals/*.
"delete" also needs principal-delete on port1/principals/*/principals/*.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return cmd.Help() },
	}
}

// PrincipalsListCommand wraps "principals list".
type PrincipalsListCommand struct {
	command *commands.PrincipalsCommand
}

// NewPrincipalsListCommand returns "principals list".
func NewPrincipalsListCommand(command *commands.PrincipalsCommand) *PrincipalsListCommand {
	return &PrincipalsListCommand{command: command}
}

// Generate returns the cobra command for principals list.
func (c *PrincipalsListCommand) Generate() *cobra.Command {
	cmd := &cobra.Command{
		Short: "List every customer principal",
		Long:  "Page through every customer principal of the environment (GET /principals?owner=~any) and print each one with its emails and creation time, then a summary.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			environment, _ := cmd.Flags().GetString("environment")
			return c.command.List(cmd.Context(), commands.ListPrincipalsParams{Environment: environment})
		},
	}
	cmd.Flags().String("environment", "", "Name of an entry in the CLI config environments map; its API base URL is used (required)")
	return cmd
}

// PrincipalsDeleteCommand wraps "principals delete".
type PrincipalsDeleteCommand struct {
	command *commands.PrincipalsCommand
}

// NewPrincipalsDeleteCommand returns "principals delete".
func NewPrincipalsDeleteCommand(command *commands.PrincipalsCommand) *PrincipalsDeleteCommand {
	return &PrincipalsDeleteCommand{command: command}
}

// Generate returns the cobra command for principals delete.
func (c *PrincipalsDeleteCommand) Generate() *cobra.Command {
	cmd := &cobra.Command{
		Short: "Erase a customer account and everything it owns",
		Long: `Erase a customer principal, every principal it owns, and every row they own (endpoints, routes,
rules, secrets, tokens, flows, subscriptions and the rest) in one transaction (DELETE /principals/{id}).
The erase cannot be undone. Use it to fulfil a deletion request; see the operator identity runbook.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			environment, _ := cmd.Flags().GetString("environment")
			id, _ := cmd.Flags().GetString("id")
			return c.command.Delete(cmd.Context(), commands.DeletePrincipalParams{Environment: environment, ID: id})
		},
	}
	cmd.Flags().String("environment", "", "Name of an entry in the CLI config environments map; its API base URL is used (required)")
	cmd.Flags().String("id", "", "Principal id to erase, port1/principals/<key> (required)")
	return cmd
}
