package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/flags"
	"github.com/portpowered/portos-cli/internal/logging"
)

// loginClient is a token endpoint that runs onRefresh while a refresh is in flight.
type loginClient struct {
	fakeBrowserClient
	redeemed  []string
	onRefresh func()
}

func (c *loginClient) RefreshAccessToken(_ context.Context, req RefreshGrantRequest) (*TokenResponse, error) {
	c.redeemed = append(c.redeemed, req.RefreshToken)
	if c.onRefresh != nil {
		c.onRefresh()
	}
	return c.response, nil
}

// portProcess is what one port process holds: its own in-memory credentials over the shared config dir.
func portProcess(t *testing.T, dir string, client BrowserAuthClient) *ServiceImpl {
	t.Helper()
	provider := config.NewManagerProvider(&flags.GlobalFlags{ConfigDirPath: dir})
	return &ServiceImpl{tokenStorage: NewTokenStorage(provider), browserClient: client, configProvider: provider, logger: logging.NewLoggerRef()}
}

func signIn(t *testing.T, dir string, creds *Credentials) {
	t.Helper()
	if err := portProcess(t, dir, nil).tokenStorage.SaveCredentials(creds); err != nil {
		t.Fatal(err)
	}
}

func storedLogin(t *testing.T, dir string) *config.Credentials {
	t.Helper()
	manager, err := config.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := manager.StoredCredentials()
	if err != nil {
		t.Fatal(err)
	}
	return stored
}

// PORTOS_ACCESS_TOKEN names the caller. Near its expiry the CLI once refreshed the stored login instead
// and ran the command as that account.
func TestEnvironmentTokenIsNeverReplacedByTheStoredLogin(t *testing.T) {
	stored := &Credentials{AccessToken: generateTestJWTWithExpiry(t, time.Now().Add(time.Hour)), RefreshToken: "stored-r"}
	other := &TokenResponse{AccessToken: generateTestJWTWithExpiry(t, time.Now().Add(2*time.Hour))}

	for name, tc := range map[string]struct {
		lifetime time.Duration
		want     error
	}{
		"a short-lived token is sent until it expires": {lifetime: 4 * time.Minute},
		"an expired token is an error":                 {lifetime: -time.Minute, want: ErrTokenExpired},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			signIn(t, dir, stored)
			envToken := generateTestJWTWithExpiry(t, time.Now().Add(tc.lifetime))
			t.Setenv(config.EnvAccessToken, envToken)
			client := &loginClient{fakeBrowserClient: fakeBrowserClient{response: other}}

			got, err := portProcess(t, dir, client).GetAccessToken(t.Context())
			if !errors.Is(err, tc.want) || (err == nil && got != envToken) {
				t.Fatalf("err = %v, sent the environment token = %v", err, got == envToken)
			}
			if len(client.redeemed) != 0 || storedLogin(t, dir).RefreshToken != "stored-r" {
				t.Fatalf("the stored login was used or changed: redeemed %v", client.redeemed)
			}
		})
	}
}

// A session host, `port serve` or a long recording keeps credentials in memory for hours. Its refresh must
// not bring back a login the user has since ended or replaced.
func TestRefreshRespectsALoginChangedByAnotherProcess(t *testing.T) {
	expiring := &Credentials{AccessToken: generateTestJWTWithExpiry(t, time.Now().Add(time.Minute)), RefreshToken: "old-r"}
	fresh := generateTestJWTWithExpiry(t, time.Now().Add(time.Hour))
	replacement := &Credentials{AccessToken: fresh, RefreshToken: "new-r"}
	refreshed := &TokenResponse{AccessToken: generateTestJWTWithExpiry(t, time.Now().Add(2*time.Hour)), RefreshToken: "rotated-r"}

	for name, tc := range map[string]struct {
		change       func(t *testing.T, dir string)
		wantToken    string
		wantErr      error
		wantStored   string
		beforeRedeem bool // the change lands before the refresh starts, so nothing is redeemed
	}{
		"logout before the refresh":    {change: logOut, wantErr: ErrNoCredentials, beforeRedeem: true},
		"logout during the refresh":    {change: logOut, wantErr: ErrNoCredentials},
		"new login before the refresh": {change: func(t *testing.T, dir string) { signIn(t, dir, replacement) }, wantToken: fresh, wantStored: "new-r", beforeRedeem: true},
		"new login during the refresh": {change: func(t *testing.T, dir string) { signIn(t, dir, replacement) }, wantToken: fresh, wantStored: "new-r"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(config.EnvAccessToken, "")
			dir := t.TempDir()
			signIn(t, dir, expiring)
			client := &loginClient{fakeBrowserClient: fakeBrowserClient{response: refreshed}}
			longRunning := portProcess(t, dir, client)
			if _, err := longRunning.tokenStorage.LoadCredentials(); err != nil { // now in its memory
				t.Fatal(err)
			}
			if tc.beforeRedeem {
				tc.change(t, dir)
			} else {
				client.onRefresh = func() { tc.change(t, dir) }
			}

			got, err := longRunning.GetAccessToken(t.Context())
			if !errors.Is(err, tc.wantErr) || got != tc.wantToken {
				t.Fatalf("err = %v, want %v; got the wanted token = %v", err, tc.wantErr, got == tc.wantToken)
			}
			if stored := storedLogin(t, dir); stored.RefreshToken != tc.wantStored {
				t.Fatalf("stored refresh token = %q, want %q", stored.RefreshToken, tc.wantStored)
			}
			if tc.beforeRedeem && len(client.redeemed) != 0 {
				t.Fatalf("redeemed %v after the login changed", client.redeemed)
			}
		})
	}
}

