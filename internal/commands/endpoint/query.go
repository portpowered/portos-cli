package endpoint

import (
	"context"
	"errors"
	"fmt"

	"github.com/portpowered/portos-cli/internal/api"
	"github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/exitcode"
)

// EndpointFilter holds the filter flags of endpoint query. Every set filter must match.
type EndpointFilter struct {
	Name         string
	Type         string
	Manufacturer string
	Model        string
	SerialNumber string
	Interface    string
	Group        string
	Owner        string
	Enablement   string
}

// EndpointQueryParams contains parameters for the endpoint query command.
type EndpointQueryParams struct {
	// Query is a whole query expression as JSON; it cannot be combined with Filter.
	Query  string
	Filter EndpointFilter
	// Attributes returns each endpoint's reported state.
	Attributes bool
	// Force reads the state from the devices; it implies Attributes.
	Force                 bool
	IncludeChildEndpoints bool
	MaxResults            int
	NextToken             string
}

// query turns the set filters into one query expression.
func (f EndpointFilter) query() api.Query {
	var parts []api.Query
	for _, filter := range []struct{ key, value string }{
		{"name", f.Name}, {"type", f.Type}, {"manufacturer", f.Manufacturer}, {"model", f.Model},
		{"serialNumber", f.SerialNumber}, {"interfaces", f.Interface}, {"groupId", f.Group},
		{"ownerId", f.Owner}, {"enablement", f.Enablement},
	} {
		if filter.value != "" {
			key, value := filter.key, filter.value
			parts = append(parts, api.Query{Match: &api.QueryComparator{Key: &key, Value: &value}})
		}
	}
	switch len(parts) {
	case 0:
		return api.Query{}
	case 1:
		return parts[0]
	}
	return api.Query{And: &parts}
}

// Query prints one page of the endpoints a query expression or the filter flags match.
func (c *EndpointCommand) Query(ctx context.Context, params EndpointQueryParams) error {
	page := apiresource.PageParams{MaxResults: params.MaxResults, NextToken: params.NextToken}
	if err := page.Validate(); err != nil {
		return err
	}
	query := params.Filter.query()
	if params.Query != "" {
		if query != (api.Query{}) {
			return exitcode.NewInvalidArgument(errors.New("give either a JSON query or filter flags, not both"))
		}
		parsed, err := apiresource.DecodeQuery(params.Query)
		if err != nil {
			return err
		}
		query = *parsed
	}
	request := api.EndpointQueryRequest{Query: query}
	if params.Attributes || params.Force {
		request.Expand = &[]api.EndpointQueryRequestExpand{api.EndpointQueryRequestExpandInterfacesAttributes}
	}
	if params.Force {
		request.ForceDeviceQuery = &params.Force
	}
	if params.IncludeChildEndpoints {
		request.IncludeChildEndpoints = &params.IncludeChildEndpoints
	}
	if params.MaxResults > 0 || params.NextToken != "" {
		request.PaginationContext = &api.PaginationRequestContext{NextToken: apiresource.Optional(params.NextToken)}
		if params.MaxResults > 0 {
			request.PaginationContext.MaxResults = &params.MaxResults
		}
	}
	response, err := c.apiClient.Endpoints().Query(ctx, request)
	if err != nil {
		return apiresource.ListError("endpoints", page, err)
	}
	result := ListResult{Endpoints: make([]EndpointDisplay, len(response.Results))}
	for i, endpoint := range response.Results {
		result.Endpoints[i] = c.transformEndpoint(ctx, endpoint)
		if request.Expand != nil {
			result.Endpoints[i].State = stateFromAttributes(endpoint.Attributes)
			result.Endpoints[i].StateErrors = stateErrorsFromAttributes(endpoint.Attributes)
		}
	}
	if response.PaginationContext != nil {
		result.NextToken = response.PaginationContext.NextToken
	}
	if response.Errors != nil {
		result.Errors = *response.Errors
		// A device that did not answer leaves the rest of the page usable, so say so beside it.
		for _, failure := range *response.Errors {
			fmt.Fprintf(c.stderr, "warning: %s\n", failure.Message)
		}
	}
	if c.formatter.IsJSON() {
		return c.formatter.Print(result)
	}
	return c.printListHumanReadable(result)
}
