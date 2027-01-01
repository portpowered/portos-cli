// Package linkedaccount lists the provider accounts connected to Port OS and turns their live events on
// or off. It reads the API's auth links and never prints or sends the secrets they reference.
package linkedaccount

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/output"
)

const (
	linksPath = "/auth-links"
	kind      = "auth-links"
	noun      = "account"
)

const (
	tuyaPlugin = "port1/systems/zero/plugins/a753ea8d-5d41-468f-8fda-bc193b2e3bc5"
	ringPlugin = "port1/systems/zero/plugins/8f3c2a1b-4e5d-4c6b-9a8b-7c6d5e4f3a2b"
	// devicePlugin connects devices that customers and makers build themselves.
	devicePlugin = "port1/systems/zero/plugins/ba3ab3a3-c7ea-4eaa-90a7-4ecd28fe856f"
	sonosPlugin  = "port1/systems/zero/plugins/9d21576b-e2fe-4d6a-99ab-4fc969a08d53"
)

// liveSources maps each integration that can send live events to the interfaces it sends them for. The API
// has no field that says so yet (supportsEventSubscription is false for Tuya); extend this and
// SupportedSources when the server can stream another.
var liveSources = map[string][]string{
	tuyaPlugin: {api.INTERFACE_PORTOS_POWER, api.INTERFACE_PORTOS_BUTTON},
	ringPlugin: {api.INTERFACE_PORTOS_DOORBELL, api.INTERFACE_PORTOS_MOTION_SENSOR},
}

// SupportedSources names what sends live events today, then what no real device has proven yet.
const SupportedSources = "Tuya switches and plugs, motion on Ring cameras, and custom devices. Still being tested: Tuya wireless buttons, Ring doorbells, and play, pause and volume on Sonos speakers"

// SendsLiveEvents reports whether the integration with this plugin ID can send live events.
func SendsLiveEvents(pluginID string) bool { return len(liveSources[pluginID]) > 0 }

// sonosStates names the states whose changes Sonos reports to Port OS, by interface.
var sonosStates = map[string]string{
	api.INTERFACE_PORTOS_MEDIA_PLAYER: api.INTERFACE_PORTOS_MEDIA_PLAYER_ATTRIBUTE_PLAYBACK_STATE,
	api.INTERFACE_PORTOS_SPEAKER:      api.INTERFACE_PORTOS_SPEAKER_ATTRIBUTE_VOLUME,
}

// NeedsNoSetting reports whether changes of this plugin ID's devices reach Port OS without a
// live-events setting.
func NeedsNoSetting(pluginID string) bool { return pluginID == devicePlugin || pluginID == sonosPlugin }

// ReportsState reports whether the devices of this plugin ID send changes of one state without a
// live-events setting. No name asks about any state of the interface.
func ReportsState(pluginID, namespace, name string) bool {
	if pluginID == sonosPlugin {
		state, known := sonosStates[namespace]
		return namespace == "" || known && (name == "" || name == state)
	}
	return pluginID == devicePlugin
}

// SendsEventsOf reports whether the integration can send live events of one interface. An empty namespace
// asks about any interface.
func SendsEventsOf(pluginID, namespace string) bool {
	return SendsLiveEvents(pluginID) && (namespace == "" || slices.Contains(liveSources[pluginID], namespace))
}

// Command lists connected accounts and changes their live-events setting.
type Command struct {
	client  apiclient.Client
	output  output.Formatter
	profile *config.ManagerProvider
}

// NewCommand creates the connected account command.
func NewCommand(client apiclient.Client, out output.Formatter, profile *config.ManagerProvider) *Command {
	return &Command{client: client, output: out, profile: profile}
}

// Account is what the commands print about one connected account.
type Account struct {
	ID              string `json:"id"`
	Integration     string `json:"integration"`
	PluginID        string `json:"pluginId"`
	EventsSupported bool   `json:"eventsSupported"`
	EventsEnabled   bool   `json:"eventsEnabled"`
	NeedsRepair     bool   `json:"needsRepair"`
}

func describe(link api.AuthLink, names map[string]string) Account {
	pluginID := apiresource.ValueOr(link.AssociatedPluginId, "")
	name := names[pluginID]
	if name == "" {
		name = pluginID
	}
	return Account{
		ID: apiresource.ValueOr(link.Id, ""), Integration: name, PluginID: pluginID,
		EventsSupported: SendsLiveEvents(pluginID), EventsEnabled: apiresource.ValueOr(link.EventsEnabled, false),
		NeedsRepair: link.Readiness != nil && link.Readiness.State == api.NEEDSREPAIR,
	}
}

func (a Account) text() string {
	state := "off"
	if a.EventsEnabled {
		state = "on"
	}
	if !a.EventsSupported {
		state = "not supported"
	}
	text := fmt.Sprintf("%s  %s\n  live events: %s", a.Integration, a.ID, state)
	if a.NeedsRepair {
		text += "\n  needs repair: sign in to this integration again on the website"
	}
	return text
}

