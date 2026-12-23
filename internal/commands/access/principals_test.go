package access

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/commandtest"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/logging"
	"github.com/portpowered/portos-cli/internal/output"
)

// fakePrincipals serves pages keyed by the nextToken they were asked for ("" is the first page).
type fakePrincipals struct {
	pages     map[string]api.EnumeratePrincipalsResponse
	err       error
	params    []api.ListPrincipalsParams
	deleted   []string
	deleteErr error
}

func (f *fakePrincipals) Delete(_ context.Context, id, etag string) error {
	f.deleted = append(f.deleted, id+"@"+etag)
	return f.deleteErr
}

func (f *fakePrincipals) List(_ context.Context, params *api.ListPrincipalsParams) (*api.EnumeratePrincipalsResponse, error) {
	f.params = append(f.params, *params)
	if f.err != nil {
		return nil, f.err
	}
	token := ""
	if params.NextToken != nil {
		token = *params.NextToken
	}
	page := f.pages[token]
	return &page, nil
}

type principalsClient struct {
	apiclient.Client
	principals *fakePrincipals
	baseURL    string
}

func (c *principalsClient) PrincipalsFor(baseURL string) apiclient.PrincipalsClient {
	c.baseURL = baseURL
	return c.principals
}

func newPrincipalsHarness(t *testing.T, principals *fakePrincipals, formatter func(output.Writer, *logging.LoggerRef) output.Formatter) (*PrincipalsCommand, *principalsClient, *commandtest.Writer) {
	t.Helper()
	dir := t.TempDir()
	cfg := "environments:\n  pilot:\n    apiUrl: https://pilot.example.com/\n"
	if err := os.WriteFile(filepath.Join(dir, config.ConfigFileName), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	w := commandtest.NewWriter()
	logger := logging.NewLoggerRef()
	client := &principalsClient{principals: principals}
	return NewPrincipalsCommand(client, config.NewManagerProvider(commandtest.DirResolver(dir)), formatter(w, logger), logger), client, w
}

func jsonFormatter(w output.Writer, l *logging.LoggerRef) output.Formatter {
	return output.NewJSONFormatter(w, l)
}

func principal(id, owner, google, apple string) api.Principal {
	p := api.Principal{Id: id, OwnerId: &owner}
	if google != "" {
		p.GoogleEmail = &google
	}
	if apple != "" {
		p.AppleEmail = &apple
	}
	return p
}

// guest is a self-owned anonymous principal with no email.
func guest(id string) api.Principal {
	p, anonymous := principal(id, id, "", ""), true
	p.Anonymous = &anonymous
	return p
}

func TestPrincipalsListPagesEveryOwnerAndSummarizes(t *testing.T) {
	next := "port1/principals/b"
	fake := &fakePrincipals{pages: map[string]api.EnumeratePrincipalsResponse{
		"": {Results: []api.Principal{
			principal("port1/principals/a", "port1/principals/a", "Alice@Example.com", ""),
			guest("port1/principals/b"),
		}, PaginationContext: &api.PaginationContext{NextToken: &next}},
		next: {Results: []api.Principal{
			principal("port1/principals/c", "port1/principals/c", "alice@example.com", "carol@privaterelay.appleid.com"),
			principal("port1/principals/display", "port1/principals/a", "", ""),
		}},
	}}
	cmd, client, w := newPrincipalsHarness(t, fake, jsonFormatter)

	if err := cmd.List(context.Background(), ListPrincipalsParams{Environment: "pilot"}); err != nil {
		t.Fatal(err)
	}

	if client.baseURL != "https://pilot.example.com" {
		t.Fatalf("expected the pilot environment URL, got %q", client.baseURL)
	}
	if len(fake.params) != 2 {
		t.Fatalf("expected two pages, got %d", len(fake.params))
	}
	for _, p := range fake.params {
		if p.Owner == nil || *p.Owner != "~any" || p.MaxResults == nil || *p.MaxResults != principalPageSize {
			t.Fatalf("expected owner=~any with the full page size, got %+v", p)
		}
	}
	var result PrincipalsListResult
	if err := json.Unmarshal([]byte(w.Out.String()), &result); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, w.Out.String())
	}
	want := PrincipalsSummary{Total: 4, Accounts: 3, AnonymousAccounts: 1, AccountsWithEmail: 2, OwnedByAnother: 1,
		Emails: []string{"alice@example.com", "carol@privaterelay.appleid.com"}}
	if strings.Join(result.Summary.Emails, ",") != strings.Join(want.Emails, ",") ||
		result.Summary.Total != want.Total || result.Summary.Accounts != want.Accounts || result.Summary.AnonymousAccounts != want.AnonymousAccounts ||
		result.Summary.AccountsWithEmail != want.AccountsWithEmail || result.Summary.OwnedByAnother != want.OwnedByAnother {
		t.Fatalf("summary = %+v, want %+v", result.Summary, want)
	}
	if len(result.Principals) != 4 || result.Environment != "pilot" {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestPrincipalsListRequiresKnownEnvironmentBeforeAnyHTTP(t *testing.T) {
	for name, env := range map[string]string{"missing": "", "unknown": "staging"} {
		t.Run(name, func(t *testing.T) {
			fake := &fakePrincipals{}
			cmd, _, _ := newPrincipalsHarness(t, fake, jsonFormatter)
			if err := cmd.List(context.Background(), ListPrincipalsParams{Environment: env}); err == nil {
				t.Fatal("expected an error")
			}
			if len(fake.params) != 0 {
				t.Fatalf("no request may be sent, got %d", len(fake.params))
			}
		})
	}
}

func TestPrincipalsListReportsAForbiddenCaller(t *testing.T) {
	fake := &fakePrincipals{err: errors.New("403 FORBIDDEN")}
	cmd, _, _ := newPrincipalsHarness(t, fake, jsonFormatter)

	err := cmd.List(context.Background(), ListPrincipalsParams{Environment: "pilot"})

	if err == nil || !strings.Contains(err.Error(), "failed to list principals") || !strings.Contains(err.Error(), "403") {
		t.Fatalf("expected the list failure, got %v", err)
	}
}

func TestPrincipalsListHumanOutput(t *testing.T) {
	created := time.Date(2026, 11, 2, 18, 4, 11, 0, time.UTC)
	p := principal("port1/principals/a", "port1/principals/a", "alice@example.com", "")
	p.CreatedAt = &created
	fake := &fakePrincipals{pages: map[string]api.EnumeratePrincipalsResponse{"": {Results: []api.Principal{
		p, principal("port1/principals/display", "port1/principals/a", "", ""),
	}}}}
	cmd, _, w := newPrincipalsHarness(t, fake, func(w output.Writer, l *logging.LoggerRef) output.Formatter {
		return output.NewHumanFormatter(w, l)
	})

	if err := cmd.List(context.Background(), ListPrincipalsParams{Environment: "pilot"}); err != nil {
		t.Fatal(err)
	}

	out := w.Out.String()
	for _, want := range []string{"2026-11-02T18:04:11Z", "alice@example.com", "other", "2 principals: 1 accounts (0 anonymous, 1 with an email, 1 distinct emails), 1 owned by another principal"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestPrincipalsDeleteErasesTheReadVersion(t *testing.T) {
	target := principal("port1/principals/a", "port1/principals/a", "alice@example.com", "")
	target.Etag = `"v3"`
	fake := &fakePrincipals{pages: map[string]api.EnumeratePrincipalsResponse{"": {Results: []api.Principal{target}}}}
	cmd, client, w := newPrincipalsHarness(t, fake, jsonFormatter)

	if err := cmd.Delete(context.Background(), DeletePrincipalParams{Environment: "pilot", ID: "port1/principals/a"}); err != nil {
		t.Fatal(err)
	}

	if client.baseURL != "https://pilot.example.com" || len(fake.params) != 1 || *fake.params[0].Owner != "~any" || *fake.params[0].Id != "port1/principals/a" {
		t.Fatalf("expected one owner=~any read of the target on pilot, got %q %+v", client.baseURL, fake.params)
	}
	if strings.Join(fake.deleted, ",") != `port1/principals/a@"v3"` {
		t.Fatalf("expected the read version erased, got %v", fake.deleted)
	}
	var result PrincipalDeleteResult
	if err := json.Unmarshal([]byte(w.Out.String()), &result); err != nil || result.Erased.Id != "port1/principals/a" || result.Environment != "pilot" {
		t.Fatalf("unexpected output %q (%v)", w.Out.String(), err)
	}
}

func TestPrincipalsDeleteRefusesBeforeAnyDelete(t *testing.T) {
	for name, params := range map[string]DeletePrincipalParams{
		"missing environment":   {ID: "port1/principals/a"},
		"not a principal id":    {Environment: "pilot", ID: "port1/principals/a/endpoints/b"},
		"no customer principal": {Environment: "pilot", ID: "port1/principals/gone"},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakePrincipals{pages: map[string]api.EnumeratePrincipalsResponse{}}
			cmd, _, _ := newPrincipalsHarness(t, fake, jsonFormatter)

			if err := cmd.Delete(context.Background(), params); err == nil {
				t.Fatal("expected an error")
			}
			if len(fake.deleted) != 0 {
				t.Fatalf("no delete may be sent, got %v", fake.deleted)
			}
		})
	}
}

func TestPrincipalsDeleteReportsARefusedErase(t *testing.T) {
	target := principal("port1/principals/a", "port1/principals/a", "", "")
	fake := &fakePrincipals{pages: map[string]api.EnumeratePrincipalsResponse{"": {Results: []api.Principal{target}}}, deleteErr: errors.New("403 FORBIDDEN")}
	cmd, _, _ := newPrincipalsHarness(t, fake, jsonFormatter)

	err := cmd.Delete(context.Background(), DeletePrincipalParams{Environment: "pilot", ID: "port1/principals/a"})

	if err == nil || !strings.Contains(err.Error(), "failed to erase principal") || !strings.Contains(err.Error(), "403") {
		t.Fatalf("expected the erase failure, got %v", err)
	}
}
