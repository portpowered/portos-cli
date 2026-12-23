package credential

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/output"
)

const (
	tokensPath   = "/tokens"
	tokenKind    = "tokens"
	tokenNoun    = "access token"
	tokenSubject = "~self"
)

// TokenCommand manages the caller's access tokens.
type TokenCommand struct {
	apiClient apiclient.Client
	formatter output.Formatter
}

// NewTokenCommand creates a new token command.
func NewTokenCommand(apiClient apiclient.Client, formatter output.Formatter) *TokenCommand {
	return &TokenCommand{apiClient: apiClient, formatter: formatter}
}

// TokenCreateParams contains parameters for token create.
type TokenCreateParams struct {
	Label string
	// Purpose is API or WEBSITE_LOGIN.
	Purpose string
	Scopes  []string
	// ExpiresIn is the lifetime; zero takes the server's default.
	ExpiresIn      time.Duration
	IdempotencyKey string
}

// List prints one page of tokens. The API never returns a token's value here.
func (c *TokenCommand) List(ctx context.Context, page apiresource.PageParams) error {
	if err := page.Validate(); err != nil {
		return err
	}
	var response api.EnumerateTokensResponse
	if err := c.apiClient.Resources().Read(ctx, tokensPath, page.Values(), &response); err != nil {
		return apiresource.ListError("access tokens", page, err)
	}
	return apiresource.PrintPage(c.formatter, "tokens", "access tokens", response.Results, response.PaginationContext, tokenText)
}

// Show prints one token's details, never its value.
func (c *TokenCommand) Show(ctx context.Context, id string) error {
	token, err := c.read(ctx, id)
	if err != nil {
		return err
	}
	return apiresource.PrintDocument(c.formatter, token, tokenText(*token)+"\n")
}

// Create makes a token and prints its value, which the API returns only this once.
func (c *TokenCommand) Create(ctx context.Context, params TokenCreateParams) error {
	if params.ExpiresIn < 0 || (params.ExpiresIn > 0 && params.ExpiresIn < time.Second) {
		return exitcode.NewInvalidArgument(errors.New("--expires-in must be at least one second"))
	}
	purpose, subject := api.TokenPurpose(params.Purpose), tokenSubject
	request := api.CreateTokenRequest{Purpose: &purpose, Subject: &subject, Label: apiresource.Optional(params.Label), Scope: apiresource.Optional(strings.Join(params.Scopes, " "))}
	if params.ExpiresIn > 0 {
		seconds := int(params.ExpiresIn / time.Second)
		request.ExpiresIn = &seconds
	}
	var created api.CreateTokenResponse
	options := apiclient.WriteOptions{IdempotencyKey: apiresource.KeyOrNew(params.IdempotencyKey)}
	if err := c.apiClient.Resources().Write(ctx, tokensPath, request, options, &created); err != nil {
		return fmt.Errorf("failed to create the access token: %w", err)
	}
	return apiresource.PrintDocument(c.formatter, created, fmt.Sprintf("Created access token %s, valid until %s.\n%s\nIt is a secret and is not shown again. Revoke it with: port token revoke %s --yes\n",
		created.Id, created.ExpiresAt.Local().Format(time.RFC3339), apiresource.ValueOr(created.Token, "(the server returned no token value)"), created.Id))
}

// Rename changes a token's label, the only part of a token that can change.
func (c *TokenCommand) Rename(ctx context.Context, id, label, idempotencyKey string) error {
	current, err := c.read(ctx, id)
	if err != nil {
		return err
	}
	var updated api.TokenListItem
	options := apiclient.WriteOptions{Etag: current.Etag, IdempotencyKey: apiresource.KeyOrNew(idempotencyKey)}
	if err := c.apiClient.Resources().Write(ctx, tokensPath, api.CreateTokenRequest{Id: &id, Label: &label}, options, &updated); err != nil {
		return fmt.Errorf("failed to rename access token %s: %w", id, err)
	}
	return apiresource.PrintDocument(c.formatter, updated, fmt.Sprintf("Access token %s is labelled %q.\n", id, label))
}

// Revoke deletes a token, so it stops working. Without Yes it sends nothing.
func (c *TokenCommand) Revoke(ctx context.Context, params apiresource.DeleteParams) error {
	path, err := apiresource.OwnedPath(params.ID, tokenKind)
	if err != nil {
		return err
	}
	return apiresource.DeleteResource(ctx, c.apiClient, c.formatter, apiresource.Deletion{
		What: tokenNoun, ID: params.ID, Path: path, Etag: params.Etag, ReadEtag: apiresource.EtagAt(c.apiClient, path),
		Yes: params.Yes, IdempotencyKey: params.IdempotencyKey,
	})
}

func (c *TokenCommand) read(ctx context.Context, id string) (*api.TokenListItem, error) {
	path, err := apiresource.OwnedPath(id, tokenKind)
	if err != nil {
		return nil, err
	}
	var token api.TokenListItem
	if err := c.apiClient.Resources().Read(ctx, path, nil, &token); err != nil {
		return nil, fmt.Errorf("failed to read access token %s: %w", id, err)
	}
	return &token, nil
}

func tokenText(token api.TokenListItem) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s  %s\n  purpose: %s", apiresource.ValueOr(token.Label, "(no label)"), apiresource.ValueOr(token.Id, ""), apiresource.ValueOr(token.Purpose, "not recorded"))
	if token.ExpiresAt != nil {
		fmt.Fprintf(&sb, "\n  expires: %s", token.ExpiresAt.Local().Format(time.RFC3339))
	}
	if scope := apiresource.ValueOr(token.Scope, ""); scope != "" {
		fmt.Fprintf(&sb, "\n  scopes:  %s", scope)
	}
	return sb.String()
}
