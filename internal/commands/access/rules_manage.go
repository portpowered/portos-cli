package access

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/exitcode"
)

// UpdateRuleParams contains parameters for rules update. An empty field keeps the rule's value.
type UpdateRuleParams struct {
	RuleID    string
	Resource  string
	Operation string
	Identity  string
	// Conditions replace all of the rule's conditions, as KEY=VALUE.
	Conditions []string
	// ClearConditions removes every condition, which widens the rule.
	ClearConditions bool
	Reason          string
	Etag            string
	IdempotencyKey  string
}

// RuleAuditParams contains parameters for rules audit. Every set filter must match.
type RuleAuditParams struct {
	Page      apiresource.PageParams
	RuleID    string
	Actor     string
	Resource  string
	Operation string
	// Since and Until are RFC 3339 times.
	Since string
	Until string
}

// CheckAccessParams contains parameters for rules check.
type CheckAccessParams struct {
	Identity  string
	Operation string
	Resource  string
	// Conditions are the operation context to check with, as KEY=VALUE.
	Conditions []string
}

// AccessCheckResult is the JSON document rules check prints.
type AccessCheckResult struct {
	Result    string `json:"result"`
	Identity  string `json:"identity"`
	Operation string `json:"operation"`
	Resource  string `json:"resource"`
}

// Update changes the given parts of a rule and keeps the rest.
func (c *RulesCommand) Update(ctx context.Context, params UpdateRuleParams) error {
	if params.ClearConditions && len(params.Conditions) > 0 {
		return exitcode.NewInvalidArgument(errors.New("give either --conditions or --clear-conditions, not both"))
	}
	conditions, err := parseConditions(params.Conditions)
	if err != nil {
		return err
	}
	id, err := apiresource.FullID(ctx, c.apiClient, params.RuleID)
	if err != nil {
		return err
	}
	page, err := c.apiClient.Rules().List(ctx, &api.GetAccessControlRulesParams{Id: &id})
	if err != nil {
		return fmt.Errorf("failed to read access control rule %s: %w", params.RuleID, err)
	}
	if len(page.Results) != 1 || page.Results[0].Id != id {
		return fmt.Errorf("access control rule not found: %s", params.RuleID)
	}
	rule := page.Results[0]
	request := api.UpsertAccessControlRuleRequest{
		Id: &id, Resource: rule.Resource, Operation: rule.Operation, Identity: rule.Identity, Effect: rule.Effect,
		Conditions: &rule.Conditions, Reason: apiresource.Optional(params.Reason),
	}
	if params.Resource != "" {
		if request.Resource, err = apiresource.FullID(ctx, c.apiClient, params.Resource); err != nil {
			return err
		}
	}
	if params.Operation != "" {
		request.Operation = operationID(params.Operation)
	}
	if params.Identity != "" {
		request.Identity = params.Identity
	}
	if len(conditions) > 0 || params.ClearConditions {
		request.Conditions = &conditions
	}
	etag := params.Etag
	if etag == "" {
		etag = apiresource.ValueOr(rule.Etag, "")
	}
	var updated api.AccessControlRule
	options := apiclient.WriteOptions{Etag: etag, IdempotencyKey: apiresource.KeyOrNew(params.IdempotencyKey)}
	if err := c.apiClient.Resources().Write(ctx, "/access-control-rules", request, options, &updated); err != nil {
		return fmt.Errorf("failed to update access control rule %s: %w", params.RuleID, err)
	}
	return apiresource.PrintDocument(c.formatter, ruleDisplay(updated), fmt.Sprintf("Access control rule updated: %s\n", updated.Id))
}

// Audit prints one page of rule changes: who changed which rule, when and why.
func (c *RulesCommand) Audit(ctx context.Context, params RuleAuditParams) error {
	if err := params.Page.Validate(); err != nil {
		return err
	}
	query := params.Page.Values()
	apiresource.SetValue(query, "actorPrincipal", params.Actor)
	apiresource.SetValue(query, "operation", operationID(params.Operation))
	for _, bound := range []struct{ key, value string }{{"since", params.Since}, {"until", params.Until}} {
		if bound.value == "" {
			continue
		}
		if _, err := time.Parse(time.RFC3339, bound.value); err != nil {
			return exitcode.NewInvalidArgument(fmt.Errorf("--%s must be an RFC 3339 time such as 2026-01-31T00:00:00Z: %w", bound.key, err))
		}
		query.Set(bound.key, bound.value)
	}
	for _, filter := range []struct{ key, ref string }{{"ruleId", params.RuleID}, {"resource", params.Resource}} {
		id, err := c.apiClient.Resources().FullID(ctx, filter.ref)
		if err != nil {
			return err
		}
		apiresource.SetValue(query, filter.key, id)
	}
	var response api.GetAccessControlRuleAuditResponse
	if err := c.apiClient.Resources().Read(ctx, "/access-control-rule-audit-entries", query, &response); err != nil {
		return apiresource.ListError("rule changes", params.Page, err)
	}
	return apiresource.PrintPage(c.formatter, "entries", "rule changes", response.Results, response.PaginationContext, func(entry api.AccessControlRuleAuditEntry) string {
		line := fmt.Sprintf("%s  %s %s  %s\n  by:        %s\n  identity:  %s\n  operation: %s\n  resource:  %s",
			entry.At.Local().Format(time.RFC3339), entry.Action, entry.Result, entry.RuleId, entry.ActorPrincipal, entry.Identity, entry.Operation, entry.Resource)
		if entry.Reason != nil {
			line += "\n  reason:    " + *entry.Reason
		}
		return line
	})
}

