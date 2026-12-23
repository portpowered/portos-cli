package apiresource

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/output"
)

func KeyOrNew(key string) string {
	if key != "" {
		return key
	}
	return uuid.NewString()
}

// PageParams select one page of a list and the owner whose resources to list.
type PageParams struct {
	Owner      string
	MaxResults int
	NextToken  string
}

func (p PageParams) Values() url.Values {
	values := url.Values{}
	SetValue(values, "owner", p.Owner)
	SetValue(values, "nextToken", p.NextToken)
	if p.MaxResults > 0 {
		values.Set("maxResults", strconv.Itoa(p.MaxResults))
	}
	return values
}

func (p PageParams) Validate() error {
	if p.MaxResults < 0 {
		return exitcode.NewInvalidArgument(errors.New("--max-results must be a positive integer"))
	}
	return nil
}

func SetValue(values url.Values, key, value string) {
	if value != "" {
		values.Set(key, value)
	}
}

// ListError explains a failed list, naming the page token when it is the likely cause.
func ListError(what string, page PageParams, err error) error {
	var apiErr *apiclient.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest && page.NextToken != "" {
		return fmt.Errorf("pagination token is invalid or expired; start a new request without --next-token: %w", err)
	}
	return fmt.Errorf("failed to list %s: %w", what, err)
}

// PrintPage prints one page: {"<key>": [...], "next_token": "..."} as JSON, or one line per item.
func PrintPage[T any](formatter output.Formatter, key, what string, items []T, next *api.PaginationContext, line func(T) string) error {
	if items == nil {
		items = []T{}
	}
	token := ""
	if next != nil && next.NextToken != nil {
		token = *next.NextToken
	}
	if formatter.IsJSON() {
		document := map[string]any{key: items}
		if token != "" {
			document["next_token"] = token
		}
		return formatter.Print(document)
	}
	var sb strings.Builder
	if len(items) == 0 {
		fmt.Fprintf(&sb, "No %s found.\n", what)
	}
	for _, item := range items {
		sb.WriteString(line(item) + "\n")
	}
	if token != "" {
		fmt.Fprintf(&sb, "\nMore %s: --next-token %s\n", what, token)
	}
	return formatter.Print(sb.String())
}

// PrintDocument prints document as JSON, or text for a person.
func PrintDocument(formatter output.Formatter, document any, text string) error {
	if formatter.IsJSON() {
		return formatter.Print(document)
	}
	return formatter.Print(text)
}

// Deletion is one Confirmed delete of one resource.
type Deletion struct {
	// What names the resource kind in messages, such as "simulated device".
	What string
	ID   string
	Path string
	// Etag is the version to delete; empty calls ReadEtag.
	Etag     string
	ReadEtag func(ctx context.Context) (string, error)
	// Yes confirms the Deletion; without it nothing is sent.
	Yes            bool
	IdempotencyKey string
}

// DeleteParams contains the parameters every delete command takes.
type DeleteParams struct {
	ID   string
	Etag string
	// Yes confirms the Deletion; without it nothing is sent.
	Yes            bool
	IdempotencyKey string
}

// DeleteResult is the JSON document a delete command prints.
type DeleteResult struct {
	DeletedID string `json:"deletedId"`
}

// Confirmed refuses a destructive command that was not Confirmed, before anything is read or sent.
func Confirmed(yes bool, what, id string) error {
	if yes {
		return nil
	}
	return apiclient.NewSetupError(fmt.Sprintf("deleting %s %s cannot be undone; re-run with --yes to confirm", what, id))
}

func DeleteResource(ctx context.Context, client apiclient.Client, formatter output.Formatter, d Deletion) error {
	if err := Confirmed(d.Yes, d.What, d.ID); err != nil {
		return err
	}
	etag := d.Etag
	if etag == "" {
		var err error
		if etag, err = d.ReadEtag(ctx); err != nil {
			return fmt.Errorf("failed to read %s %s: %w", d.What, d.ID, err)
		}
	}
	options := apiclient.WriteOptions{Etag: etag, IdempotencyKey: KeyOrNew(d.IdempotencyKey)}
	if err := client.Resources().Delete(ctx, d.Path, options); err != nil {
		return fmt.Errorf("failed to delete %s %s: %w", d.What, d.ID, err)
	}
	return PrintDocument(formatter, DeleteResult{DeletedID: d.ID}, fmt.Sprintf("Deleted %s %s.\n", d.What, d.ID))
}

// etagAt reads the etag of the resource at path.
func EtagAt(client apiclient.Client, path string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		var resource struct {
			Etag string `json:"etag"`
		}
		if err := client.Resources().Read(ctx, path, nil, &resource); err != nil {
			return "", err
		}
		if resource.Etag == "" {
			return "", errors.New("the response has no etag")
		}
		return resource.Etag, nil
	}
}

// FullIDs writes out the short references among ids.
func FullIDs(ctx context.Context, client apiclient.Client, ids ...string) ([]string, error) {
	full := make([]string, len(ids))
	for i, id := range ids {
		if strings.TrimSpace(id) == "" {
			return nil, exitcode.NewInvalidArgument(errors.New("an ID is empty"))
		}
		expanded, err := client.Resources().FullID(ctx, id)
		if err != nil {
			return nil, err
		}
		full[i] = expanded
	}
	return full, nil
}

func FullID(ctx context.Context, client apiclient.Client, id string) (string, error) {
	full, err := FullIDs(ctx, client, id)
	if err != nil {
		return "", err
	}
	return full[0], nil
}

// OwnedPath returns the path of a resource addressed by its full ID,
// port1/<owner type>/<owner id>/<kind>/<key>.
func OwnedPath(id, kind string) (string, error) {
	parts := strings.Split(id, "/")
	if len(parts) != 5 || parts[3] != kind {
		return "", exitcode.NewInvalidArgument(fmt.Errorf("%q is not a full ID of the kind %s, as the list command prints it", id, kind))
	}
	for _, part := range parts {
		if part == "" {
			return "", exitcode.NewInvalidArgument(fmt.Errorf("%q has an empty segment", id))
		}
	}
	return apiclient.IDPath(id), nil
}

func PlainName(name string) (api.TypeValue, error) {
	if strings.TrimSpace(name) == "" {
		return api.TypeValue{}, exitcode.NewInvalidArgument(errors.New("the name is empty"))
	}
	return api.TypeValue{Type: "PLAIN", Value: name}, nil
}

func ValueOr[T any](value *T, fallback T) T {
	if value == nil {
		return fallback
	}
	return *value
}

// Optional returns nil for an unset value, so it is left out of the request.
func Optional(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// commaList splits a comma-separated flag value, dropping blanks; nil when nothing is left.
func commaList(value string) []string {
	var items []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}
