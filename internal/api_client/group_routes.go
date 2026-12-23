package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/portpowered/portos-cli/internal/api"
)

// groupRouteIDKind is the resource segment of a group route ID
// (port1/principals/<principal>/endpoint-group-routes/<key>).
const groupRouteIDKind = "endpoint-group-routes"

// ListRoutes lists one page of GET /group-routes with the filters that are set.
func (g *GroupsClientImpl) ListRoutes(ctx context.Context, params api.ListGroupRoutesParams) (*api.EnumerateGroupRoutesResponse, error) {
	query := url.Values{}
	if params.Owner != nil && *params.Owner != "" {
		query.Set("owner", *params.Owner)
	}
	if params.NextToken != nil && *params.NextToken != "" {
		query.Set("nextToken", *params.NextToken)
	}
	if params.MaxResults != nil {
		query.Set("maxResults", fmt.Sprintf("%d", *params.MaxResults))
	}
	if params.Expand != nil && len(*params.Expand) > 0 {
		query.Set("expand", strings.Join(*params.Expand, ","))
	}
	path := "/group-routes"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	resp, err := g.client.doRequest(ctx, http.MethodGet, path, nil, nil)
	if err != nil {
		return nil, err
	}
	var result api.EnumerateGroupRoutesResponse
	if err := g.client.handleResponse(resp, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// GetRoute reads one group route (GET /{namespace}/{principalType}/{principalId}/group-routes/{key}).
func (g *GroupsClientImpl) GetRoute(ctx context.Context, id string) (*api.EndpointGroupRoute, error) {
	id, err := g.client.fullID(ctx, id)
	if err != nil {
		return nil, err
	}
	path, err := GroupRouteItemPath(id)
	if err != nil {
		return nil, err
	}
	resp, err := g.client.doRequest(ctx, http.MethodGet, path, nil, nil)
	if err != nil {
		return nil, err
	}
	var result api.EndpointGroupRoute
	if err := g.client.handleResponse(resp, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// Get reads one group by its exact ID (GET /endpoint-groups?id=), whatever its enablement.
func (g *GroupsClientImpl) Get(ctx context.Context, id string) (*api.EndpointGroup, error) {
	id, err := g.client.fullID(ctx, id)
	if err != nil {
		return nil, err
	}
	resp, err := g.client.doRequest(ctx, http.MethodGet, "/endpoint-groups?"+url.Values{"id": {id}}.Encode(), nil, nil)
	if err != nil {
		return nil, err
	}
	var result api.EnumerateEndpointGroupsResponse
	if err := g.client.handleResponse(resp, &result); err != nil {
		return nil, err
	}
	for i := range result.Results {
		if result.Results[i].Id == id {
			return &result.Results[i], nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Err: fmt.Errorf("group %s not found", id)}
}

// Manage sends one POST /endpoint-groups-manage batch with idempotencyKey as its Idempotency-Key.
func (g *GroupsClientImpl) Manage(ctx context.Context, request api.EndpointGroupsManageRequest, idempotencyKey string) (*api.EndpointGroupsManageResponse, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("failed to encode group batch: %w", err)
	}
	resp, err := g.client.doRequest(ctx, http.MethodPost, "/endpoint-groups-manage", bytes.NewReader(body), map[string]string{"Idempotency-Key": idempotencyKey})
	if err != nil {
		return nil, err
	}
	var result api.EndpointGroupsManageResponse
	if err := g.client.handleResponse(resp, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// DeleteRoute deletes one group route at version etag (If-Match) with idempotencyKey as its
// Idempotency-Key. The request has no body.
func (g *GroupsClientImpl) DeleteRoute(ctx context.Context, id, etag, idempotencyKey string) error {
	id, err := g.client.fullID(ctx, id)
	if err != nil {
		return err
	}
	path, err := GroupRouteItemPath(id)
	if err != nil {
		return err
	}
	resp, err := g.client.doRequest(ctx, http.MethodDelete, path, nil, map[string]string{
		"If-Match": etag, "Idempotency-Key": idempotencyKey,
	})
	if err != nil {
		return err
	}
	return g.client.handleResponse(resp, nil)
}

// GroupRouteItemPath maps a group route ID, port1/principals/<principal>/endpoint-group-routes/<key>,
// to its item path /port1/principals/<principal>/group-routes/<key>.
func GroupRouteItemPath(id string) (string, error) {
	parts := strings.Split(id, "/")
	if len(parts) != 5 || parts[3] != groupRouteIDKind {
		return "", NewSetupError(fmt.Sprintf("%q is not a group route ID; expected <namespace>/<principalType>/<principalId>/%s/<key>, as group routes list prints it", id, groupRouteIDKind))
	}
	for _, part := range parts {
		if part == "" {
			return "", NewSetupError(fmt.Sprintf("%q is not a group route ID: it has an empty segment", id))
		}
	}
	return "/" + url.PathEscape(parts[0]) + "/" + url.PathEscape(parts[1]) + "/" + url.PathEscape(parts[2]) + "/group-routes/" + url.PathEscape(parts[4]), nil
}
