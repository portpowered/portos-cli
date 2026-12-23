package access

import (
	"fmt"

	"github.com/portpowered/portos-cli/internal/cli/commandtree"
	"github.com/portpowered/portos-cli/internal/clidocs"
	commands "github.com/portpowered/portos-cli/internal/commands/access"
	"github.com/spf13/cobra"
)

// RulesCommand is the parent command group for access control rule operations.
type RulesCommand struct{}

// NewRulesCommand creates a new RulesCommand.
func NewRulesCommand() *RulesCommand {
	return &RulesCommand{}
}

// Generate returns the cobra command for the rules group.
func (c *RulesCommand) Generate() *cobra.Command {
	return &cobra.Command{
		Short: "Manage access control rules",
		Long: `Manage access control rules in Port OS.

Access control rules define who can perform what operations on which resources.
Available subcommands:
  list    - List all access control rules
  create  - Create a new access control rule
  update  - Change part of an access control rule
  delete  - Delete an access control rule by ID
  check   - Check whether an identity may perform an operation
  audit   - Show who changed which rule, when and why (operators)
  establish - Grant, revoke, check or list plugin establish access (operators)`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
}

// ListRulesCommand wraps the rules list subcommand.
type ListRulesCommand struct {
	command *commands.RulesCommand
}

// NewListRulesCommand returns a new ListRulesCommand.
func NewListRulesCommand(command *commands.RulesCommand) *ListRulesCommand {
	return &ListRulesCommand{command: command}
}

// Generate returns the cobra command for list rules.
func (c *ListRulesCommand) Generate() *cobra.Command {
	return commandtree.Documented("port.rules.list", func(cmd *cobra.Command, _ []string) error {
		page := commandtree.PageParams(cmd)
		params := commands.ListRulesParams{
			Owner: page.Owner, NextToken: page.NextToken, ID: commandtree.FlagValue(cmd, "id"), Resource: commandtree.FlagValue(cmd, "resource"),
			Operation: commandtree.FlagValue(cmd, "operation"), Identity: commandtree.FlagValue(cmd, "identity"),
		}
		if cmd.Flags().Changed("max-results") {
			params.MaxResults = &page.MaxResults
		}
		return c.command.List(cmd.Context(), params)
	})
}

// GenerateAudit returns the cobra command for rules audit.
func (c *ListRulesCommand) GenerateAudit() *cobra.Command {
	return commandtree.Documented("port.rules.audit", func(cmd *cobra.Command, _ []string) error {
		return c.command.Audit(cmd.Context(), commands.RuleAuditParams{
			Page: commandtree.PageParams(cmd), RuleID: commandtree.FlagValue(cmd, "rule"), Actor: commandtree.FlagValue(cmd, "actor"), Resource: commandtree.FlagValue(cmd, "resource"),
			Operation: commandtree.FlagValue(cmd, "operation"), Since: commandtree.FlagValue(cmd, "since"), Until: commandtree.FlagValue(cmd, "until"),
		})
	})
}

// GenerateCheck returns the cobra command for rules check.
func (c *ListRulesCommand) GenerateCheck() *cobra.Command {
	return commandtree.Documented("port.rules.check", func(cmd *cobra.Command, _ []string) error {
		return c.command.Check(cmd.Context(), commands.CheckAccessParams{
			Identity: commandtree.FlagValue(cmd, "identity"), Operation: commandtree.FlagValue(cmd, "operation"), Resource: commandtree.FlagValue(cmd, "resource"),
			Conditions: commandtree.FlagList(cmd, "conditions"),
		})
	})
}

// CreateRuleCommand wraps the rules create subcommand.
type CreateRuleCommand struct {
	command *commands.RulesCommand
}

// NewCreateRuleCommand returns a new CreateRuleCommand.
func NewCreateRuleCommand(command *commands.RulesCommand) *CreateRuleCommand {
	return &CreateRuleCommand{command: command}
}

// Generate returns the cobra command for create rule.
func (c *CreateRuleCommand) Generate() *cobra.Command {
	cmd := &cobra.Command{
		Short: "Create an access control rule",
		Long:  "Create a new access control rule granting an identity permission to perform an operation on a resource",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			resource, _ := cmd.Flags().GetString("resource")
			operation, _ := cmd.Flags().GetString("operation")
			identity, _ := cmd.Flags().GetString("identity")
			effect, _ := cmd.Flags().GetString("effect")
			grant, _ := cmd.Flags().GetString("grant")

			// --grant is an alias for --effect; --grant takes precedence if both set
			if grant != "" {
				effect = grant
			}

			if resource == "" {
				return fmt.Errorf("--resource is required")
			}
			if operation == "" {
				return fmt.Errorf("--operation is required")
			}
			if identity == "" {
				return fmt.Errorf("--identity is required")
			}

			params := commands.CreateRuleParams{
				Resource:  resource,
				Operation: operation,
				Identity:  identity,
				Effect:    effect,

				Conditions: commandtree.FlagList(cmd, "conditions"),
				Reason:     commandtree.FlagValue(cmd, "reason"),
			}
			return c.command.Create(ctx, params)
		},
	}
	cmd.Flags().String("resource", "", "Resource to grant/deny access to (required)")
	cmd.Flags().String("operation", "", "Operation to grant/deny (required)")
	cmd.Flags().String("identity", "", "Identity to grant/deny access for (required)")
	cmd.Flags().String("effect", "ALLOW", "Effect of the rule; Port OS accepts only ALLOW, because access is denied unless a rule allows it")
	cmd.Flags().String("grant", "", "Alias for --effect")
	doc, _ := clidocs.Command("port.rules.create")
	commandtree.AddGeneratedStringFlag(cmd, doc, "conditions", "", "Conditions that must all hold, as KEY=VALUE, comma separated")
	commandtree.AddGeneratedStringFlag(cmd, doc, "reason", "", "Reason recorded in the rule's audit history")
	return cmd
}

