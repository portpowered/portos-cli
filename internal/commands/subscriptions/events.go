package subscriptions

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/portpowered/portos-cli/internal/api"
	resource "github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/exitcode"
)

// memberVersion is the one version of these members that Port OS sends.
const memberVersion = "1.0"

// event is a shortcut for the exact header terms of one capability member.
type event struct {
	name string
	// alias is the name that the event catalog or the printed record uses for the same event.
	alias                      string
	namespace, member, version string
	// attribute marks a lasting state. The others are messages: one-off events with no state behind them.
	attribute bool
}

// watchable lists what --event accepts, in the order that help and errors show it.
var watchable = []event{
	{name: "power.changed", alias: "power.power.1.0.changed", namespace: api.INTERFACE_PORTOS_POWER, member: api.INTERFACE_PORTOS_POWER_ATTRIBUTE_POWER, version: memberVersion, attribute: true},
	{name: "doorbell.chime", namespace: api.INTERFACE_PORTOS_DOORBELL, member: api.INTERFACE_PORTOS_DOORBELL_CHIME, version: memberVersion},
	{name: "motion.detected", alias: "camera.motion_detected", namespace: api.INTERFACE_PORTOS_MOTION_SENSOR, member: api.INTERFACE_PORTOS_MOTION_SENSOR_MOTION_DETECTED, version: memberVersion},
	{name: "button.pressed", namespace: api.INTERFACE_PORTOS_BUTTON, member: api.INTERFACE_PORTOS_BUTTON_PRESSED, version: memberVersion},
}

func eventNames(events []event) string {
	names := make([]string, len(events))
	for i, e := range events {
		names[i] = e.name
	}
	return strings.Join(names, ", ")
}

func eventNamed(name string) (event, error) {
	for _, e := range watchable {
		if name == e.name || (e.alias != "" && name == e.alias) {
			return e, nil
		}
	}
	return event{}, exitcode.NewInvalidArgument(fmt.Errorf("unknown event %q. Use one of: %s. For another event, use --query-file", name, eventNames(watchable)))
}

// offeredBy reports whether the endpoint advertises this exact member and version. Providers list
// only the messages that a device accepts, so an interface with no members at all offers its event.
func (e event) offeredBy(endpoint api.Endpoint) bool {
	for _, item := range endpoint.Interfaces {
		if item.Name != e.namespace || resource.ValueOr(item.Version, "") != e.version {
			continue
		}
		attributes, messages := resource.ValueOr(item.Attributes, nil), resource.ValueOr(item.Messages, nil)
		if e.attribute {
			return slices.ContainsFunc(attributes, func(a api.ApplicationInterfaceAttribute) bool { return a.Name == e.member })
		}
		return len(attributes)+len(messages) == 0 || slices.ContainsFunc(messages, func(m api.ApplicationInterfaceMessage) bool { return m.Name == e.member })
	}
	return false
}

func offered(endpoint api.Endpoint) []event {
	return slices.DeleteFunc(slices.Clone(watchable), func(e event) bool { return !e.offeredBy(endpoint) })
}

// endpoint reads cached metadata, without device I/O.
func (c *Command) endpoint(ctx context.Context, id string) (api.Endpoint, error) {
	page, err := c.client.Endpoints().GetByIDWithExpand(ctx, id, "", false)
	if err != nil {
		return api.Endpoint{}, err
	}
	if page == nil || len(page.Results) != 1 || page.Results[0].Id != id {
		return api.Endpoint{}, errors.New("expected one matching endpoint")
	}
	return page.Results[0], nil
}

// refuseUnoffered stops a watch that the endpoint can never match. Like the readiness warning, a check
// that cannot be made does not fail the command: the server still decides.
func (c *Command) refuseUnoffered(ctx context.Context, id, name string) error {
	ctx, cancel := context.WithTimeout(ctx, readinessTimeout)
	defer cancel()
	wanted, err := eventNamed(name)
	if err != nil {
		return err
	}
	endpoint, err := c.endpoint(ctx, id)
	if err != nil || wanted.offeredBy(endpoint) {
		return nil
	}
	return unoffered(endpoint, wanted.name)
}

func unoffered(endpoint api.Endpoint, wanted string) error {
	events := offered(endpoint)
	if len(events) == 0 {
		return exitcode.NewInvalidArgument(fmt.Errorf("this endpoint offers none of these events: %s. If you connected its account a while ago, open the account in Plugins on the website, select Refresh connection and try again. For another event, use --query-file", eventNames(watchable)))
	}
	return exitcode.NewInvalidArgument(fmt.Errorf("this endpoint does not offer %s. It offers: %s. If you connected its account a while ago, open the account in Plugins on the website, select Refresh connection and try again", wanted, eventNames(events)))
}

// ChooseEvent asks which event to watch and returns its name. It offers only what the endpoint advertises.
func (c *Command) ChooseEvent(ctx context.Context, ref string, in io.Reader, out io.Writer) (string, error) {
	id, _, err := c.owned(ctx, ref, "endpoints")
	if err != nil {
		return "", err
	}
	endpoint, err := c.endpoint(ctx, id)
	if err != nil {
		return "", err
	}
	events := offered(endpoint)
	switch len(events) {
	case 0:
		return "", unoffered(endpoint, "")
	case 1:
		return confirmEvent(events[0], in, out)
	default:
		return pickEvent(events, in, out)
	}
}

var errCanceled = errors.New("subscription canceled")

func answer(prompt string, in io.Reader, out io.Writer) (string, error) {
	if _, err := io.WriteString(out, prompt); err != nil {
		return "", err
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	return strings.ToLower(strings.TrimSpace(line)), err
}

func confirmEvent(e event, in io.Reader, out io.Writer) (string, error) {
	reply, err := answer(fmt.Sprintf("Subscribe to %s (version %s)? [y/N] ", e.name, e.version), in, out)
	if err != nil {
		return "", err
	}
	if reply == "y" || reply == "yes" {
		return e.name, nil
	}
	return "", errCanceled
}

func pickEvent(events []event, in io.Reader, out io.Writer) (string, error) {
	var prompt strings.Builder
	prompt.WriteString("This endpoint offers:\n")
	for i, e := range events {
		fmt.Fprintf(&prompt, "  %d. %s\n", i+1, e.name)
	}
	fmt.Fprintf(&prompt, "Which one? [1-%d, Enter cancels] ", len(events))
	reply, err := answer(prompt.String(), in, out)
	if err != nil {
		return "", err
	}
	for i, e := range events {
		if reply == strconv.Itoa(i+1) || reply == e.name {
			return e.name, nil
		}
	}
	return "", errCanceled
}
