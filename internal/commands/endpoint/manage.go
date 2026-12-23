package endpoint

import (
	"context"
	"errors"
	"fmt"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/exitcode"
)

const (
	endpointsPath = "/endpoints"
	endpointNoun  = "endpoint"
	// mergeRequestID correlates the one operation of a merge batch with its result.
	mergeRequestID = "merge-endpoint"
)

// EndpointChangeParams contains parameters for endpoint rename, enable and disable.
type EndpointChangeParams struct {
	EndpointID string
	// Name is the new name; empty keeps the current one.
	Name string
	// Enablement is the new enablement; empty keeps the current one.
	Enablement api.Enablement
	// Etag is the version to change; empty changes the version just read.
	Etag           string
	IdempotencyKey string
}

// EndpointMergeParams contains parameters for endpoint merge.
type EndpointMergeParams struct {
	// SourceID is absorbed into TargetID and stops existing on its own.
	SourceID       string
	TargetID       string
	Yes            bool
	IdempotencyKey string
}

// Change replaces an endpoint's name or enablement. The API takes the whole writable document, so
// the other fields are sent back as they were read.
func (c *EndpointCommand) Change(ctx context.Context, params EndpointChangeParams) error {
	if params.Name == "" && params.Enablement == "" {
		return exitcode.NewInvalidArgument(errors.New("the name is empty"))
	}
	current, err := c.readEndpoint(ctx, params.EndpointID)
	if err != nil {
		return err
	}
	request := api.UpsertEndpointRequest{Id: &current.Id, Name: current.Name, Type: current.Type, Enablement: current.Enablement}
	if params.Name != "" {
		if request.Name, err = apiresource.PlainName(params.Name); err != nil {
			return err
		}
	}
	if params.Enablement != "" {
		request.Enablement = params.Enablement
	}
	etag := params.Etag
	if etag == "" {
		etag = current.Etag
	}
	var updated api.Endpoint
	options := apiclient.WriteOptions{Etag: etag, IdempotencyKey: apiresource.KeyOrNew(params.IdempotencyKey)}
	if err := c.apiClient.Resources().Write(ctx, endpointsPath, request, options, &updated); err != nil {
		return fmt.Errorf("failed to change endpoint %s: %w", params.EndpointID, err)
	}
	return apiresource.PrintDocument(c.formatter, updated, fmt.Sprintf("Endpoint %s is named %q and is %s.\n", updated.Id, updated.Name.Value, updated.Enablement))
}

// Merge folds one endpoint into another. A FAILED batch is an error.
func (c *EndpointCommand) Merge(ctx context.Context, params EndpointMergeParams) error {
	if !params.Yes {
		return apiclient.NewSetupError(fmt.Sprintf("merging endpoint %s into %s cannot be undone; re-run with --yes to confirm", params.SourceID, params.TargetID))
	}
	source, err := c.readEndpoint(ctx, params.SourceID)
	if err != nil {
		return err
	}
	target, err := c.readEndpoint(ctx, params.TargetID)
	if err != nil {
		return err
	}
	if source.Id == target.Id {
		return exitcode.NewInvalidArgument(errors.New("the source and the target are the same endpoint"))
	}
	request := api.EndpointsManageRequest{Operations: []api.EndpointManageOperation{{
		RequestId: mergeRequestID,
		Merge:     api.EndpointMerge{Id: source.Id, Etag: source.Etag, TargetId: target.Id, TargetEtag: target.Etag},
	}}}
	var response api.EndpointsManageResponse
	options := apiclient.WriteOptions{IdempotencyKey: apiresource.KeyOrNew(params.IdempotencyKey)}
	if err := c.apiClient.Resources().Write(ctx, "/endpoints-manage", request, options, &response); err != nil {
		return fmt.Errorf("failed to merge endpoint %s: %w", params.SourceID, err)
	}
	if len(response.Errors) > 0 {
		return fmt.Errorf("endpoint %s was not merged: %s (%s)", params.SourceID, response.Errors[0].Message, response.Errors[0].Code)
	}
	if response.Status == api.BatchResponseStatusFailed {
		return fmt.Errorf("endpoint %s was not merged: the batch FAILED", params.SourceID)
	}
	return apiresource.PrintDocument(c.formatter, response, fmt.Sprintf("Merged %s into %s.\n", source.Id, target.Id))
}

// Delete deletes one endpoint. Without Yes it sends nothing.
func (c *EndpointCommand) Delete(ctx context.Context, params apiresource.DeleteParams) error {
	id, err := apiresource.FullID(ctx, c.apiClient, params.ID)
	if err != nil {
		return err
	}
	path := endpointsPath + apiclient.IDPath(id)
	return apiresource.DeleteResource(ctx, c.apiClient, c.formatter, apiresource.Deletion{
		What: endpointNoun, ID: id, Path: path, Etag: params.Etag, ReadEtag: apiresource.EtagAt(c.apiClient, path),
		Yes: params.Yes, IdempotencyKey: params.IdempotencyKey,
	})
}

// readEndpoint reads one endpoint whatever its enablement.
func (c *EndpointCommand) readEndpoint(ctx context.Context, ref string) (*api.Endpoint, error) {
	id, err := apiresource.FullID(ctx, c.apiClient, ref)
	if err != nil {
		return nil, err
	}
	var endpoint api.Endpoint
	if err := c.apiClient.Resources().Read(ctx, endpointsPath+apiclient.IDPath(id), nil, &endpoint); err != nil {
		return nil, fmt.Errorf("failed to read endpoint %s: %w", ref, err)
	}
	return &endpoint, nil
}
