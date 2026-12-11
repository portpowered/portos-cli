package commands

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/logging"
	"github.com/portpowered/portos-cli/internal/output"
)

const (
	// anyOwner selects every customer owner on GET /principals. The CLI's generated models carry
	// no enum for the principal alias, so the value is the documented query parameter.
	anyOwner          = "~any"
	principalPageSize = 100
	// principalIDPrefix starts every customer principal id: port1/principals/<key>.
	principalIDPrefix = "port1/principals/"
)

// PrincipalsCommand reads every customer's principals for an operator.
type PrincipalsCommand struct {
	apiClient      apiclient.Client
	configProvider *config.ManagerProvider
	formatter      output.Formatter
	logger         *logging.LoggerRef
}

// NewPrincipalsCommand creates the principals command.
func NewPrincipalsCommand(apiClient apiclient.Client, configProvider *config.ManagerProvider, formatter output.Formatter, logger *logging.LoggerRef) *PrincipalsCommand {
	return &PrincipalsCommand{apiClient: apiClient, configProvider: configProvider, formatter: formatter, logger: logger}
}

// ListPrincipalsParams are the flags of "principals list".
type ListPrincipalsParams struct {
	Environment string
}

// PrincipalsSummary counts the listed principals. An account is a principal that owns itself (a
// person who signed in, or an anonymous guest); other principals (displays, devices) are owned by
// an account. AnonymousAccounts counts the guests, which the anonymous retention job erases once
// their session can no longer be refreshed.
type PrincipalsSummary struct {
	Total             int      `json:"total"`
	Accounts          int      `json:"accounts"`
	AnonymousAccounts int      `json:"anonymousAccounts"`
	AccountsWithEmail int      `json:"accountsWithEmail"`
	OwnedByAnother    int      `json:"ownedByAnother"`
	Emails            []string `json:"emails"`
}

// PrincipalsListResult is the printed outcome of "principals list".
type PrincipalsListResult struct {
	Environment string            `json:"environment"`
	Summary     PrincipalsSummary `json:"summary"`
	Principals  []api.Principal   `json:"principals"`
}

// List pages through every customer principal of the environment and prints them with a summary.
func (c *PrincipalsCommand) List(ctx context.Context, p ListPrincipalsParams) error {
	if strings.TrimSpace(p.Environment) == "" {
		return fmt.Errorf("--environment is required")
	}
	mgr, err := c.configProvider.GetManager()
	if err != nil {
		return err
	}
	env, err := mgr.LoadEnvironment(p.Environment)
	if err != nil {
		return err
	}
	all, err := listAllPrincipals(ctx, c.apiClient.PrincipalsFor(env.APIURL))
	if err != nil {
		return err
	}
	result := PrincipalsListResult{Environment: p.Environment, Summary: summarizePrincipals(all), Principals: all}
	if c.formatter.IsJSON() {
		return c.formatter.Print(result)
	}
	return c.formatter.Print(humanPrincipals(result))
}

// DeletePrincipalParams are the flags of "principals delete".
type DeletePrincipalParams struct {
	Environment string
	ID          string
}

// PrincipalDeleteResult is the printed outcome of "principals delete".
type PrincipalDeleteResult struct {
	Environment string        `json:"environment"`
	Erased      api.Principal `json:"erased"`
}