// GenerateUpdate returns the cobra command for rules update.
func (c *CreateRuleCommand) GenerateUpdate() *cobra.Command {
	return commandtree.Documented("port.rules.update", func(cmd *cobra.Command, args []string) error {
		return c.command.Update(cmd.Context(), commands.UpdateRuleParams{
			RuleID: args[0], Resource: commandtree.FlagValue(cmd, "resource"), Operation: commandtree.FlagValue(cmd, "operation"), Identity: commandtree.FlagValue(cmd, "identity"),
			Conditions: commandtree.FlagList(cmd, "conditions"), ClearConditions: commandtree.FlagSet(cmd, "clear-conditions"),
			Reason: commandtree.FlagValue(cmd, "reason"), Etag: commandtree.FlagValue(cmd, "etag"), IdempotencyKey: commandtree.FlagValue(cmd, "idempotency-key"),
		})
	})
}

// DeleteRuleCommand wraps the rules delete subcommand.
type DeleteRuleCommand struct {
	command *commands.RulesCommand
}

// NewDeleteRuleCommand returns a new DeleteRuleCommand.
func NewDeleteRuleCommand(command *commands.RulesCommand) *DeleteRuleCommand {
	return &DeleteRuleCommand{command: command}
}

// Generate returns the cobra command for delete rule.
func (c *DeleteRuleCommand) Generate() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "delete <rule-id>",
		Short: "Delete an access control rule",
		Long:  "Delete an access control rule by its ID",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			params := commands.DeleteRuleParams{
				RuleID: args[0],
				Reason: commandtree.FlagValue(cmd, "reason"),
			}
			return c.command.Delete(ctx, params)
		},
	}
	doc, _ := clidocs.Command("port.rules.delete")
	commandtree.AddGeneratedStringFlag(cmd, doc, "reason", "", "Reason recorded in the rule's audit history")
	return cmd
}
