package events

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	resource "github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/commands/linkedaccount"
)

const (
	readinessTimeout = 15 * time.Second
	// maxRoutePages bounds the search for the device's route: 1,000 routes at the page size below.
	maxRoutePages = 10
	routePageSize = 100
)

// WarnIfSilent tells the user when a saved watch cannot fire: its device's integration sends no live
// events, or they are off for the account behind it. The watch is saved either way, so a check that
// cannot be made never fails the command.
func (w Watch) WarnIfSilent(ctx context.Context, query *api.Query, out io.Writer) {
	source := TermIn(query, "endpoint.id")
	event, known := Matching(query)
	if out == nil || source == "" || (known && event.fromPortOS) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, readinessTimeout)
	defer cancel()
	routes := w.routesTo(ctx, source)
	if len(routes) == 0 {
		return
	}
	namespace := TermIn(query, "header.namespace")
	var off, unknown string
	for _, route := range routes {
		if linkedaccount.ReportsState(route.AssociatedPluginId, namespace, TermIn(query, "header.name")) && (!known || event.attribute) {
			return
		}
		if !linkedaccount.SendsEventsOf(route.AssociatedPluginId, namespace) {
			continue
		}
		link, err := linkedaccount.Read(ctx, w.Client, route.AssociatedAuthLinkId)
		switch {
		case err != nil:
			unknown = route.AssociatedAuthLinkId
		case resource.ValueOr(link.EventsEnabled, false):
			return
		default:
			off = route.AssociatedAuthLinkId
		}
	}
	switch {
	case off != "":
		_, _ = fmt.Fprintf(out, "Warning: live events are off for this device's account, so this %s will not fire. Turn them on with your normal login:\n  port account enable-events %s\n", w.What, off)
	case unknown != "":
		_, _ = fmt.Fprintf(out, "Note: this %s fires only while live events are on for the device's account. This login cannot check that. If you have not turned them on, run this with your normal login:\n  port account enable-events %s\n", w.What, unknown)
	default:
		_, _ = fmt.Fprintf(out, "Warning: this device's integration cannot send live events of this kind, so this %s will not fire. Supported today: %s.\n", w.What, linkedaccount.SupportedSources)
	}
}

// routesTo returns the routes that reach the endpoint, or nil when they cannot all be read.
func (w Watch) routesTo(ctx context.Context, endpointID string) []api.Route {
	owner, _, _ := strings.Cut(endpointID, "/endpoints/")
	page := resource.PageParams{Owner: owner, MaxResults: routePageSize}
	var found []api.Route
	for range maxRoutePages {
		var response api.EnumerateRoutesResponse
		if err := w.Client.Resources().Read(ctx, "/routes", page.Values(), &response); err != nil {
			return nil
		}
		for _, route := range response.Results {
			if route.AssociatedEndpointId == endpointID {
				found = append(found, route)
			}
		}
		if response.PaginationContext == nil || resource.ValueOr(response.PaginationContext.NextToken, "") == "" {
			return found
		}
		page.NextToken = *response.PaginationContext.NextToken
	}
	return nil
}
