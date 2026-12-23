package group

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/exitcode"
)

// groupChangeRequestID names the one operation of a group batch, so its result and error correlate.
const groupChangeRequestID = "change-group"

// GroupChangeOptions are the settings every group change shares.
type GroupChangeOptions struct {
	// ProviderSync is PORTOS_ONLY, BEST_EFFORT or FAIL_ON_PROVIDER_ERROR; empty is the API's default.
	ProviderSync string
	// DryRun validates the change without making it.
	DryRun         bool
	IdempotencyKey string
}

// Show prints one group, whatever its enablement.
func (c *GroupCommand) Show(ctx context.Context, groupID string) error {
	group, err := c.apiClient.Groups().Get(ctx, groupID)
	if err != nil {
		return fmt.Errorf("failed to read group %s: %w", groupID, err)
	}
	return apiresource.PrintDocument(c.formatter, group, groupText(*group))
}

// Create makes a group with a name and, optionally, its first members.
func (c *GroupCommand) Create(ctx context.Context, name string, memberIDs []string, options GroupChangeOptions) error {
	groupName, err := apiresource.PlainName(name)
	if err != nil {
		return err
	}
	operation := api.EndpointGroupsCreateGroupOperation{
		RequestId: groupChangeRequestID, Operation: "CREATE_GROUP", Name: groupName, ProviderSync: options.providerSync(),
	}
	if len(memberIDs) > 0 {
		members, err := apiresource.FullIDs(ctx, c.apiClient, memberIDs...)
		if err != nil {
			return err
		}
		operation.MemberEndpointIds = &members
	}
	var union api.EndpointGroupsManageOperation
	return c.manage(ctx, union, union.FromEndpointGroupsCreateGroupOperation(operation), options)
}

// Rename changes a group's name.
func (c *GroupCommand) Rename(ctx context.Context, groupID, name string, options GroupChangeOptions) error {
	groupName, err := apiresource.PlainName(name)
	if err != nil {
		return err
	}
	group, err := c.groupVersion(ctx, groupID)
	if err != nil {
		return err
	}
	var union api.EndpointGroupsManageOperation
	err = union.FromEndpointGroupsSetNameOperation(api.EndpointGroupsSetNameOperation{
		RequestId: groupChangeRequestID, Operation: "SET_NAME", GroupId: group.GroupId, Etag: group.Etag,
		Name: groupName, ProviderSync: options.providerSync(),
	})
	return c.manage(ctx, union, err, options)
}

// AddMembers adds endpoints to a group.
func (c *GroupCommand) AddMembers(ctx context.Context, groupID string, memberIDs []string, options GroupChangeOptions) error {
	group, members, err := c.groupAndMembers(ctx, groupID, memberIDs)
	if err != nil {
		return err
	}
	var union api.EndpointGroupsManageOperation
	err = union.FromEndpointGroupsAddMembersOperation(api.EndpointGroupsAddMembersOperation{
		RequestId: groupChangeRequestID, Operation: "ADD_MEMBERS", GroupId: group.GroupId, Etag: group.Etag,
		MemberEndpointIds: members, ProviderSync: options.providerSync(),
	})
	return c.manage(ctx, union, err, options)
}

// RemoveMembers takes endpoints out of a group; the endpoints themselves stay.
func (c *GroupCommand) RemoveMembers(ctx context.Context, groupID string, memberIDs []string, options GroupChangeOptions) error {
	group, members, err := c.groupAndMembers(ctx, groupID, memberIDs)
	if err != nil {
		return err
	}
	var union api.EndpointGroupsManageOperation
	err = union.FromEndpointGroupsRemoveMembersOperation(api.EndpointGroupsRemoveMembersOperation{
		RequestId: groupChangeRequestID, Operation: "REMOVE_MEMBERS", GroupId: group.GroupId, Etag: group.Etag,
		MemberEndpointIds: members, ProviderSync: options.providerSync(),
	})
	return c.manage(ctx, union, err, options)
}

// MoveMember moves one endpoint from one group to another in a single operation.
func (c *GroupCommand) MoveMember(ctx context.Context, memberID, sourceID, targetID string, options GroupChangeOptions) error {
	source, members, err := c.groupAndMembers(ctx, sourceID, []string{memberID})
	if err != nil {
		return err
	}
	target, err := c.groupVersion(ctx, targetID)
	if err != nil {
		return err
	}
	var union api.EndpointGroupsManageOperation
	err = union.FromEndpointGroupsMoveMemberOperation(api.EndpointGroupsMoveMemberOperation{
		RequestId: groupChangeRequestID, Operation: "MOVE_MEMBER", MemberEndpointId: members[0],
		Source: *source, Target: *target, ProviderSync: options.providerSync(),
	})
	return c.manage(ctx, union, err, options)
}

// Merge folds the source groups into the target. It changes Port OS only.
func (c *GroupCommand) Merge(ctx context.Context, targetID string, sourceIDs []string, yes bool, options GroupChangeOptions) error {
	if !yes && !options.DryRun {
		return apiclient.NewSetupError(fmt.Sprintf("merging %s into group %s cannot be undone; re-run with --yes to confirm, or --dry-run to check it", strings.Join(sourceIDs, ", "), targetID))
	}
	target, err := c.groupVersion(ctx, targetID)
	if err != nil {
		return err
	}
	sources := make([]api.EndpointGroupEtagReference, len(sourceIDs))
	for i, sourceID := range sourceIDs {
		source, err := c.groupVersion(ctx, sourceID)
		if err != nil {
			return err
		}
		sources[i] = *source
	}
	portosOnly := api.EndpointGroupProviderSyncPortosOnly
	var union api.EndpointGroupsManageOperation
	err = union.FromEndpointGroupsMergeIntoOperation(api.EndpointGroupsMergeIntoOperation{
		RequestId: groupChangeRequestID, Operation: "MERGE_INTO", Sources: sources, Target: *target, ProviderSync: &portosOnly,
	})
	return c.manage(ctx, union, err, options)
}