func logOut(t *testing.T, dir string) {
	t.Helper()
	if signedIn, err := portProcess(t, dir, &fakeBrowserClient{}).Logout(t.Context()); !signedIn || err != nil {
		t.Fatalf("logout: signedIn = %v, err = %v", signedIn, err)
	}
}

// Logging out ends the stored login even when the environment carries a token of its own.
func TestLogoutRevokesTheStoredLoginBesideAnEnvironmentToken(t *testing.T) {
	dir := t.TempDir()
	signIn(t, dir, &Credentials{AccessToken: "a", RefreshToken: "stored-r"})
	t.Setenv(config.EnvAccessToken, generateTestJWTWithExpiry(t, time.Now().Add(time.Hour)))
	client := &fakeBrowserClient{}

	signedIn, err := portProcess(t, dir, client).Logout(t.Context())
	if !signedIn || err != nil || storedLogin(t, dir).RefreshToken != "" {
		t.Fatalf("signedIn = %v, err = %v", signedIn, err)
	}
	if len(client.calls) != 1 || client.calls[0] != "RevokeToken stored-r "+defaultCLIClientID {
		t.Fatalf("calls %v", client.calls)
	}
}

// A login given entirely by the environment is refreshed in memory; nothing reaches the disk.
func TestEnvironmentLoginIsRefreshedInMemoryOnly(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(config.EnvAccessToken, generateTestJWTWithExpiry(t, time.Now().Add(-time.Minute)))
	t.Setenv(config.EnvRefreshToken, "env-r")
	fresh := generateTestJWTWithExpiry(t, time.Now().Add(time.Hour))
	client := &loginClient{fakeBrowserClient: fakeBrowserClient{response: &TokenResponse{AccessToken: fresh}}}
	service := portProcess(t, dir, client)

	for range 2 {
		if got, err := service.GetAccessToken(t.Context()); err != nil || got != fresh {
			t.Fatalf("err = %v, got the refreshed token = %v", err, got == fresh)
		}
	}
	if len(client.redeemed) != 1 || client.redeemed[0] != "env-r" {
		t.Fatalf("redeemed %v, want env-r once", client.redeemed)
	}
	if stored := storedLogin(t, dir); stored.AccessToken != "" || stored.RefreshToken != "" {
		t.Fatal("the environment's login was written to disk")
	}
}

// A long-running process renews an environment login more than once; each renewal redeems the refresh token
// the last one returned, never the spent one still in the environment.
func TestEnvironmentLoginIsRenewedWithItsRotatedToken(t *testing.T) {
	t.Setenv(config.EnvAccessToken, generateTestJWTWithExpiry(t, time.Now().Add(-time.Minute)))
	t.Setenv(config.EnvRefreshToken, "env-r")
	expiring := generateTestJWTWithExpiry(t, time.Now().Add(time.Minute))
	client := &loginClient{fakeBrowserClient: fakeBrowserClient{response: &TokenResponse{AccessToken: expiring, RefreshToken: "rotated-r"}}}
	service := portProcess(t, t.TempDir(), client)

	for range 2 {
		if _, err := service.GetAccessToken(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if len(client.redeemed) != 2 || client.redeemed[0] != "env-r" || client.redeemed[1] != "rotated-r" {
		t.Fatalf("redeemed %v, want env-r then rotated-r", client.redeemed)
	}
}
