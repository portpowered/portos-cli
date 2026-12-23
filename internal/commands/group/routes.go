package group

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/apiresource"
)

// groupRouteRequestID names the one operation of an enablement batch, so its result and error
// correlate by requestId.
const groupRouteRequestID = "set-group-route-enablement"

// GroupRouteListParams contains parameters for the group routes list command.
type GroupRouteListParams struct {
	// Owner selects another owner's routes the caller can read; empty is the caller.
	Owner      *string
	MaxResults *int
	NextToken  *string
	Expand     []string
}

// GroupRouteListResult is the JSON document group routes list prints: the API's group routes
// unchanged.
type GroupRouteListResult struct {
	GroupRoutes []api.EndpointGroupRoute `json:"groupRoutes"`
	NextToken   *string                  `json:"next_token,omitempty"`
}

// GroupRouteEnablementParams contains parameters for group routes enable and disable.
type GroupRouteEnablementParams struct {
	GroupRouteID string
	Enablement   api.Enablement
	// Etag is the route's etag; empty reads it from the route.
	Etag string
	// GroupEtag is the associated group's etag; empty reads it from the group when the route has one.
	GroupEtag string
	// IdempotencyKey makes a retry safe; empty sends a fresh key.
	IdempotencyKey string
}

// GroupRouteDeleteParams contains parameters for group routes delete.
type GroupRouteDeleteParams struct {
	GroupRouteID string
	// Etag is the route's etag; empty reads it from the route.
	Etag string
	// Yes confirms the Deletion; without it nothing is sent.
	Yes            bool
	IdempotencyKey string
}

// GroupRouteDeleteResult is the JSON document group routes delete prints.
type GroupRouteDeleteResult struct {
	DeletedGroupRouteID string `json:"deletedGroupRouteId"`
}

// ListRoutes prints one page of the provider group routes the caller can read.
func (c *GroupCommand) ListRoutes(ctx context.Context, params GroupRouteListParams) error {
	query := api.ListGroupRoutesParams{Owner: params.Owner, NextToken: params.NextToken, MaxResults: params.MaxResults}
	if len(params.Expand) > 0 {
		expand := params.Expand
		query.Expand = &expand
	}
	response, err := c.apiClient.Groups().ListRoutes(ctx, query)
	if err != nil {
		var apiErr *apiclient.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest && params.NextToken != nil {
			return fmt.Errorf("pagination token is invalid or expired — start a new paginated request without --next-token")
		}
		return fmt.Errorf("failed to list group routes: %w", err)
	}
	result := GroupRouteListResult{GroupRoutes: response.Results}
	if result.GroupRoutes == nil {
		result.GroupRoutes = []api.EndpointGroupRoute{}
	}
	if response.PaginationContext != nil && response.PaginationContext.NextToken != nil && *response.PaginationContext.NextToken != "" {
		result.NextToken = response.PaginationContext.NextToken
	}
	if c.formatter.IsJSON() {
		return c.formatter.Print(result)
	}
	return c.formatter.Print(groupRouteListText(result))
}

// SetRouteEnablement enables or disables one group route with one SET_GROUP_ROUTE_ENABLEMENT
// operation, then prints the batch status and the operation's outcome. A FAILED batch is an error.
func (c *GroupCommand) SetRouteEnablement(ctx context.Context, params GroupRouteEnablementParams) error {
	if strings.TrimSpace(params.GroupRouteID) == "" {
		return apiclient.NewSetupError("a group route ID is required")
	}
	routeID, err := c.apiClient.Resources().FullID(ctx, params.GroupRouteID)
	if err != nil {
		return err
	}
	params.GroupRouteID = routeID
	etag, groupEtag, err := c.routeEtags(ctx, params)
	if err != nil {
		return err
	}
	portosOnly := api.EndpointGroupProviderSyncPortosOnly
	operation := api.EndpointGroupsSetGroupRouteEnablementOperation{
		RequestId:    groupRouteRequestID,
		Operation:    api.SetGroupRouteEnablement,
		GroupRouteId: params.GroupRouteID,
		Etag:         etag,
		GroupEtag:    groupEtag,
		Enablement:   params.Enablement,
		ProviderSync: &portosOnly,
	}
	var union api.EndpointGroupsManageOperation
	if err := union.FromEndpointGroupsSetGroupRouteEnablementOperation(operation); err != nil {
		return fmt.Errorf("failed to build the group batch: %w", err)
	}
	response, err := c.apiClient.Groups().Manage(ctx, api.EndpointGroupsManageRequest{Operations: []api.EndpointGroupsManageOperation{union}}, apiresource.KeyOrNew(params.IdempotencyKey))
	if err != nil {
		return fmt.Errorf("failed to set group route enablement: %w", err)
	}
	if c.formatter.IsJSON() {
		err = c.formatter.Print(response)
	} else {
		err = c.formatter.Print(manageResponseText(*response))
	}
	if err != nil {
		return err
	}
	if response.Status == api.BatchResponseStatusFailed {
		return fmt.Errorf("group route %s was not changed: the batch FAILED", params.GroupRouteID)
	}
	return nil
}

