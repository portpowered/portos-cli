package credential

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/output"
)

const (
	oauthClientsPath      = "/oauth-clients"
	oauthClientKind       = "oauth-clients"
	oauthClientNoun       = "OAuth app"
	oauthClientSecretNoun = "OAuth app secret"
)

// OAuthClientCommand manages OAuth apps and their client secrets.
type OAuthClientCommand struct {
	apiClient apiclient.Client
	formatter output.Formatter
	input     InputReader
}

// NewOAuthClientCommand creates a new OAuth client command.
func NewOAuthClientCommand(apiClient apiclient.Client, formatter output.Formatter, input InputReader) *OAuthClientCommand {
	return &OAuthClientCommand{apiClient: apiClient, formatter: formatter, input: input}
}

// OAuthClientParams contains parameters for oauth-client create and update. An unset field keeps
// its value on update and takes the server's default on create.
type OAuthClientParams struct {
	// File is a JSON document of the API's client fields, applied before the other fields; - reads stdin.
	File           string
	Name           string
	RedirectURIs   []string
	GrantTypes     []string
	AuthMethod     string
	Scopes         []string
	AllowedOrigins []string
	Etag           string
	IdempotencyKey string
}

// List prints one page of OAuth apps.
func (c *OAuthClientCommand) List(ctx context.Context, page apiresource.PageParams) error {
	if err := page.Validate(); err != nil {
		return err
	}
	var response api.EnumerateOAuthClientsResponse
	if err := c.apiClient.Resources().Read(ctx, oauthClientsPath, page.Values(), &response); err != nil {
		return apiresource.ListError("OAuth apps", page, err)
	}
	return apiresource.PrintPage(c.formatter, "oauthClients", "OAuth apps", response.Results, &response.PaginationContext, func(client api.OAuthClient) string {
		return fmt.Sprintf("%s  %s", client.ClientName, client.Id)
	})
}

// Show prints one OAuth app.
func (c *OAuthClientCommand) Show(ctx context.Context, id string) error {
	client, _, err := c.read(ctx, id)
	if err != nil {
		return err
	}
	return apiresource.PrintDocument(c.formatter, client, oauthClientText(*client))
}

// Create registers an OAuth app. The API returns a confidential app's secret only this once.
func (c *OAuthClientCommand) Create(ctx context.Context, params OAuthClientParams) error {
	var request api.UpsertOAuthClientRequest
	if err := c.apply(&request, params); err != nil {
		return err
	}
	if strings.TrimSpace(request.ClientName) == "" {
		return exitcode.NewInvalidArgument(errors.New("--name is required"))
	}
	request.Id = nil
	return c.write(ctx, request, "", params.IdempotencyKey, "Created")
}

// Update replaces an OAuth app with its current document plus the given fields.
func (c *OAuthClientCommand) Update(ctx context.Context, id string, params OAuthClientParams) error {
	current, _, err := c.read(ctx, id)
	if err != nil {
		return err
	}
	// The API replaces the whole document, so carry over every writable field it returned.
	raw, err := json.Marshal(current)
	if err != nil {
		return fmt.Errorf("failed to encode the current OAuth app: %w", err)
	}
	var request api.UpsertOAuthClientRequest
	if err := json.Unmarshal(raw, &request); err != nil {
		return fmt.Errorf("failed to read the current OAuth app: %w", err)
	}
	request.ClientSecret = nil
	if err := c.apply(&request, params); err != nil {
		return err
	}
	request.Id = &current.Id
	etag := params.Etag
	if etag == "" {
		etag = current.Etag
	}
	return c.write(ctx, request, etag, params.IdempotencyKey, "Updated")
}

// Delete deletes an OAuth app. Without Yes it sends nothing.
func (c *OAuthClientCommand) Delete(ctx context.Context, params apiresource.DeleteParams) error {
	path, err := apiresource.OwnedPath(params.ID, oauthClientKind)
	if err != nil {
		return err
	}
	return apiresource.DeleteResource(ctx, c.apiClient, c.formatter, apiresource.Deletion{
		What: oauthClientNoun, ID: params.ID, Path: path, Etag: params.Etag, ReadEtag: apiresource.EtagAt(c.apiClient, path),
		Yes: params.Yes, IdempotencyKey: params.IdempotencyKey,
	})
}

// ListSecrets prints one page of an app's client secrets, masked.
func (c *OAuthClientCommand) ListSecrets(ctx context.Context, clientID string, page apiresource.PageParams) error {
	if err := page.Validate(); err != nil {
		return err
	}
	path, err := oauthClientSecretsPath(clientID, "")
	if err != nil {
		return err
	}
	var response api.ListOAuthClientSecretsResponse
	if err := c.apiClient.Resources().Read(ctx, path, page.Values(), &response); err != nil {
		return apiresource.ListError("OAuth app secrets", page, err)
	}
	return apiresource.PrintPage(c.formatter, "secrets", "secrets", response.Results, &response.PaginationContext, func(secret api.OAuthClientSecretInfo) string {
		return fmt.Sprintf("%s  %s  created %s", secret.Id, secret.MaskedPreview, secret.CreatedAt)
	})
}

