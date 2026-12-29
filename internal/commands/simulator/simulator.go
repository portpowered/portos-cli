package simulator

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/output"
)

const (
	simulatorsPath = "/endpoint-simulators"
	simulatorNoun  = "simulated device"
)

// poweredTypes are the simulated device types that take turn-on and turn-off.
var poweredTypes = []api.SimulatorDeviceType{
	api.SimulatorDeviceTypeLight, api.SimulatorDeviceTypeColoredLight, api.SimulatorDeviceTypeSwitch,
	api.SimulatorDeviceTypePlug, api.SimulatorDeviceTypeFan, api.SimulatorDeviceTypeTelevision,
	api.SimulatorDeviceTypeVacuum, api.SimulatorDeviceTypeSensor,
}

// SimulatorCommand manages simulated devices, which behave as endpoints without any hardware.
type SimulatorCommand struct {
	apiClient apiclient.Client
	formatter output.Formatter
}

// NewSimulatorCommand creates a new simulator command.
func NewSimulatorCommand(apiClient apiclient.Client, formatter output.Formatter) *SimulatorCommand {
	return &SimulatorCommand{apiClient: apiClient, formatter: formatter}
}

// SimulatorCreateParams contains parameters for simulator create.
type SimulatorCreateParams struct {
	Name       string
	DeviceType string
	// Configuration is the simulator's configuration as JSON; empty takes the device type's defaults.
	Configuration  string
	IdempotencyKey string
}

// List prints one page of simulated devices.
func (c *SimulatorCommand) List(ctx context.Context, page apiresource.PageParams) error {
	if err := page.Validate(); err != nil {
		return err
	}
	var response api.SimulatorQueryResponse
	if err := c.apiClient.Resources().Read(ctx, simulatorsPath, page.Values(), &response); err != nil {
		return apiresource.ListError("simulated devices", page, err)
	}
	return apiresource.PrintPage(c.formatter, "simulators", "simulated devices", response.Results, response.PaginationContext, simulatorText)
}

// Show prints one simulated device.
func (c *SimulatorCommand) Show(ctx context.Context, ref string) error {
	id, err := apiresource.FullID(ctx, c.apiClient, ref)
	if err != nil {
		return err
	}
	var simulator api.Simulator
	if err := c.apiClient.Resources().Read(ctx, simulatorsPath+apiclient.IDPath(id), nil, &simulator); err != nil {
		return fmt.Errorf("failed to read simulated device %s: %w", ref, err)
	}
	return apiresource.PrintDocument(c.formatter, simulator, simulatorText(simulator)+"\n")
}

// Create makes a simulated device, and with it the endpoint that messages go to.
func (c *SimulatorCommand) Create(ctx context.Context, params SimulatorCreateParams) error {
	name, err := apiresource.PlainName(params.Name)
	if err != nil {
		return err
	}
	request := api.UpsertSimulatorRequest{Name: name, DeviceType: api.UpsertSimulatorRequestDeviceType(strings.ToUpper(params.DeviceType))}
	if params.Configuration != "" {
		if err := json.Unmarshal([]byte(params.Configuration), &request.Configuration); err != nil {
			return exitcode.NewInvalidArgument(fmt.Errorf("--configuration must be a JSON object: %w", err))
		}
	}
	var simulator api.Simulator
	options := apiclient.WriteOptions{IdempotencyKey: apiresource.KeyOrNew(params.IdempotencyKey)}
	if err := c.apiClient.Resources().Write(ctx, simulatorsPath, request, options, &simulator); err != nil {
		return fmt.Errorf("failed to create the simulated device: %w", err)
	}
	return apiresource.PrintDocument(c.formatter, simulator, "Created "+simulatorText(simulator)+"\n"+c.turnOnText(ctx, simulator))
}

// Delete deletes a simulated device and its endpoint. Without Yes it sends nothing.
func (c *SimulatorCommand) Delete(ctx context.Context, params apiresource.DeleteParams) error {
	id, err := apiresource.FullID(ctx, c.apiClient, params.ID)
	if err != nil {
		return err
	}
	path := simulatorsPath + apiclient.IDPath(id)
	return apiresource.DeleteResource(ctx, c.apiClient, c.formatter, apiresource.Deletion{
		What: simulatorNoun, ID: id, Path: path, Etag: params.Etag, ReadEtag: apiresource.EtagAt(c.apiClient, path),
		Yes: params.Yes, IdempotencyKey: params.IdempotencyKey,
	})
}

// turnOnText returns the command that turns a new device on, or nothing for a device without power.
func (c *SimulatorCommand) turnOnText(ctx context.Context, simulator api.Simulator) string {
	if simulator.AssociatedEndpointId == nil || !slices.Contains(poweredTypes, simulator.DeviceType) {
		return ""
	}
	return fmt.Sprintf("Turn it on: port message turn-on %s\n", c.apiClient.Resources().ShortID(ctx, *simulator.AssociatedEndpointId))
}

func simulatorText(simulator api.Simulator) string {
	return fmt.Sprintf("%s  %s  %s\n  endpoint: %s", simulator.Name.Value, simulator.DeviceType, simulator.Id, apiresource.ValueOr(simulator.AssociatedEndpointId, "none"))
}