// SetEnablement enables or disables a group. It changes Port OS only.
func (c *GroupCommand) SetEnablement(ctx context.Context, groupID string, enablement api.Enablement, options GroupChangeOptions) error {
	group, err := c.groupVersion(ctx, groupID)
	if err != nil {
		return err
	}
	portosOnly := api.EndpointGroupProviderSyncPortosOnly
	var union api.EndpointGroupsManageOperation
	err = union.FromEndpointGroupsSetEnablementOperation(api.EndpointGroupsSetEnablementOperation{
		RequestId: groupChangeRequestID, Operation: "SET_ENABLEMENT", GroupId: group.GroupId, Etag: group.Etag,
		Enablement: enablement, ProviderSync: &portosOnly,
	})
	return c.manage(ctx, union, err, options)
}

// Delete deletes a group; its member endpoints stay. Without yes it sends nothing.
func (c *GroupCommand) Delete(ctx context.Context, groupID string, yes bool, options GroupChangeOptions) error {
	if err := apiresource.Confirmed(yes || options.DryRun, "group", groupID); err != nil {
		return err
	}
	group, err := c.groupVersion(ctx, groupID)
	if err != nil {
		return err
	}
	var union api.EndpointGroupsManageOperation
	err = union.FromEndpointGroupsDeleteGroupOperation(api.EndpointGroupsDeleteGroupOperation{
		RequestId: groupChangeRequestID, Operation: "DELETE_GROUP", GroupId: group.GroupId, Etag: group.Etag,
		ProviderSync: options.providerSync(),
	})
	return c.manage(ctx, union, err, options)
}

func (o GroupChangeOptions) providerSync() *api.EndpointGroupProviderSync {
	if o.ProviderSync == "" {
		return nil
	}
	sync := api.EndpointGroupProviderSync(o.ProviderSync)
	return &sync
}

// manage sends one group operation, prints its outcome, and fails when the batch did. buildErr is
// the error of encoding the operation.
func (c *GroupCommand) manage(ctx context.Context, operation api.EndpointGroupsManageOperation, buildErr error, options GroupChangeOptions) error {
	if buildErr != nil {
		return fmt.Errorf("failed to build the group batch: %w", buildErr)
	}
	request := api.EndpointGroupsManageRequest{Operations: []api.EndpointGroupsManageOperation{operation}}
	if options.DryRun {
		request.ValidateOnly = &options.DryRun
	}
	response, err := c.apiClient.Groups().Manage(ctx, request, apiresource.KeyOrNew(options.IdempotencyKey))
	if err != nil {
		return fmt.Errorf("failed to change the group: %w", err)
	}
	text := manageResponseText(*response)
	if options.DryRun {
		// The API reports a validated batch with the statuses of a real one.
		text = "Dry run: nothing was changed. The change would give:\n" + text
	}
	if err := apiresource.PrintDocument(c.formatter, response, text); err != nil {
		return err
	}
	if response.Status == api.BatchResponseStatusFailed {
		return errors.New("the group was not changed: the batch FAILED")
	}
	return nil
}

func (c *GroupCommand) groupVersion(ctx context.Context, groupID string) (*api.EndpointGroupEtagReference, error) {
	group, err := c.apiClient.Groups().Get(ctx, groupID)
	if err != nil {
		return nil, fmt.Errorf("failed to read group %s: %w", groupID, err)
	}
	return &api.EndpointGroupEtagReference{GroupId: group.Id, Etag: group.Etag}, nil
}

func (c *GroupCommand) groupAndMembers(ctx context.Context, groupID string, memberIDs []string) (*api.EndpointGroupEtagReference, []string, error) {
	if len(memberIDs) == 0 {
		return nil, nil, exitcode.NewInvalidArgument(errors.New("at least one endpoint ID is required"))
	}
	members, err := apiresource.FullIDs(ctx, c.apiClient, memberIDs...)
	if err != nil {
		return nil, nil, err
	}
	group, err := c.groupVersion(ctx, groupID)
	return group, members, err
}

func groupText(group api.EndpointGroup) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s  %s\n", group.Name.Value, group.Enablement)
	fmt.Fprintf(&sb, "  id:     %s\n  owner:  %s\n  etag:   %s\n", group.Id, group.OwnerId, group.Etag)
	if group.ParentGroupId != nil {
		fmt.Fprintf(&sb, "  parent: %s\n", *group.ParentGroupId)
	}
	for _, list := range []struct {
		title string
		ids   *[]string
	}{{"members", group.MemberEndpointIds}, {"child groups", group.ChildGroupIds}} {
		if ids := apiresource.ValueOr(list.ids, nil); len(ids) > 0 {
			fmt.Fprintf(&sb, "  %s:\n    %s\n", list.title, strings.Join(ids, "\n    "))
		}
	}
	return sb.String()
}