// Delete erases a customer principal with every principal it owns and everything they own. It
// reads the principal first (owner=~any, so the operator needs principal-read as well as
// principal-delete) for its current version, and refuses an id that names no customer principal:
// one already erased, or a system-owned one.
func (c *PrincipalsCommand) Delete(ctx context.Context, p DeletePrincipalParams) error {
	if strings.TrimSpace(p.Environment) == "" {
		return fmt.Errorf("--environment is required")
	}
	key, isPrincipal := strings.CutPrefix(p.ID, principalIDPrefix)
	if !isPrincipal || key == "" || strings.Contains(key, "/") {
		return fmt.Errorf("--id must be a principal id, %s<key>", principalIDPrefix)
	}
	mgr, err := c.configProvider.GetManager()
	if err != nil {
		return err
	}
	env, err := mgr.LoadEnvironment(p.Environment)
	if err != nil {
		return err
	}
	principals := c.apiClient.PrincipalsFor(env.APIURL)
	owner := anyOwner
	page, err := principals.List(ctx, &api.ListPrincipalsParams{Owner: &owner, Id: &p.ID})
	if err != nil {
		return fmt.Errorf("failed to read principal %s: %w", p.ID, err)
	}
	if len(page.Results) != 1 || page.Results[0].Id != p.ID {
		return fmt.Errorf("%s has no customer principal %s: it was already erased, or it is system-owned", p.Environment, p.ID)
	}
	target := page.Results[0]
	if err := principals.Delete(ctx, target.Id, target.Etag); err != nil {
		return fmt.Errorf("failed to erase principal %s: %w", p.ID, err)
	}
	result := PrincipalDeleteResult{Environment: p.Environment, Erased: target}
	if c.formatter.IsJSON() {
		return c.formatter.Print(result)
	}
	return c.formatter.Print(fmt.Sprintf("Erased %s and everything it owned from %s.\n", target.Id, p.Environment))
}

// listAllPrincipals follows nextToken until the last page.
func listAllPrincipals(ctx context.Context, principals apiclient.PrincipalsClient) ([]api.Principal, error) {
	owner, maxResults := anyOwner, principalPageSize
	params := &api.ListPrincipalsParams{Owner: &owner, MaxResults: &maxResults}
	all := []api.Principal{}
	for {
		page, err := principals.List(ctx, params)
		if err != nil {
			return nil, fmt.Errorf("failed to list principals: %w", err)
		}
		all = append(all, page.Results...)
		if page.PaginationContext == nil || page.PaginationContext.NextToken == nil || *page.PaginationContext.NextToken == "" {
			return all, nil
		}
		params.NextToken = page.PaginationContext.NextToken
	}
}

func summarizePrincipals(all []api.Principal) PrincipalsSummary {
	summary := PrincipalsSummary{Total: len(all), Emails: []string{}}
	for _, p := range all {
		if !ownsItself(p) {
			summary.OwnedByAnother++
			continue
		}
		summary.Accounts++
		if p.Anonymous != nil && *p.Anonymous {
			summary.AnonymousAccounts++
		}
		emails := principalEmails(p)
		if len(emails) > 0 {
			summary.AccountsWithEmail++
		}
		for _, email := range emails {
			if !slices.Contains(summary.Emails, email) {
				summary.Emails = append(summary.Emails, email)
			}
		}
	}
	slices.Sort(summary.Emails)
	return summary
}

// ownsItself reports whether p is an account: a principal that is its own owner.
func ownsItself(p api.Principal) bool { return p.OwnerId != nil && *p.OwnerId == p.Id }

// principalEmails returns the Google and Apple emails a principal carries, lower-cased.
func principalEmails(p api.Principal) []string {
	var emails []string
	for _, email := range []*string{p.GoogleEmail, p.AppleEmail} {
		if email != nil && strings.TrimSpace(*email) != "" {
			emails = append(emails, strings.ToLower(strings.TrimSpace(*email)))
		}
	}
	return emails
}

func humanPrincipals(result PrincipalsListResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Principals in %s:\n", result.Environment)
	fmt.Fprintf(&b, "  %-56s  %-8s  %-24s  %s\n", "ID", "OWNER", "CREATED", "EMAILS")
	for _, p := range result.Principals {
		owner := "self"
		if !ownsItself(p) {
			owner = "other"
		}
		created := "-"
		if p.CreatedAt != nil {
			created = p.CreatedAt.UTC().Format(time.RFC3339)
		}
		fmt.Fprintf(&b, "  %-56s  %-8s  %-24s  %s\n", p.Id, owner, created, strings.Join(principalEmails(p), ", "))
	}
	s := result.Summary
	fmt.Fprintf(&b, "\n%d principals: %d accounts (%d anonymous, %d with an email, %d distinct emails), %d owned by another principal\n",
		s.Total, s.Accounts, s.AnonymousAccounts, s.AccountsWithEmail, len(s.Emails), s.OwnedByAnother)
	return b.String()
}
