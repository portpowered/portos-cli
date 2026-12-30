// Package events knows the device events that Port OS can wait for, by the names that people type, and
// checks whether a saved watch for one can fire. Subscriptions and flows share it.
package events

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/portpowered/portos-cli/internal/api"
	client "github.com/portpowered/portos-cli/internal/api_client"
	resource "github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/exitcode"
)

// memberVersion is the one version of these members that Port OS sends.
const memberVersion = "1.0"

// Event is a shortcut for the exact header terms of one capability member.
type Event struct {
	Name string
	// alias is the name that the event catalog or the printed record uses for the same event.
	alias                      string
	Namespace, Member, Version string
	// attribute marks a lasting state. The others are messages: one-off events with no state behind them.
	attribute bool
	// fromPortOS marks an event that Port OS itself sends for a device, so no device offers it and no
	// integration has to stream it.
	fromPortOS bool
}

// The names that --event accepts, in the order that help and errors show them.
const (
	PowerChanged    = "power.changed"
	DoorbellChime   = "doorbell.chime"
	MotionDetected  = "motion.detected"
	ButtonPressed   = "button.pressed"
	SessionFinished = "agent.session_finished"
)

var all = []Event{
	{Name: PowerChanged, alias: "power.power.1.0.changed", Namespace: api.INTERFACE_PORTOS_POWER, Member: api.INTERFACE_PORTOS_POWER_ATTRIBUTE_POWER, Version: memberVersion, attribute: true},
	{Name: DoorbellChime, Namespace: api.INTERFACE_PORTOS_DOORBELL, Member: api.INTERFACE_PORTOS_DOORBELL_CHIME, Version: memberVersion},
	{Name: MotionDetected, alias: "camera.motion_detected", Namespace: api.INTERFACE_PORTOS_MOTION_SENSOR, Member: api.INTERFACE_PORTOS_MOTION_SENSOR_MOTION_DETECTED, Version: memberVersion},
	{Name: ButtonPressed, Namespace: api.INTERFACE_PORTOS_BUTTON, Member: api.INTERFACE_PORTOS_BUTTON_PRESSED, Version: memberVersion},
	{Name: SessionFinished, Namespace: api.INTERFACE_PORTOS_AGENT_SESSION, Member: api.INTERFACE_PORTOS_AGENT_SESSION_FINISHED, Version: memberVersion, fromPortOS: true},
}

// Names lists every event for help and errors.
func Names() string { return namesOf(all) }

func namesOf(events []Event) string {
	names := make([]string, len(events))
	for i, e := range events {
		names[i] = e.Name
	}
	return strings.Join(names, ", ")
}

// Matching returns the event that a query waits for, or false when it isn't exactly one of the list.
func Matching(query *api.Query) (Event, bool) {
	namespace, member := TermIn(query, "header.namespace"), TermIn(query, "header.name")
	for _, e := range all {
		if e.Namespace == namespace && e.Member == member {
			return e, true
		}
	}
	return Event{}, false
}

// QueryFor waits for the event on one device.
func (e Event) QueryFor(endpointID string) *api.Query {
	match := func(key, value string) api.Query {
		return api.Query{Match: &api.QueryComparator{Key: &key, Value: &value}}
	}
	terms := []api.Query{match("endpoint.id", endpointID), match("header.namespace", e.Namespace), match("header.name", e.Member), match("header.version", e.Version)}
	return &api.Query{And: &terms}
}

// TermIn returns the value an event query requires for the key, or "" when it names none or several.
func TermIn(query *api.Query, key string) string {
	found := ""
	terms := []api.Query{*query}
	if query.And != nil {
		terms = *query.And
	}
	for _, term := range terms {
		if term.Match == nil || resource.ValueOr(term.Match.Key, "") != key {
			continue
		}
		if found != "" {
			return ""
		}
		found = resource.ValueOr(term.Match.Value, "")
	}
	return found
}

// offeredBy reports whether the endpoint advertises this exact member and version. Providers list
// only the messages that a device accepts, so an interface with no members at all offers its event.
func (e Event) offeredBy(endpoint api.Endpoint) bool {
	for _, item := range endpoint.Interfaces {
		if item.Name != e.Namespace || resource.ValueOr(item.Version, "") != e.Version {
			continue
		}
		attributes, messages := resource.ValueOr(item.Attributes, nil), resource.ValueOr(item.Messages, nil)
		if e.attribute {
			return slices.ContainsFunc(attributes, func(a api.ApplicationInterfaceAttribute) bool { return a.Name == e.Member })
		}
		return len(attributes)+len(messages) == 0 || slices.ContainsFunc(messages, func(m api.ApplicationInterfaceMessage) bool { return m.Name == e.Member })
	}
	return false
}

// Offered returns the events that the device advertises.
func Offered(endpoint api.Endpoint) []Event {
	return slices.DeleteFunc(slices.Clone(all), func(e Event) bool { return !e.offeredBy(endpoint) })
}

// Watch is one kind of saved thing that waits for events. Its texts name what it is.
type Watch struct {
	Client client.Client
	// What is saved, such as "subscription".
	What string
	// FileFlag is the flag that takes a definition for any other event.
	FileFlag string
}

// Named returns the event that the user named.
func (w Watch) Named(name string) (Event, error) {
	for _, e := range all {
		if name == e.Name || (e.alias != "" && name == e.alias) {
			return e, nil
		}
	}
	return Event{}, exitcode.NewInvalidArgument(fmt.Errorf("unknown event %q. Use one of: %s. For another event, use %s", name, Names(), w.FileFlag))
}

// Endpoint reads cached metadata, without device I/O.
func (w Watch) Endpoint(ctx context.Context, id string) (api.Endpoint, error) {
	page, err := w.Client.Endpoints().GetByIDWithExpand(ctx, id, "", false)
	if err != nil {
		return api.Endpoint{}, err
	}
	if page == nil || len(page.Results) != 1 || page.Results[0].Id != id {
		return api.Endpoint{}, errors.New("expected one matching endpoint")
	}
	return page.Results[0], nil
}

// RefuseUnoffered stops a watch that the endpoint can never match. Like the readiness warning, a check
// that cannot be made does not fail the command: the server still decides.
func (w Watch) RefuseUnoffered(ctx context.Context, id string, wanted Event) error {
	if wanted.fromPortOS {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, readinessTimeout)
	defer cancel()
	endpoint, err := w.Endpoint(ctx, id)
	if err != nil || wanted.offeredBy(endpoint) {
		return nil
	}
	return w.Unoffered(endpoint, wanted.Name)
}

// Unoffered explains that the device doesn't offer the wanted event.
func (w Watch) Unoffered(endpoint api.Endpoint, wanted string) error {
	const refresh = "If you connected its account a while ago, open the account in Plugins on the website, select Refresh connection and try again"
	events := Offered(endpoint)
	if len(events) == 0 {
		streamed := slices.DeleteFunc(slices.Clone(all), func(e Event) bool { return e.fromPortOS })
		return exitcode.NewInvalidArgument(fmt.Errorf("this endpoint offers none of these events: %s. %s. For another event, use %s", namesOf(streamed), refresh, w.FileFlag))
	}
	return exitcode.NewInvalidArgument(fmt.Errorf("this endpoint does not offer %s. It offers: %s. %s", wanted, namesOf(events), refresh))
}
