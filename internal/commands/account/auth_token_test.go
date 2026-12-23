package account

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/portpowered/portos-cli/internal/auth"
	"github.com/portpowered/portos-cli/internal/commands/commandtest"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/flags"
	"github.com/portpowered/portos-cli/internal/logging"
	"github.com/portpowered/portos-cli/internal/output"
)

const tokenTestAPIBase = "https://api.example.test"

// fakeRefresher answers every refresh grant with next.
type fakeRefresher struct {
	next  string
	calls int
}

func (f *fakeRefresher) ExchangeCodeForToken(context.Context, auth.CodeExchangeRequest) (*auth.TokenResponse, error) {
	return nil, errors.New("not used")
}

func (f *fakeRefresher) RefreshAccessToken(context.Context, auth.RefreshGrantRequest) (*auth.TokenResponse, error) {
	f.calls++
	return &auth.TokenResponse{AccessToken: f.next, RefreshToken: "rotated", TokenType: "Bearer", ExpiresIn: 3600}, nil
}

func (f *fakeRefresher) RevokeToken(context.Context, string, string) error {
	return errors.New("not used")
}

func jwtExpiringAt(t *testing.T, exp time.Time) string {
	t.Helper()
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": "port1/users/test", "exp": exp.Unix()}).SignedString([]byte("test-key"))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

type tokenFixture struct {
	cmd       *AuthCommand
	out       *commandtest.Writer
	refresher *fakeRefresher
	configDir string
}

// newTokenFixture runs the real auth service over a temp config dir holding creds; only the token
// endpoint is faked.
func newTokenFixture(t *testing.T, creds *config.Credentials, jsonOutput bool) *tokenFixture {
	t.Helper()
	t.Setenv(config.EnvAccessToken, "")
	t.Setenv(config.EnvAPIBaseURL, tokenTestAPIBase)
	dir := t.TempDir()
	provider := config.NewManagerProvider(&flags.GlobalFlags{ConfigDirPath: dir})
	mgr, err := provider.GetManager()
	if err != nil {
		t.Fatal(err)
	}
	if creds != nil {
		if err := mgr.SaveCredentials(creds); err != nil {
			t.Fatal(err)
		}
	}
	logger := logging.NewLoggerRef()
	refresher := &fakeRefresher{next: jwtExpiringAt(t, time.Now().Add(time.Hour))}
	service := auth.NewService(auth.NewTokenStorage(provider), nil, refresher, provider, logger)
	w := commandtest.NewWriter()
	var formatter output.Formatter = output.NewHumanFormatter(w, logger)
	if jsonOutput {
		formatter = output.NewJSONFormatter(w, logger)
	}
	return &tokenFixture{cmd: NewAuthCommand(service, provider, formatter, logger), out: w, refresher: refresher, configDir: dir}
}

func (f *tokenFixture) storedToken(t *testing.T) string {
	t.Helper()
	mgr, err := config.NewManager(f.configDir)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := mgr.LoadCredentials()
	if err != nil {
		t.Fatal(err)
	}
	return creds.AccessToken
}

func TestToken_PrintsStoredToken(t *testing.T) {
	token := jwtExpiringAt(t, time.Now().Add(time.Hour))
	f := newTokenFixture(t, &config.Credentials{AccessToken: token, RefreshToken: "refresh"}, false)

	if err := f.cmd.Token(context.Background(), TokenParams{}); err != nil {
		t.Fatal(err)
	}
	if got := f.out.Out.String(); got != token+"\n" || f.refresher.calls != 0 {
		t.Fatalf("stdout = %q, refreshes = %d; want the stored token and no refresh", got, f.refresher.calls)
	}
}

func TestToken_RefreshesNearExpiryAndPersists(t *testing.T) {
	f := newTokenFixture(t, &config.Credentials{AccessToken: jwtExpiringAt(t, time.Now().Add(30*time.Second)), RefreshToken: "refresh"}, false)

	if err := f.cmd.Token(context.Background(), TokenParams{}); err != nil {
		t.Fatal(err)
	}
	if got := f.out.Out.String(); got != f.refresher.next+"\n" || f.refresher.calls != 1 {
		t.Fatalf("stdout = %q, refreshes = %d; want the refreshed token after one refresh", got, f.refresher.calls)
	}
	if f.storedToken(t) != f.refresher.next {
		t.Fatal("refreshed token was not saved")
	}
}

func TestToken_RefreshFlagForcesRefresh(t *testing.T) {
	f := newTokenFixture(t, &config.Credentials{AccessToken: jwtExpiringAt(t, time.Now().Add(time.Hour)), RefreshToken: "refresh"}, false)

	if err := f.cmd.Token(context.Background(), TokenParams{Refresh: true}); err != nil {
		t.Fatal(err)
	}
	if got := f.out.Out.String(); got != f.refresher.next+"\n" || f.refresher.calls != 1 {
		t.Fatalf("stdout = %q, refreshes = %d; want the refreshed token after one refresh", got, f.refresher.calls)
	}
}

func TestToken_EnvironmentTokenWins(t *testing.T) {
	f := newTokenFixture(t, &config.Credentials{AccessToken: jwtExpiringAt(t, time.Now().Add(30*time.Second)), RefreshToken: "refresh"}, false)
	t.Setenv(config.EnvAccessToken, "env-token")

	if err := f.cmd.Token(context.Background(), TokenParams{}); err != nil {
		t.Fatal(err)
	}
	if got := f.out.Out.String(); got != "env-token\n" || f.refresher.calls != 0 {
		t.Fatalf("stdout = %q, refreshes = %d; want the environment token and no refresh", got, f.refresher.calls)
	}
}

func TestToken_NotSignedIn(t *testing.T) {
	f := newTokenFixture(t, nil, false)

	err := f.cmd.Token(context.Background(), TokenParams{})
	if !errors.Is(err, auth.ErrNoCredentials) || !strings.Contains(err.Error(), "port auth login") {
		t.Fatalf("err = %v; want ErrNoCredentials telling the user to run port auth login", err)
	}
	if f.out.Out.Len() != 0 {
		t.Fatalf("stdout = %q; want nothing", f.out.Out.String())
	}
}

func TestToken_JSONShape(t *testing.T) {
	exp := time.Now().Add(time.Hour).Truncate(time.Second)
	token := jwtExpiringAt(t, exp)
	f := newTokenFixture(t, &config.Credentials{AccessToken: token, RefreshToken: "refresh", TokenType: "Bearer"}, true)

	if err := f.cmd.Token(context.Background(), TokenParams{}); err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(f.out.Out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(got))
	for k := range got {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if strings.Join(keys, ",") != "access_token,api_base_url,expires_at,token_type" {
		t.Fatalf("keys = %v", keys)
	}
	if got["access_token"] != token || got["token_type"] != "Bearer" || got["api_base_url"] != tokenTestAPIBase {
		t.Fatalf("token_type = %q, api_base_url = %q, token matches = %v", got["token_type"], got["api_base_url"], got["access_token"] == token)
	}
	if got["expires_at"] != exp.UTC().Format(time.RFC3339) {
		t.Fatalf("expires_at = %q; want %q", got["expires_at"], exp.UTC().Format(time.RFC3339))
	}
}
