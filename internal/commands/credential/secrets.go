package credential

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/output"
)

const (
	secretsPath = "/secrets"
	secretKind  = "secrets"
	secretNoun  = "secret"

	secretTypeAPIKey            = "API_KEY"
	secretTypePersonalToken     = "PERSONAL_ACCESS_TOKEN"
	secretTypeClientCredentials = "OAUTH2_CLIENT_CREDENTIALS"
)

// SecretCommand manages the credentials Port OS stores for the caller. Values go in and never come
// back out: the API returns details only.
type SecretCommand struct {
	apiClient apiclient.Client
	formatter output.Formatter
	input     InputReader
}

// NewSecretCommand creates a new secret command.
func NewSecretCommand(apiClient apiclient.Client, formatter output.Formatter, input InputReader) *SecretCommand {
	return &SecretCommand{apiClient: apiClient, formatter: formatter, input: input}
}

// SecretCreateParams contains parameters for secret create.
type SecretCreateParams struct {
	Type string
	// File holds the value for the types with one value, else the whole secret as JSON; - reads stdin.
	File string
	// EndpointURL is the provider address an API key is for.
	EndpointURL string
	// ClientID is the OAuth client ID that client credentials belong to.
	ClientID string
	// Replace is the ID of an existing secret to replace; empty creates one.
	Replace        string
	IdempotencyKey string
}

// secretDetails are the fields the API returns for every type of secret.
type secretDetails struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	OwnerID string `json:"ownerId"`
	Etag    string `json:"etag"`
}

// secretPage reads secrets as raw documents, so every type's own fields reach the JSON output.
type secretPage struct {
	Results           []json.RawMessage      `json:"results"`
	PaginationContext *api.PaginationContext `json:"paginationContext"`
}

// List prints one page of secrets, without their values.
func (c *SecretCommand) List(ctx context.Context, page apiresource.PageParams) error {
	if err := page.Validate(); err != nil {
		return err
	}
	var response secretPage
	if err := c.apiClient.Resources().Read(ctx, secretsPath, page.Values(), &response); err != nil {
		return apiresource.ListError("secrets", page, err)
	}
	details := make([]secretDetails, len(response.Results))
	for i, raw := range response.Results {
		if err := json.Unmarshal(raw, &details[i]); err != nil {
			return fmt.Errorf("failed to read a secret's details: %w", err)
		}
	}
	if c.formatter.IsJSON() {
		return apiresource.PrintPage(c.formatter, "secrets", "secrets", response.Results, response.PaginationContext, nil)
	}
	return apiresource.PrintPage(c.formatter, "secrets", "secrets", details, response.PaginationContext, func(secret secretDetails) string {
		return fmt.Sprintf("%s  %s", secret.Type, secret.ID)
	})
}

// Create stores a secret read from a file or standard input, or replaces an existing one.
func (c *SecretCommand) Create(ctx context.Context, params SecretCreateParams) error {
	secret, err := c.document(params)
	if err != nil {
		return err
	}
	options := apiclient.WriteOptions{IdempotencyKey: apiresource.KeyOrNew(params.IdempotencyKey), Secret: true}
	if params.Replace != "" {
		if options.Etag, err = c.readEtag(ctx, params.Replace); err != nil {
			return fmt.Errorf("failed to read secret %s: %w", params.Replace, err)
		}
		secret["id"] = params.Replace
	}
	var raw json.RawMessage
	if err := c.apiClient.Resources().Write(ctx, secretsPath, map[string]any{"secret": secret}, options, &raw); err != nil {
		return fmt.Errorf("failed to store the secret: %w", err)
	}
	var stored secretDetails
	if err := json.Unmarshal(raw, &stored); err != nil {
		return fmt.Errorf("failed to read the stored secret's details: %w", err)
	}
	return apiresource.PrintDocument(c.formatter, raw, fmt.Sprintf("Stored %s secret %s.\n", stored.Type, stored.ID))
}

// Delete deletes a secret. Without Yes it sends nothing.
func (c *SecretCommand) Delete(ctx context.Context, params apiresource.DeleteParams) error {
	path, err := apiresource.OwnedPath(params.ID, secretKind)
	if err != nil {
		return err
	}
	return apiresource.DeleteResource(ctx, c.apiClient, c.formatter, apiresource.Deletion{
		What: secretNoun, ID: params.ID, Path: path, Etag: params.Etag,
		ReadEtag: func(ctx context.Context) (string, error) { return c.readEtag(ctx, params.ID) },
		Yes:      params.Yes, IdempotencyKey: params.IdempotencyKey,
	})
}

// document builds the secret to store. The types with one value take it as the whole input.
func (c *SecretCommand) document(params SecretCreateParams) (map[string]any, error) {
	kind := strings.ToUpper(params.Type)
	if params.EndpointURL != "" && kind != secretTypeAPIKey {
		return nil, exitcode.NewInvalidArgument(fmt.Errorf("--endpoint-url is for %s secrets", secretTypeAPIKey))
	}
	if (params.ClientID != "") != (kind == secretTypeClientCredentials) {
		return nil, exitcode.NewInvalidArgument(fmt.Errorf("--client-id is required for %s secrets and only for them", secretTypeClientCredentials))
	}
	content, err := c.input.Read(params.File)
	if err != nil {
		return nil, err
	}
	secret := map[string]any{}
	valueField := map[string]string{
		secretTypeAPIKey: "apiKey", secretTypePersonalToken: "accessToken", secretTypeClientCredentials: "clientSecret",
	}[kind]
	if valueField == "" {
		// The decoder's error can quote the input, which is a secret, so it is not passed on.
		if err := json.Unmarshal(content, &secret); err != nil || secret == nil {
			return nil, exitcode.NewInvalidArgument(fmt.Errorf("a %s secret must be a JSON object of its fields", kind))
		}
	} else {
		value := strings.TrimRight(string(content), "\r\n")
		if value == "" {
			return nil, exitcode.NewInvalidArgument(errors.New("the secret value is empty"))
		}
		secret[valueField] = value
	}
	secret["type"] = kind
	if params.EndpointURL != "" {
		secret["endpointUrl"] = params.EndpointURL
	}
	if params.ClientID != "" {
		secret["clientId"] = params.ClientID
	}
	return secret, nil
}

// readEtag finds a secret's version through the list, because the API has no read of one secret.
func (c *SecretCommand) readEtag(ctx context.Context, id string) (string, error) {
	var response secretPage
	if err := c.apiClient.Resources().Read(ctx, secretsPath, url.Values{"id": {id}}, &response); err != nil {
		return "", err
	}
	for _, raw := range response.Results {
		var details secretDetails
		if err := json.Unmarshal(raw, &details); err != nil {
			return "", err
		}
		if details.ID == id && details.Etag != "" {
			return details.Etag, nil
		}
	}
	return "", errors.New("no such secret")
}