// Check reports whether an identity may perform an operation on a resource. DENY is an answer, not
// a failure, so it exits 0.
func (c *RulesCommand) Check(ctx context.Context, params CheckAccessParams) error {
	resource, err := apiresource.FullID(ctx, c.apiClient, params.Resource)
	if err != nil {
		return err
	}
	parts := strings.Split(resource, "/")
	if len(parts) < 5 {
		return exitcode.NewInvalidArgument(fmt.Errorf("%q is not a full resource ID, port1/<owner type>/<owner id>/<kind>/<id>", params.Resource))
	}
	operationContext, err := checkContext(params.Conditions)
	if err != nil {
		return err
	}
	response, err := c.apiClient.Rules().Evaluate(ctx, &api.EvaluateAccessControlRuleRequest{
		Entities:         []api.AccessControlEntity{{Id: resource, Owner: strings.Join(parts[:3], "/"), Type: api.AuthResourceType(parts[3])}},
		Operation:        operationID(params.Operation),
		OperationContext: operationContext,
		RequesterContext: api.AccessControlRequesterContext{RequesterId: params.Identity},
		ResourceContext:  api.AccessControlResourceContext{ResourceId: resource},
	})
	if err != nil {
		return fmt.Errorf("failed to check access: %w", err)
	}
	if response.Error != nil {
		return fmt.Errorf("failed to check access: %s", response.Error.Message)
	}
	if response.Result == nil {
		return errors.New("failed to check access: the response has no result")
	}
	result := AccessCheckResult{Result: string(*response.Result), Identity: params.Identity, Operation: operationID(params.Operation), Resource: resource}
	return apiresource.PrintDocument(c.formatter, result, fmt.Sprintf("%s\n", result.Result))
}

// operationID returns the full ID of an operation given by its bare name, such as endpoint-read.
func operationID(operation string) string {
	if operation == "" || strings.Contains(operation, "/") {
		return operation
	}
	return "port1/systems/zero/operations/" + operation
}

// conditionKeyPrefix starts the ID of every condition key.
const conditionKeyPrefix = "port1/systems/zero/condition-keys/"

// conditionKey returns the full ID of a condition key given by that ID, by its bare name, such as
// auth-variant, or by the name it had before keys were port1 IDs, such as AUTH_VARIANT. A server from
// before that change returns the old names, so keys that are read are converted too.
func conditionKey(key string) api.AccessControlConditionKey {
	if strings.Contains(key, "/") {
		return api.AccessControlConditionKey(key)
	}
	return api.AccessControlConditionKey(conditionKeyPrefix + strings.ReplaceAll(strings.ToLower(key), "_", "-"))
}

// parseConditions reads KEY=VALUE rule conditions.
func parseConditions(raw []string) ([]api.AccessControlRuleCondition, error) {
	conditions := make([]api.AccessControlRuleCondition, 0, len(raw))
	for _, item := range raw {
		key, value, ok := strings.Cut(item, "=")
		if !ok || key == "" || value == "" {
			return nil, exitcode.NewInvalidArgument(fmt.Errorf("a condition must be KEY=VALUE, such as auth-variant=customer-oauth (got %q)", item))
		}
		conditions = append(conditions, api.AccessControlRuleCondition{
			Key: conditionKey(key), Comparator: api.EQUALS, Value: value,
		})
	}
	return conditions, nil
}

// checkContext turns conditions into the operation context they are compared with; nil for none.
func checkContext(raw []string) (*api.AccessControlOperationContext, error) {
	conditions, err := parseConditions(raw)
	if err != nil || len(conditions) == 0 {
		return nil, err
	}
	operationContext := &api.AccessControlOperationContext{}
	for _, condition := range conditions {
		value := condition.Value
		switch condition.Key {
		case api.AccessControlConditionKeyAuthVariant:
			operationContext.AuthVariant = &value
		case api.AccessControlConditionKeyRegionalization:
			operationContext.Regionalization = &value
		case api.AccessControlConditionKeyTargetOperation:
			operationContext.TargetOperation = &value
		case api.AccessControlConditionKeyTargetIdentityKind:
			kind := api.AccessControlOperationContextTargetIdentityKind(value)
			operationContext.TargetIdentityKind = &kind
		default:
			return nil, exitcode.NewInvalidArgument(fmt.Errorf("unknown condition key %q", condition.Key))
		}
	}
	return operationContext, nil
}

func ruleDisplay(rule api.AccessControlRule) RuleDisplay {
	return RuleDisplay{
		ID: rule.Id, Resource: rule.Resource, Operation: rule.Operation, Identity: rule.Identity,
		Effect: string(rule.Effect), Owner: rule.Owner, Conditions: rule.Conditions,
	}
}
