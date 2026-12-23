package access

import (
	"context"
	"fmt"
	"strings"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/auth"
	"github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/logging"
	"github.com/portpowered/portos-cli/internal/output"
	"go.uber.org/zap"
)

// RulesCommand handles access control rule operations commands
type RulesCommand struct {
	apiClient   apiclient.Client
	authService auth.Service
	formatter   output.Formatter
	logger      *logging.LoggerRef
}

// NewRulesCommand creates a new rules command
func NewRulesCommand(apiClient apiclient.Client, authService auth.Service, formatter output.Formatter, logger *logging.LoggerRef) *RulesCommand {
	return &RulesCommand{
		apiClient:   apiClient,
		authService: authService,
		formatter:   formatter,
		logger:      logger,
	}
}

// ListRulesParams contains parameters for the list rules command
type ListRulesParams struct {
	Owner      string
	MaxResults *int
	NextToken  string
	// The filters below match exact values; empty matches every rule.
	ID        string
	Resource  string
	Operation string
	Identity  string
}

// CreateRuleParams contains parameters for the create rule command
type CreateRuleParams struct {
	Resource  string
	Operation string
	Identity  string
	Effect    string
	// Conditions must all hold for the rule to apply, as KEY=VALUE.
	Conditions []string
	// Reason is recorded in the rule's audit history.
	Reason string
}

// DeleteRuleParams contains parameters for the delete rule command
type DeleteRuleParams struct {
	RuleID string
	// Reason is recorded in the rule's audit history.
	Reason string
}

// RuleDisplay represents an access control rule for display purposes
type RuleDisplay struct {
	ID        string `json:"id"`
	Resource  string `json:"resource"`
	Operation string `json:"operation"`
	Identity  string `json:"identity"`
	Effect    string `json:"effect"`
	Owner     string `json:"owner,omitempty"`
	// Conditions must all hold for the rule to apply; none means it always applies.
	Conditions []api.AccessControlRuleCondition `json:"conditions,omitempty"`
}

// RuleListResult represents the result of listing rules
type RuleListResult struct {
	Rules     []RuleDisplay `json:"rules"`
	NextToken string        `json:"next_token,omitempty"`
}

// List lists access control rules
func (c *RulesCommand) List(ctx context.Context, params ListRulesParams) error {
	queryParams := &api.GetAccessControlRulesParams{}
	if params.Owner != "" {
		queryParams.Owner = &params.Owner
	}
	if params.MaxResults != nil {
		queryParams.MaxResults = params.MaxResults
	}
	if params.NextToken != "" {
		queryParams.NextToken = &params.NextToken
	}
	for _, filter := range []struct {
		target **string
		ref    string
	}{{&queryParams.Id, params.ID}, {&queryParams.Resource, params.Resource}} {
		id, err := c.apiClient.Resources().FullID(ctx, filter.ref)
		if err != nil {
			return err
		}
		*filter.target = apiresource.Optional(id)
	}
	queryParams.Operation = apiresource.Optional(operationID(params.Operation))
	queryParams.Identity = apiresource.Optional(params.Identity)

	response, err := c.apiClient.Rules().List(ctx, queryParams)
	if err != nil {
		return fmt.Errorf("failed to list access control rules: %w", err)
	}

	c.logger.Logger().Debug("rules listed", zap.Any("response", response))

	nextToken := ""
	if response.PaginationContext != nil {
		nextToken = apiresource.ValueOr(response.PaginationContext.NextToken, "")
	}

	if c.formatter.IsJSON() {
		displays := make([]RuleDisplay, 0, len(response.Results))
		for _, rule := range response.Results {
			displays = append(displays, ruleDisplay(rule))
		}
		return c.formatter.Print(RuleListResult{Rules: displays, NextToken: nextToken})
	}

	// Human-readable output
	if len(response.Results) == 0 {
		return c.formatter.Print("No access control rules found\n")
	}

	var sb strings.Builder
	sb.WriteString("Access Control Rules:\n")
	fmt.Fprintf(&sb, "  %-40s  %-30s  %-20s  %-30s  %s\n", "ID", "RESOURCE", "OPERATION", "IDENTITY", "EFFECT")
	for _, rule := range response.Results {
		fmt.Fprintf(&sb, "  %-40s  %-30s  %-20s  %-30s  %s\n", rule.Id, rule.Resource, rule.Operation, rule.Identity, rule.Effect)
		for _, condition := range rule.Conditions {
			fmt.Fprintf(&sb, "    only when %s=%s\n", condition.Key, condition.Value)
		}
	}
	if nextToken != "" {
		fmt.Fprintf(&sb, "\nMore rules: --next-token %s\n", nextToken)
	}
	return c.formatter.Print(sb.String())
}

// Create creates a new access control rule
func (c *RulesCommand) Create(ctx context.Context, params CreateRuleParams) error {
	conditions, err := parseConditions(params.Conditions)
	if err != nil {
		return err
	}
	resource, err := c.apiClient.Resources().FullID(ctx, params.Resource)
	if err != nil {
		return err
	}
	request := &api.UpsertAccessControlRuleRequest{
		Resource:  resource,
		Operation: operationID(params.Operation),
		Identity:  params.Identity,
		Effect:    api.AccessControlRuleEffect(params.Effect),
		Reason:    apiresource.Optional(params.Reason),
	}
	if len(conditions) > 0 {
		request.Conditions = &conditions
	}

	response, err := c.apiClient.Rules().Create(ctx, request)
	if err != nil {
		return fmt.Errorf("failed to create access control rule: %w", err)
	}

	c.logger.Logger().Info("rule created successfully", zap.String("rule_id", response.Id))

	if c.formatter.IsJSON() {
		result := struct {
			RuleID  string `json:"ruleId"`
			Message string `json:"message"`
		}{
			RuleID:  response.Id,
			Message: "Access control rule created successfully",
		}
		return c.formatter.Print(result)
	}

	return c.formatter.Print(fmt.Sprintf("Access control rule created successfully: %s\n", response.Id))
}

// Delete deletes an access control rule by ID
func (c *RulesCommand) Delete(ctx context.Context, params DeleteRuleParams) error {
	ruleID, err := c.apiClient.Resources().FullID(ctx, params.RuleID)
	if err != nil {
		return err
	}
	if err := c.apiClient.Rules().DeleteWithReason(ctx, ruleID, params.Reason); err != nil {
		return fmt.Errorf("failed to delete access control rule '%s': %w", params.RuleID, err)
	}

	c.logger.Logger().Info("rule deleted successfully", zap.String("rule_id", params.RuleID))

	if c.formatter.IsJSON() {
		result := struct {
			RuleID  string `json:"ruleId"`
			Message string `json:"message"`
		}{
			RuleID:  params.RuleID,
			Message: "Access control rule deleted successfully",
		}
		return c.formatter.Print(result)
	}

	return c.formatter.Print(fmt.Sprintf("Access control rule deleted successfully: %s\n", params.RuleID))
}
