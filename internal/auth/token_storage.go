package auth

import (
	"fmt"

	"github.com/portpowered/portos-cli/internal/config"
)

// tokenStorage implements TokenStorage using the config manager provider
type tokenStorage struct {
	configProvider *config.ManagerProvider
}

// NewTokenStorage creates a new token storage instance
func NewTokenStorage(configProvider *config.ManagerProvider) TokenStorage {
	return &tokenStorage{
		configProvider: configProvider,
	}
}

// SaveCredentials saves authentication credentials using the config manager
func (ts *tokenStorage) SaveCredentials(creds *Credentials) error {
	if creds == nil {
		return fmt.Errorf("credentials cannot be nil")
	}
	mgr, err := ts.configProvider.GetManager()
	if err != nil {
		return err
	}
	return mgr.SaveCredentials(toConfig(creds))
}

// SaveRefreshedCredentials saves refreshed credentials unless another process replaced the login they renew
func (ts *tokenStorage) SaveRefreshedCredentials(redeemed string, creds *Credentials) error {
	mgr, err := ts.configProvider.GetManager()
	if err != nil {
		return err
	}
	return mgr.SaveRefreshedCredentials(redeemed, toConfig(creds))
}

// LoadCredentials loads authentication credentials from the config manager
func (ts *tokenStorage) LoadCredentials() (*Credentials, error) {
	return ts.read((*config.Manager).LoadCredentials)
}

// ReloadCredentials loads authentication credentials again, past the in-memory copy
func (ts *tokenStorage) ReloadCredentials() (*Credentials, error) {
	return ts.read((*config.Manager).ReloadCredentials)
}

// DeleteCredentials removes the stored login and returns it
func (ts *tokenStorage) DeleteCredentials() (*Credentials, error) {
	stored, err := ts.read((*config.Manager).StoredCredentials)
	if err != nil {
		return nil, err
	}
	if stored.AccessToken == "" && stored.RefreshToken == "" {
		return stored, nil
	}
	mgr, err := ts.configProvider.GetManager()
	if err != nil {
		return nil, err
	}
	return stored, mgr.SaveCredentials(&config.Credentials{})
}

func (ts *tokenStorage) read(load func(*config.Manager) (*config.Credentials, error)) (*Credentials, error) {
	mgr, err := ts.configProvider.GetManager()
	if err != nil {
		return nil, fmt.Errorf("failed to load credentials: %w", err)
	}
	creds, err := load(mgr)
	if err != nil {
		return nil, fmt.Errorf("failed to load credentials: %w", err)
	}
	return &Credentials{
		ListenerID:     creds.ListenerID,
		AllowSend:      creds.AllowSend,
		AccessToken:    creds.AccessToken,
		RefreshToken:   creds.RefreshToken,
		TokenType:      creds.TokenType,
		ExpiresAt:      creds.ExpiresAt,
		DPoPPrivateKey: creds.DPoPPrivateKey,
	}, nil
}

func toConfig(creds *Credentials) *config.Credentials {
	return &config.Credentials{
		ListenerID:     creds.ListenerID,
		AllowSend:      creds.AllowSend,
		AccessToken:    creds.AccessToken,
		RefreshToken:   creds.RefreshToken,
		TokenType:      creds.TokenType,
		ExpiresAt:      creds.ExpiresAt,
		DPoPPrivateKey: creds.DPoPPrivateKey,
	}
}
