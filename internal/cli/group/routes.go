package group

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/portpowered/portos-cli/internal/api"
	"github.com/portpowered/portos-cli/internal/cli/commandtree"
	"github.com/portpowered/portos-cli/internal/clidocs"
	commands "github.com/portpowered/portos-cli/internal/commands/group"
	"github.com/spf13/cobra"
)

// GroupRoutesCommand wraps the group routes subcommands: list, disable, enable and delete.
type GroupRoutesCommand struct {
	command *commands.GroupCommand
}

// NewGroupRoutesCommand returns a new GroupRoutesCommand.
func NewGroupRoutesCommand(command *commands.GroupCommand) *GroupRoutesCommand {
	return &GroupRoutesCommand{command: command}
}

// Generate returns the cobra command for the group routes parent.
func (c *GroupRoutesCommand) Generate() *cobra.Command {
	doc, _ := clidocs.Command(clidocs.GroupRoutesID)
	cmd := &cobra.Command{
		Short: doc.Summary,
		Long:  doc.Description,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.Example = commandtree.FormatGeneratedExamples(doc.Examples)
	return cmd
}

// GenerateList returns the cobra command for group routes list.
func (c *GroupRoutesCommand) GenerateList() *cobra.Command {
	doc, _ := clidocs.Command(clidocs.GroupRoutesListID)
	cmd := &cobra.Command{
		Short: doc.Summary,
		Long:  doc.Description,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			owner, _ := cmd.Flags().GetString("owner")
			maxResults, _ := cmd.Flags().GetString("max-results")
			nextToken, _ := cmd.Flags().GetString("next-token")
			expand, _ := cmd.Flags().GetString("expand")
			params := commands.GroupRouteListParams{}
			if owner != "" {
				params.Owner = &owner
			}
			if maxResults != "" {
				parsed, err := strconv.Atoi(maxResults)
				if err != nil || parsed <= 0 {
					return fmt.Errorf("--max-results must be a positive integer (got %q)", maxResults)
				}
				params.MaxResults = &parsed
			}
			if nextToken != "" {
				params.NextToken = &nextToken
			}
			for _, token := range strings.Split(expand, ",") {
				if token = strings.TrimSpace(token); token != "" {
					params.Expand = append(params.Expand, token)
				}
			}
			return c.command.ListRoutes(cmd.Context(), params)
		},
	}
	cmd.Example = commandtree.FormatGeneratedExamples(doc.Examples)
	commandtree.AddGeneratedStringFlag(cmd, doc, "owner", "", "Owner whose routes to list; defaults to you")
	commandtree.AddGeneratedStringFlag(cmd, doc, "max-results", "", "Maximum number of results to return")
	commandtree.AddGeneratedStringFlag(cmd, doc, "next-token", "", "Token for pagination")
	commandtree.AddGeneratedStringFlag(cmd, doc, "expand", "", "Expansion tokens, comma separated")
	return cmd
}

// GenerateDisable returns the cobra command for group routes disable.
func (c *GroupRoutesCommand) GenerateDisable() *cobra.Command {
	return c.enablementCommand(clidocs.GroupRoutesDisableID, api.EnablementDISABLED)
}

// GenerateEnable returns the cobra command for group routes enable.
func (c *GroupRoutesCommand) GenerateEnable() *cobra.Command {
	return c.enablementCommand(clidocs.GroupRoutesEnableID, api.EnablementENABLED)
}

func (c *GroupRoutesCommand) enablementCommand(docID string, enablement api.Enablement) *cobra.Command {
	doc, _ := clidocs.Command(docID)
	cmd := &cobra.Command{
		Short: doc.Summary,
		Long:  doc.Description,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			etag, _ := cmd.Flags().GetString("etag")
			groupEtag, _ := cmd.Flags().GetString("group-etag")
			key, _ := cmd.Flags().GetString("idempotency-key")
			return c.command.SetRouteEnablement(cmd.Context(), commands.GroupRouteEnablementParams{
				GroupRouteID:   args[0],
				Enablement:     enablement,
				Etag:           etag,
				GroupEtag:      groupEtag,
				IdempotencyKey: key,
			})
		},
	}
	cmd.Example = commandtree.FormatGeneratedExamples(doc.Examples)
	commandtree.AddGeneratedStringFlag(cmd, doc, "etag", "", "The route's etag; read from the route when omitted")
	commandtree.AddGeneratedStringFlag(cmd, doc, "group-etag", "", "The associated group's etag; read from the group when omitted")
	commandtree.AddGeneratedStringFlag(cmd, doc, "idempotency-key", "", "Stable key for this change; a fresh key is sent when omitted")
	return cmd
}

// GenerateDelete returns the cobra command for group routes delete.
func (c *GroupRoutesCommand) GenerateDelete() *cobra.Command {
	doc, _ := clidocs.Command(clidocs.GroupRoutesDeleteID)
	cmd := &cobra.Command{
		Short: doc.Summary,
		Long:  doc.Description,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			yes, _ := cmd.Flags().GetBool("yes")
			etag, _ := cmd.Flags().GetString("etag")
			key, _ := cmd.Flags().GetString("idempotency-key")
			return c.command.DeleteRoute(cmd.Context(), commands.GroupRouteDeleteParams{
				GroupRouteID:   args[0],
				Etag:           etag,
				Yes:            yes,
				IdempotencyKey: key,
			})
		},
	}
	cmd.Example = commandtree.FormatGeneratedExamples(doc.Examples)
	yesDescription := "Confirm the deletion; without it nothing is sent"
	if flag, ok := doc.Flag("yes"); ok {
		yesDescription = flag.Description
	}
	cmd.Flags().Bool("yes", false, yesDescription)
	commandtree.AddGeneratedStringFlag(cmd, doc, "etag", "", "The route's etag; read from the route when omitted")
	commandtree.AddGeneratedStringFlag(cmd, doc, "idempotency-key", "", "Stable key for this deletion; a fresh key is sent when omitted")
	return cmd
}
