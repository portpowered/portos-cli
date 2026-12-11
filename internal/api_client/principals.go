package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/portpowered/portos-cli/internal/api"
)

// PrincipalsClientImpl implements PrincipalsClient.
type PrincipalsClientImpl struct {
	client *ClientImpl
}

// List returns one page of GET /principals with the owner, id and pagination filters that are set.
func (p *PrincipalsClientImpl) List(ctx context.Context, params *api.ListPrincipalsParams) (*api.EnumeratePrincipalsResponse, error) {
	path := "/principals"
	query := []string{}
	if params != nil {
		for _, f := range []struct {
			name  string
			value *string
		}{{"owner", params.Owner}, {"id", params.Id}, {"nextToken", params.NextToken}} {
			if f.value != nil && *f.value != "" {
				query = append(query, f.name+"="+url.QueryEscape(*f.value))
			}
		}
		if params.MaxResults != nil {
			query = append(query, fmt.Sprintf("maxResults=%d", *params.MaxResults))
		}
	}
	if len(query) > 0 {
		path += "?" + strings.Join(query, "&")
	}
	resp, err := p.client.doRequest(ctx, http.MethodGet, path, nil, nil)
	if err != nil {
		return nil, err
	}
	var result api.EnumeratePrincipalsResponse
	if err := p.client.handleResponse(resp, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// Delete erases the principal id at version etag (If-Match) with a fresh Idempotency-Key. The path
// names the principal by its key, the last segment of its id.
func (p *PrincipalsClientImpl) Delete(ctx context.Context, id, etag string) error {
	key := id[strings.LastIndex(id, "/")+1:]
	resp, err := p.client.doRequest(ctx, http.MethodDelete, "/principals/"+url.PathEscape(key), nil, map[string]string{
		"If-Match": etag, "Idempotency-Key": uuid.NewString(),
	})
	if err != nil {
		return err
	}
	return p.client.handleResponse(resp, nil)
}
