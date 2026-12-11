package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/auth"
	"github.com/portpowered/portos-cli/internal/config"
	"go.uber.org/zap"
)

// notSignedInMessage tells the user how to get a token when there is none.
const notSignedInMessage = "not signed in: run 'port auth login' to sign in"

// TokenParams contains parameters for the Token command.
type TokenParams struct {
	// Refresh redeems the refresh token even when the stored access token is not near expiry.
	Refresh bool
}

// TokenResult is what `port auth token --json` prints.
type TokenResult struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	// ExpiresAt is the token's exp claim (RFC 3339 in JSON); nil when the token carries none.
	ExpiresAt  *time.Time `json:"expires_at"`
	APIBaseURL string     `json:"api_base_url"`
}

// Token prints the access token the CLI would send, refreshing a stored token near expiry first the
// same way API calls do (GetAccessToken), so tools can authenticate as the signed-in user.
func (c *AuthCommand) Token(ctx context.Context, params TokenParams) error {
	result, err := c.currentToken(ctx, params)
	if err != nil {
		return err
	}
	if c.formatter.IsJSON() {
		return c.formatter.Print(result)
	}
	return c.formatter.Print(result.AccessToken)
}

func (c *AuthCommand) currentToken(ctx context.Context, params TokenParams) (*TokenResult, error) {
	mgr, err := c.configProvider.GetManager()
	if err != nil {
		return nil, err
	}
	cfg, err := mgr.LoadConfig()
	if err != nil {
		return nil, err
	}

	// An environment token is the caller's own; the CLI neither refreshes nor stores it.
	if envToken := os.Getenv(config.EnvAccessToken); envToken != "" {
		if params.Refresh {
			return nil, fmt.Errorf("--refresh cannot renew %s; unset it to use the stored login", config.EnvAccessToken)
		}
		c.logger.Logger().Debug("auth token from environment")
		return newTokenResult(envToken, "", cfg.APIBaseURL), nil
	}

	if params.Refresh {
		if err := c.forceRefresh(ctx, mgr); err != nil {
			return nil, err
		}
	}
	token, err := c.authService.GetAccessToken(ctx)
	if err != nil {
		return nil, signInRequired(err)
	}
	creds, err := mgr.LoadCredentials()
	if err != nil {
		return nil, err
	}
	c.logger.Logger().Debug("auth token from stored credentials", zap.Bool("forced_refresh", params.Refresh))
	return newTokenResult(token, creds.TokenType, cfg.APIBaseURL), nil
}

// forceRefresh redeems the stored refresh token; a login without one cannot be refreshed.
func (c *AuthCommand) forceRefresh(ctx context.Context, mgr *config.Manager) error {
	creds, err := mgr.LoadCredentials()
	if err != nil {
		return err
	}
	if creds.AccessToken == "" && creds.RefreshToken == "" {
		return &apiclient.SetupError{Message: notSignedInMessage, Err: auth.ErrNoCredentials}
	}
	if creds.RefreshToken == "" {
		return &apiclient.SetupError{Message: "this login has no refresh token: run 'port auth login' to sign in again", Err: auth.ErrTokenExpired}
	}
	if err := c.authService.RefreshToken(ctx); err != nil {
		return signInRequired(err)
	}
	return nil
}

// signInRequired keeps the auth service's message (and its sentinel, for the exit code) instead of
// letting the error handler replace it with the generic "token invalid or expired".
func signInRequired(err error) error {
	switch {
	case errors.Is(err, auth.ErrNoCredentials):
		return &apiclient.SetupError{Message: notSignedInMessage, Err: err}
	case errors.Is(err, auth.ErrTokenExpired), errors.Is(err, auth.ErrTokenInvalid):
		return apiclient.NewSetupErrorWrapping(err)
	}
	return err
}

func newTokenResult(token, tokenType, apiBaseURL string) *TokenResult {
	if tokenType == "" {
		tokenType = "Bearer"
	}
	result := &TokenResult{AccessToken: token, TokenType: tokenType, APIBaseURL: apiBaseURL}
	if exp, err := auth.TokenExpiry(token); err == nil {
		exp = exp.UTC()
		result.ExpiresAt = &exp
	}
	return result
}