// DeleteRoute deletes one group route at its current (or the given) etag. Without Yes it sends nothing.
func (c *GroupCommand) DeleteRoute(ctx context.Context, params GroupRouteDeleteParams) error {
	if strings.TrimSpace(params.GroupRouteID) == "" {
		return apiclient.NewSetupError("a group route ID is required")
	}
	if !params.Yes {
		return apiclient.NewSetupError(fmt.Sprintf("deleting group route %s cannot be undone; re-run with --yes to confirm (consider \"port group routes disable\" instead)", params.GroupRouteID))
	}
	etag := params.Etag
	if etag == "" {
		route, err := c.apiClient.Groups().GetRoute(ctx, params.GroupRouteID)
		if err != nil {
			return fmt.Errorf("failed to read group route %s: %w", params.GroupRouteID, err)
		}
		etag = route.Etag
	}
	if err := c.apiClient.Groups().DeleteRoute(ctx, params.GroupRouteID, etag, apiresource.KeyOrNew(params.IdempotencyKey)); err != nil {
		return fmt.Errorf("failed to delete group route %s: %w", params.GroupRouteID, err)
	}
	if c.formatter.IsJSON() {
		return c.formatter.Print(GroupRouteDeleteResult{DeletedGroupRouteID: params.GroupRouteID})
	}
	return c.formatter.Print(fmt.Sprintf("Deleted group route %s.\n", params.GroupRouteID))
}

// routeEtags returns the route etag and, when the route has a group, the group etag: the given
// values, or the ones read from the route and the group.
func (c *GroupCommand) routeEtags(ctx context.Context, params GroupRouteEnablementParams) (string, *string, error) {
	etag := params.Etag
	if params.GroupEtag != "" && etag != "" {
		groupEtag := params.GroupEtag
		return etag, &groupEtag, nil
	}
	route, err := c.apiClient.Groups().GetRoute(ctx, params.GroupRouteID)
	if err != nil {
		return "", nil, fmt.Errorf("failed to read group route %s: %w", params.GroupRouteID, err)
	}
	if etag == "" {
		etag = route.Etag
	}
	if params.GroupEtag != "" {
		groupEtag := params.GroupEtag
		return etag, &groupEtag, nil
	}
	if route.AssociatedGroupId == nil || *route.AssociatedGroupId == "" {
		return etag, nil, nil
	}
	group, err := c.apiClient.Groups().Get(ctx, *route.AssociatedGroupId)
	if err != nil {
		return "", nil, fmt.Errorf("failed to read group %s of group route %s: %w", *route.AssociatedGroupId, params.GroupRouteID, err)
	}
	groupEtag := group.Etag
	return etag, &groupEtag, nil
}

func groupRouteListText(result GroupRouteListResult) string {
	if len(result.GroupRoutes) == 0 {
		return "No group routes found.\n"
	}
	var sb strings.Builder
	for i, route := range result.GroupRoutes {
		if i > 0 {
			sb.WriteString("\n")
		}
		name := "(unnamed)"
		if route.Name != nil && *route.Name != "" {
			name = *route.Name
		}
		group := "none (orphaned)"
		if route.AssociatedGroupId != nil && *route.AssociatedGroupId != "" {
			group = *route.AssociatedGroupId
		}
		fmt.Fprintf(&sb, "%s  %s\n", name, route.Enablement)
		fmt.Fprintf(&sb, "  id:         %s\n", route.Id)
		fmt.Fprintf(&sb, "  group:      %s\n", group)
		fmt.Fprintf(&sb, "  plugin:     %s\n", route.AssociatedPluginId)
		fmt.Fprintf(&sb, "  auth link:  %s\n", route.AssociatedAuthLinkId)
		fmt.Fprintf(&sb, "  etag:       %s\n", route.Etag)
	}
	if result.NextToken != nil {
		fmt.Fprintf(&sb, "\nMore group routes: --next-token %s\n", *result.NextToken)
	}
	return sb.String()
}

func manageResponseText(response api.EndpointGroupsManageResponse) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Batch %s\n", response.Status)
	for _, result := range response.Results {
		fmt.Fprintf(&sb, "  %s  %s  %s", result.RequestId, result.Operation, result.Status)
		if result.Group != nil {
			fmt.Fprintf(&sb, "  group %s etag %s", result.Group.GroupId, result.Group.Etag)
		}
		sb.WriteString("\n")
		for _, dispatch := range result.ProviderDispatches {
			fmt.Fprintf(&sb, "    provider %s/%s  %s", dispatch.Namespace, dispatch.Name, dispatch.Status)
			if dispatch.Error != nil {
				fmt.Fprintf(&sb, "  %s", dispatch.Error.Message)
			}
			sb.WriteString("\n")
		}
	}
	for _, item := range response.Errors {
		fmt.Fprintf(&sb, "  %s  error %s (%d): %s\n", item.RequestId, item.Code, item.Status, item.Message)
	}
	return sb.String()
}
