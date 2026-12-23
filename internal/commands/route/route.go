package route

import (
	"context"
	"fmt"
	"strings"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/output"
)

const (
	routesPath = "/routes"
	routeNoun  = "route"
)

// RouteCommand reads and deletes the provider routes behind endpoints, and lists the relationships
// between endpoints, groups and routes.
type RouteCommand struct {
	apiClient apiclient.Client
	formatter output.Formatter
}

// NewRouteCommand creates a new route command.
func NewRouteCommand(apiClient apiclient.Client, formatter output.Formatter) *RouteCommand {
	return &RouteCommand{apiClient: apiClient, formatter: formatter}
}

// RelationshipListParams contains parameters for relationship list. Every set filter must match.
type RelationshipListParams struct {
	Page       apiresource.PageParams
	GroupID    string
	RouteID    string
	EndpointID string
	VertexID   string
	ParentID   string
	Type       string
}

// List prints one page of routes.
func (c *RouteCommand) List(ctx context.Context, page apiresource.PageParams) error {
	if err := page.Validate(); err != nil {
		return err
	}
	var response api.EnumerateRoutesResponse
	if err := c.apiClient.Resources().Read(ctx, routesPath, page.Values(), &response); err != nil {
		return apiresource.ListError("routes", page, err)
	}
	return apiresource.PrintPage(c.formatter, "routes", "routes", response.Results, response.PaginationContext, func(route api.Route) string {
		return fmt.Sprintf("%s  %s\n  endpoint: %s\n  plugin:   %s", routeName(route), route.Id, route.AssociatedEndpointId, route.AssociatedPluginId)
	})
}

// Show prints one route.
func (c *RouteCommand) Show(ctx context.Context, ref string) error {
	id, err := apiresource.FullID(ctx, c.apiClient, ref)
	if err != nil {
		return err
	}
	var route api.Route
	if err := c.apiClient.Resources().Read(ctx, routesPath+apiclient.IDPath(id), nil, &route); err != nil {
		return fmt.Errorf("failed to read route %s: %w", ref, err)
	}
	return apiresource.PrintDocument(c.formatter, route, routeText(route))
}

// Delete deletes one route. Without Yes it sends nothing.
func (c *RouteCommand) Delete(ctx context.Context, params apiresource.DeleteParams) error {
	id, err := apiresource.FullID(ctx, c.apiClient, params.ID)
	if err != nil {
		return err
	}
	path := routesPath + apiclient.IDPath(id)
	return apiresource.DeleteResource(ctx, c.apiClient, c.formatter, apiresource.Deletion{
		What: routeNoun, ID: id, Path: path, Etag: params.Etag, ReadEtag: apiresource.EtagAt(c.apiClient, path),
		Yes: params.Yes, IdempotencyKey: params.IdempotencyKey,
	})
}

// ListRelationships prints one page of relationships.
func (c *RouteCommand) ListRelationships(ctx context.Context, params RelationshipListParams) error {
	if err := params.Page.Validate(); err != nil {
		return err
	}
	query := params.Page.Values()
	apiresource.SetValue(query, "type", params.Type)
	for _, filter := range []struct{ key, ref string }{
		{"groupId", params.GroupID}, {"routeId", params.RouteID}, {"endpointId", params.EndpointID},
		{"vertexId", params.VertexID}, {"parentId", params.ParentID},
	} {
		id, err := c.apiClient.Resources().FullID(ctx, filter.ref)
		if err != nil {
			return err
		}
		apiresource.SetValue(query, filter.key, id)
	}
	var response api.EnumerateRelationshipsResponse
	if err := c.apiClient.Resources().Read(ctx, "/relationships", query, &response); err != nil {
		return apiresource.ListError("relationships", params.Page, err)
	}
	return apiresource.PrintPage(c.formatter, "relationships", "relationships", response.Results, response.PaginationContext, func(r api.Relationship) string {
		return fmt.Sprintf("%s\n  source: %s  %s\n  target: %s  %s", r.Type, r.Source.Kind, r.Source.Id, r.Target.Kind, r.Target.Id)
	})
}

func routeName(route api.Route) string {
	if route.Name == nil || route.Name.Value == "" {
		return "(unnamed)"
	}
	return route.Name.Value
}

func routeText(route api.Route) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s\n", routeName(route))
	for _, field := range []struct{ name, value string }{
		{"id", route.Id}, {"endpoint", route.AssociatedEndpointId}, {"plugin", route.AssociatedPluginId},
		{"auth link", route.AssociatedAuthLinkId}, {"external id", route.ExternalId},
		{"types", strings.Join(route.OntologicalTypes, ", ")},
		{"manufacturer", apiresource.ValueOr(route.Manufacturer, api.TypeValue{}).Value},
		{"model", apiresource.ValueOr(route.Model, api.TypeValue{}).Value},
		{"serial number", apiresource.ValueOr(route.SerialNumber, api.TypeValue{}).Value},
		{"etag", route.Etag},
	} {
		if field.value != "" {
			fmt.Fprintf(&sb, "  %-14s %s\n", field.name+":", field.value)
		}
	}
	return sb.String()
}