// List prints one page of the caller's connected accounts.
func (c *Command) List(ctx context.Context, page apiresource.PageParams) error {
	if err := page.Validate(); err != nil {
		return err
	}
	var response api.EnumerateAuthLinksResponse
	if err := c.client.Resources().Read(ctx, linksPath, page.Values(), &response); err != nil {
		return c.explain(apiresource.ListError("connected accounts", page, err))
	}
	names := map[string]string{}
	if len(response.Results) > 0 {
		names = c.integrationNames(ctx)
	}
	accounts := make([]Account, 0, len(response.Results))
	for _, link := range response.Results {
		accounts = append(accounts, describe(link, names))
	}
	return apiresource.PrintPage(c.output, "accounts", "connected accounts", accounts, response.PaginationContext, Account.text)
}

// integrationNames maps plugin IDs to names. A failed read leaves the IDs, which still identify the account.
func (c *Command) integrationNames(ctx context.Context) map[string]string {
	var response struct {
		Results []struct {
			ID       string        `json:"id"`
			Name     api.TypeValue `json:"name"`
			Manifest string        `json:"manifestDocument"`
		} `json:"results"`
	}
	names := map[string]string{}
	if err := c.client.Resources().Read(ctx, "/plugins", apiresource.PageParams{MaxResults: 100}.Values(), &response); err != nil {
		return names
	}
	for _, plugin := range response.Results {
		// Catalog integrations carry their name in the manifest, an embedded JSON document.
		var manifest struct {
			Name         string
			Presentation struct{ DisplayName string }
		}
		_ = json.Unmarshal([]byte(plugin.Manifest), &manifest)
		name := cmp.Or(manifest.Presentation.DisplayName, manifest.Name)
		if name == "" && plugin.Name.Type == "PLAIN" {
			name = plugin.Name.Value
		}
		if name != "" {
			names[plugin.ID] = name
		}
	}
	return names
}

// EventsParams names the account to change.
type EventsParams struct {
	ID             string
	Enabled        bool
	IdempotencyKey string
}

// SetEvents turns live events of one account on or off. Everything else about the account stays as stored.
func (c *Command) SetEvents(ctx context.Context, params EventsParams) error {
	id, err := apiresource.FullID(ctx, c.client, params.ID)
	if err != nil {
		return err
	}
	if _, err := apiresource.OwnedPath(id, kind); err != nil {
		return err
	}
	link, err := Read(ctx, c.client, id)
	if err != nil {
		return c.explain(fmt.Errorf("failed to read %s %s: %w", noun, params.ID, err))
	}
	pluginID := apiresource.ValueOr(link.AssociatedPluginId, "")
	if NeedsNoSetting(pluginID) {
		return exitcode.NewInvalidArgument(errors.New("this device always sends its own changes, so there is nothing to turn on or off"))
	}
	if !SendsLiveEvents(pluginID) {
		return exitcode.NewInvalidArgument(fmt.Errorf("this account's integration cannot send live events, so nothing was changed. Supported today: %s", SupportedSources))
	}
	if apiresource.ValueOr(link.EventsEnabled, false) != params.Enabled {
		etag := apiresource.ValueOr(link.Etag, "")
		if etag == "" {
			return errors.New("the server returned no version for this account, so nothing was changed")
		}
		// Omitted fields keep their stored values, so no secret is read back or sent.
		body := api.UpsertAuthLinkRequest{AuthLink: api.AuthLink{Id: &id, AssociatedPluginId: &pluginID, EventsEnabled: &params.Enabled}}
		options := apiclient.WriteOptions{Etag: etag, IdempotencyKey: apiresource.KeyOrNew(params.IdempotencyKey)}
		link = api.AuthLink{}
		if err := c.client.Resources().Write(ctx, linksPath, body, options, &link); err != nil {
			return c.explain(fmt.Errorf("failed to change %s %s: %w", noun, params.ID, err))
		}
		if apiresource.ValueOr(link.EventsEnabled, false) != params.Enabled {
			return errors.New("the server did not change live events for this account. This deployment may not support them yet")
		}
	}
	account := describe(link, c.integrationNames(ctx))
	return apiresource.PrintDocument(c.output, account, account.text()+"\n")
}

// Read reads one account.
func Read(ctx context.Context, client apiclient.Client, id string) (api.AuthLink, error) {
	var link api.AuthLink
	err := client.Resources().Read(ctx, linksPath+apiclient.IDPath(id), nil, &link)
	return link, err
}

// explain says why a paired events login is refused. Its permissions leave out connected accounts on purpose.
func (c *Command) explain(err error) error {
	if !errors.Is(err, apiclient.ErrForbidden) {
		return err
	}
	listener, _, profileErr := c.profile.ListenerProfile()
	if profileErr != nil || listener == "" {
		return err
	}
	return &apiclient.SetupError{Err: err, Message: strings.Join([]string{
		"this profile is paired for events, and a paired login cannot read or change connected accounts.",
		"Run the command again with your normal login: leave out --config-dir, or point it at a profile where you ran port auth login.",
	}, "\n")}
}
