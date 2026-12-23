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
	"github.com/portpowered/portos-cli/internal/compactref"
)

// ResourcesClientImpl implements ResourcesClient.
type ResourcesClientImpl struct {
	client *ClientImpl
}

// Read decodes GET path with the query values that are set into out.
func (r *ResourcesClientImpl) Read(ctx context.Context, path string, query url.Values, out any) error {
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	resp, err := r.client.doRequest(ctx, http.MethodGet, path, nil, nil)
	if err != nil {
		return err
	}
	return r.client.handleResponse(resp, out)
}

// Write sends body as POST path and decodes the response into out.
func (r *ResourcesClientImpl) Write(ctx context.Context, path string, body any, options WriteOptions, out any) error {
	encoded, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("failed to encode the request: %w", err)
	}
	if options.Secret {
		ctx = withSecretBody(ctx)
	}
	resp, err := r.client.doRequest(ctx, http.MethodPost, path, bytes.NewReader(encoded), options.headers())
	if err != nil {
		return err
	}
	return r.client.handleResponse(resp, out)
}

// Delete sends DELETE path.
func (r *ResourcesClientImpl) Delete(ctx context.Context, path string, options WriteOptions) error {
	resp, err := r.client.doRequest(ctx, http.MethodDelete, path, nil, options.headers())
	if err != nil {
		return err
	}
	return r.client.handleResponse(resp, nil)
}

// FullID returns the full resource ID a short reference stands for; any other ID is unchanged.
func (r *ResourcesClientImpl) FullID(ctx context.Context, ref string) (string, error) {
	return r.client.fullID(ctx, ref)
}

// ShortID returns the short reference of a resource the caller or system zero owns, else id unchanged.
func (r *ResourcesClientImpl) ShortID(ctx context.Context, id string) string {
	principal, err := r.client.principal(ctx)
	if err != nil {
		return id
	}
	return compactref.Shorten(id, principal)
}

func (o WriteOptions) headers() map[string]string {
	headers := map[string]string{}
	if o.Etag != "" {
		headers["If-Match"] = o.Etag
	}
	if o.IdempotencyKey != "" {
		headers["Idempotency-Key"] = o.IdempotencyKey
	}
	return headers
}

// IDPath escapes a full resource ID, segment by segment, as the path that names it.
func IDPath(id string) string {
	parts := strings.Split(id, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return "/" + strings.Join(parts, "/")
}

func (c *ClientImpl) principal(ctx context.Context) (string, error) {
	namespace, kind, id, err := c.authService.GetPrincipalPathFromToken(ctx)
	if err != nil {
		return "", err
	}
	return namespace + "/" + kind + "/" + id, nil
}

// fullID expands a short reference. The token is read only when ref is one.
func (c *ClientImpl) fullID(ctx context.Context, ref string) (string, error) {
	if !compactref.IsShort(ref) {
		return ref, nil
	}
	principal, err := c.principal(ctx)
	if err != nil {
		return "", NewSetupErrorWrapping(err)
	}
	full, err := compactref.Expand(ref, principal)
	if err != nil {
		return "", NewSetupErrorWrapping(err)
	}
	return full, nil
}

// expandQuery returns query with the short references and bare interface names of its conditions
// written out in full. The given query is not changed.
func (c *ClientImpl) expandQuery(ctx context.Context, query api.Query) (api.Query, error) {
	if query.Match != nil && query.Match.Key != nil && query.Match.Value != nil {
		value := *query.Match.Value
		var err error
		switch *query.Match.Key {
		case "id", "groupId", "ownerId":
			value, err = c.fullID(ctx, value)
		case "interfaces":
			value = compactref.ExpandInterface(value)
		}
		if err != nil {
			return api.Query{}, err
		}
		query.Match = &api.QueryComparator{Key: query.Match.Key, Value: &value}
	}
	if query.Not != nil {
		not, err := c.expandQuery(ctx, *query.Not)
		if err != nil {
			return api.Query{}, err
		}
		query.Not = &not
	}
	for _, branch := range []**[]api.Query{&query.And, &query.Or} {
		if *branch == nil {
			continue
		}
		expanded := make([]api.Query, len(**branch))
		for i, part := range **branch {
			var err error
			if expanded[i], err = c.expandQuery(ctx, part); err != nil {
				return api.Query{}, err
			}
		}
		*branch = &expanded
	}
	return query, nil
}

type secretBodyKey struct{}

// withSecretBody marks a request whose body holds a credential, so debug logs leave the body out.
func withSecretBody(ctx context.Context) context.Context {
	return context.WithValue(ctx, secretBodyKey{}, true)
}

func hasSecretBody(ctx context.Context) bool {
	secret, _ := ctx.Value(secretBodyKey{}).(bool)
	return secret
}