// CreateSecret adds a client secret and prints its value, which the API returns only this once.
func (c *OAuthClientCommand) CreateSecret(ctx context.Context, clientID, idempotencyKey string) error {
	path, err := oauthClientSecretsPath(clientID, "")
	if err != nil {
		return err
	}
	var created api.GenerateOAuthClientSecretResponse
	options := apiclient.WriteOptions{IdempotencyKey: apiresource.KeyOrNew(idempotencyKey)}
	if err := c.apiClient.Resources().Write(ctx, path, struct{}{}, options, &created); err != nil {
		return fmt.Errorf("failed to create a secret for OAuth app %s: %w", clientID, err)
	}
	return apiresource.PrintDocument(c.formatter, created, fmt.Sprintf("Created OAuth app secret %s.\n%s\nIt is not shown again.\n", created.Id, created.ClientSecret))
}

// DeleteSecret revokes one client secret. Without Yes it sends nothing.
func (c *OAuthClientCommand) DeleteSecret(ctx context.Context, clientID string, params apiresource.DeleteParams) error {
	path, err := oauthClientSecretsPath(clientID, params.ID)
	if err != nil {
		return err
	}
	return apiresource.DeleteResource(ctx, c.apiClient, c.formatter, apiresource.Deletion{
		What: oauthClientSecretNoun, ID: params.ID, Path: path, Etag: params.Etag, ReadEtag: apiresource.EtagAt(c.apiClient, path),
		Yes: params.Yes, IdempotencyKey: params.IdempotencyKey,
	})
}

func (c *OAuthClientCommand) read(ctx context.Context, id string) (*api.OAuthClient, string, error) {
	path, err := apiresource.OwnedPath(id, oauthClientKind)
	if err != nil {
		return nil, "", err
	}
	var client api.OAuthClient
	if err := c.apiClient.Resources().Read(ctx, path, nil, &client); err != nil {
		return nil, "", fmt.Errorf("failed to read OAuth app %s: %w", id, err)
	}
	return &client, path, nil
}

// apply sets the fields of the file, then the fields given one by one.
func (c *OAuthClientCommand) apply(request *api.UpsertOAuthClientRequest, params OAuthClientParams) error {
	if params.File != "" {
		document, err := c.input.Read(params.File)
		if err != nil {
			return err
		}
		decoder := json.NewDecoder(bytes.NewReader(document))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(request); err != nil {
			return exitcode.NewInvalidArgument(fmt.Errorf("%s is not a JSON object of OAuth app fields: %w", params.File, err))
		}
	}
	if params.Name != "" {
		request.ClientName = params.Name
	}
	if params.RedirectURIs != nil {
		request.RedirectUris = &params.RedirectURIs
	}
	if params.AllowedOrigins != nil {
		request.AllowedOrigins = &params.AllowedOrigins
	}
	if params.GrantTypes != nil {
		grants := convertAll[api.UpsertOAuthClientRequestGrantTypes](params.GrantTypes)
		request.GrantTypes = &grants
	}
	if params.Scopes != nil {
		scopes := convertAll[api.OAuthScope](params.Scopes)
		request.Scopes = &scopes
	}
	if params.AuthMethod != "" {
		method := api.UpsertOAuthClientRequestTokenEndpointAuthMethod(params.AuthMethod)
		request.TokenEndpointAuthMethod = &method
	}
	return nil
}

func (c *OAuthClientCommand) write(ctx context.Context, request api.UpsertOAuthClientRequest, etag, idempotencyKey, done string) error {
	var client api.OAuthClient
	options := apiclient.WriteOptions{Etag: etag, IdempotencyKey: apiresource.KeyOrNew(idempotencyKey), Secret: true}
	if err := c.apiClient.Resources().Write(ctx, oauthClientsPath, request, options, &client); err != nil {
		return fmt.Errorf("failed to save the OAuth app: %w", err)
	}
	text := done + " " + oauthClientText(client)
	if secret := apiresource.ValueOr(client.ClientSecret, ""); secret != "" {
		text += fmt.Sprintf("  secret:        %s\nThe secret is not shown again.\n", secret)
	}
	return apiresource.PrintDocument(c.formatter, client, text)
}

func oauthClientSecretsPath(clientID, secretID string) (string, error) {
	path, err := apiresource.OwnedPath(clientID, oauthClientKind)
	if err != nil {
		return "", err
	}
	path += "/secrets"
	if secretID != "" {
		if strings.Contains(secretID, "/") {
			return "", exitcode.NewInvalidArgument(fmt.Errorf("%q is not a secret ID, as oauth-client secret list prints it", secretID))
		}
		path += apiclient.IDPath(secretID)
	}
	return path, nil
}

func oauthClientText(client api.OAuthClient) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s\n", client.ClientName)
	for _, field := range []struct{ name, value string }{
		{"id", client.Id}, {"client id", client.ClientId},
		{"redirect uris", strings.Join(apiresource.ValueOr(client.RedirectUris, nil), ", ")},
		{"grant types", strings.Join(convertAll[string](apiresource.ValueOr(client.GrantTypes, nil)), ", ")},
		{"auth method", string(apiresource.ValueOr(client.TokenEndpointAuthMethod, ""))},
		{"scopes", strings.Join(convertAll[string](apiresource.ValueOr(client.Scopes, nil)), " ")},
	} {
		if field.value != "" {
			fmt.Fprintf(&sb, "  %-14s %s\n", field.name+":", field.value)
		}
	}
	return sb.String()
}

func convertAll[To, From ~string](values []From) []To {
	converted := make([]To, len(values))
	for i, value := range values {
		converted[i] = To(value)
	}
	return converted
}
