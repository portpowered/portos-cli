package commandtree

import (
	"strconv"
	"strings"

	"github.com/portpowered/portos-cli/internal/clidocs"
	"github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/spf13/cobra"
)

// Documented builds a command from its entry in api/cli/commands.yaml: help, examples, argument
// count and flags all come from there. A nil run prints the help, as a command group does.
func Documented(id string, run func(cmd *cobra.Command, args []string) error) *cobra.Command {
	doc, _ := clidocs.Command(id)
	if run == nil {
		run = func(cmd *cobra.Command, _ []string) error { return cmd.Help() }
	}
	cmd := &cobra.Command{
		Short:   doc.Summary,
		Long:    doc.Description,
		Example: FormatGeneratedExamples(doc.Examples),
		Args:    documentedArgs(doc.Arguments),
		RunE:    run,
	}
	for _, flag := range doc.Flags {
		switch flag.Type {
		case "bool":
			cmd.Flags().Bool(flag.Name, flag.Default == "true", flag.Description)
		case "int":
			// The contract writes an unset number as 0.
			fallback, _ := strconv.Atoi(flag.Default)
			cmd.Flags().Int(flag.Name, fallback, flag.Description)
		default:
			cmd.Flags().String(flag.Name, flag.Default, flag.Description)
		}
		if flag.Required {
			cobra.CheckErr(cmd.MarkFlagRequired(flag.Name))
		}
	}
	return cmd
}

func documentedArgs(arguments []clidocs.ArgumentDoc) cobra.PositionalArgs {
	required, variadic := 0, false
	for _, argument := range arguments {
		if argument.Required {
			required++
		}
		variadic = variadic || argument.Variadic
	}
	if variadic {
		return cobra.MinimumNArgs(required)
	}
	return cobra.RangeArgs(required, len(arguments))
}

// FlagValue reads a flag Documented as a string; the contract test proves that it is defined.
func FlagValue(cmd *cobra.Command, name string) string {
	value, _ := cmd.Flags().GetString(name)
	return value
}

func FlagSet(cmd *cobra.Command, name string) bool {
	value, _ := cmd.Flags().GetBool(name)
	return value
}

// FlagList splits a comma-separated flag. It is nil unless the flag was given, so an empty value
// can clear a list.
func FlagList(cmd *cobra.Command, name string) []string {
	if !cmd.Flags().Changed(name) {
		return nil
	}
	items := []string{}
	for _, item := range strings.Split(FlagValue(cmd, name), ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

func PageParams(cmd *cobra.Command) apiresource.PageParams {
	maxResults, _ := cmd.Flags().GetInt("max-results")
	return apiresource.PageParams{Owner: FlagValue(cmd, "owner"), MaxResults: maxResults, NextToken: FlagValue(cmd, "next-token")}
}

func DeleteParams(cmd *cobra.Command, id string) apiresource.DeleteParams {
	return apiresource.DeleteParams{ID: id, Etag: FlagValue(cmd, "etag"), Yes: FlagSet(cmd, "yes"), IdempotencyKey: FlagValue(cmd, "idempotency-key")}
}

func AddGeneratedStringFlag(cmd *cobra.Command, doc clidocs.CommandDoc, name string, fallbackDefault string, fallbackDescription string) {
	flag, ok := doc.Flag(name)
	if !ok {
		cmd.Flags().String(name, fallbackDefault, fallbackDescription)
		return
	}
	cmd.Flags().String(flag.Name, flag.Default, flag.Description)
}

// FormatGeneratedExamples leaves out each example's output, which the CLI reference shows.
func FormatGeneratedExamples(examples []clidocs.ExampleDoc) string {
	if len(examples) == 0 {
		return ""
	}

	lines := make([]string, 0, len(examples)*2)
	for _, example := range examples {
		if example.Description != "" {
			lines = append(lines, "  # "+example.Description)
		}
		if example.Invocation != "" {
			lines = append(lines, "  "+example.Invocation)
		}
	}
	return strings.Join(lines, "\n")
}
