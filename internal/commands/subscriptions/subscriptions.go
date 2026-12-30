// Package subscriptions manages saved queries for an endpoint.
package subscriptions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/portpowered/portos-cli/internal/api"
	client "github.com/portpowered/portos-cli/internal/api_client"
	resource "github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/commands/events"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/output"
)

const collection = "/subscriptions"

type Command struct {
	client  client.Client
	output  output.Formatter
	profile *config.ManagerProvider
}

func NewCommand(c client.Client, out output.Formatter, profile *config.ManagerProvider) *Command {
	return &Command{client: c, output: out, profile: profile}
}

func (c *Command) watch() events.Watch {
	return events.Watch{Client: c.client, What: "subscription", FileFlag: "--query-file"}
}

func (c *Command) List(ctx context.Context, page resource.PageParams) error {
	if err := page.Validate(); err != nil {
		return err
	}
	if page.MaxResults > 100 {
		return exitcode.NewInvalidArgument(errors.New("--max-results must be at most 100"))
	}
	var response api.EnumerateSubscriptionsResponse
	if err := c.client.Resources().Read(ctx, collection, page.Values(), &response); err != nil {
		return resource.ListError("subscriptions", page, err)
	}
	return resource.PrintPage(c.output, "subscriptions", "subscriptions", response.Results, response.PaginationContext, func(s api.Subscription) string {
		text := s.Id
		if name := resource.ValueOr(s.Name, api.TypeValue{}).Value; name != "" {
			text += "  " + name
		}
		if source := events.TermIn(&s.Query, "endpoint.id"); source != "" {
			text += "\n  device: " + source
		}
		return text + "\n  target: " + resource.ValueOr(s.Target.Id, "")
	})
}

func (c *Command) owned(ctx context.Context, ref, kind string) (string, string, error) {
	id, err := resource.FullID(ctx, c.client, ref)
	if err != nil {
		return "", "", err
	}
	for _, segment := range strings.Split(id, "/") {
		if segment == "." || segment == ".." {
			return "", "", exitcode.NewInvalidArgument(errors.New("invalid resource ID"))
		}
	}
	path, err := resource.OwnedPath(id, kind)
	return id, path, err
}

func (c *Command) print(s api.Subscription) error {
	query, err := json.Marshal(s.Query)
	if err != nil {
		return err
	}
	return resource.PrintDocument(c.output, s, fmt.Sprintf("%s\n  target: %s\n  query: %s\n  etag: %s\n", s.Id, resource.ValueOr(s.Target.Id, ""), query, s.Etag))
}

func (c *Command) Show(ctx context.Context, ref string) error {
	_, path, err := c.owned(ctx, ref, "subscriptions")
	if err != nil {
		return err
	}
	var sub api.Subscription
	if err := c.client.Resources().Read(ctx, path, nil, &sub); err != nil {
		return err
	}
	return c.print(sub)
}

func (c *Command) Delete(ctx context.Context, p resource.DeleteParams) error {
	if err := resource.Confirmed(p.Yes, "subscription", p.ID); err != nil {
		return err
	}
	id, path, err := c.owned(ctx, p.ID, "subscriptions")
	if err != nil {
		return err
	}
	return resource.DeleteResource(ctx, c.client, c.output, resource.Deletion{What: "subscription", ID: id, Path: path, Yes: p.Yes, Etag: p.Etag, ReadEtag: resource.EtagAt(c.client, path), IdempotencyKey: p.IdempotencyKey})
}

type SaveParams struct {
	ID, Source, Target, Event, QueryFile, Name, Etag, IdempotencyKey string
	// Notices receives a hint when the saved watch cannot fire yet; nil prints none.
	Notices io.Writer
}

func (c *Command) query(ctx context.Context, p SaveParams) (*api.Query, error) {
	if p.QueryFile != "" {
		if p.Source != "" || p.Event != "" {
			return nil, exitcode.NewInvalidArgument(errors.New("use --query-file alone or an endpoint ID with --event"))
		}
		file, err := os.Open(p.QueryFile)
		if err != nil {
			return nil, err
		}
		defer func() { _ = file.Close() }()
		const maxQuery = 1 << 20
		raw, err := io.ReadAll(io.LimitReader(file, maxQuery+1))
		if err != nil {
			return nil, err
		}
		if len(raw) > maxQuery {
			return nil, exitcode.NewInvalidArgument(errors.New("query exceeds 1 MiB"))
		}
		return resource.DecodeQuery(string(raw))
	}
	if p.Source == "" || p.Event == "" {
		return nil, exitcode.NewInvalidArgument(fmt.Errorf("specify an endpoint ID with --event or use --query-file. Events: %s", events.Names()))
	}
	event, err := c.watch().Named(p.Event)
	if err != nil {
		return nil, err
	}
	source, _, err := c.owned(ctx, p.Source, "endpoints")
	if err != nil {
		return nil, err
	}
	return event.QueryFor(source), nil
}

func (c *Command) Save(ctx context.Context, p SaveParams) error {
	query, err := c.query(ctx, p)
	if err != nil {
		return err
	}
	listener, _, err := c.profile.ListenerProfile()
	if err != nil {
		return err
	}
	if p.Target == "" {
		p.Target = listener
	}
	if p.Target == "" {
		return client.NewSetupError("this login is not paired for events, so there is no listener to send them to. Pair one, then create the subscription with the same --config-dir:\n  " + c.profile.PairCommand() + "\nOr use --target with a registered listener endpoint ID")
	}
	target, _, err := c.owned(ctx, p.Target, "endpoints")
	if err != nil {
		return err
	}
	if listener != "" && target != listener {
		return exitcode.NewInvalidArgument(errors.New("--target must match this profile's paired listener"))
	}
	kind := api.ENDPOINT
	sub := api.SubscriptionInput{Query: *query, Target: api.MessageTarget{Id: &target, Type: &kind}}
	if p.Name != "" {
		name, err := resource.PlainName(p.Name)
		if err != nil {
			return err
		}
		sub.Name = &name
	}
	if (p.ID == "") != (strings.TrimSpace(p.Etag) == "") {
		return exitcode.NewInvalidArgument(errors.New("replacement requires both a subscription ID and --etag"))
	}
	if p.ID != "" {
		id, _, err := c.owned(ctx, p.ID, "subscriptions")
		if err != nil {
			return err
		}
		sub.Id = &id
	}
	if p.QueryFile == "" {
		if event, known := events.Matching(query); known {
			if err := c.watch().RefuseUnoffered(ctx, events.TermIn(query, "endpoint.id"), event); err != nil {
				return err
			}
		}
	}
	opts := client.WriteOptions{Etag: p.Etag, IdempotencyKey: resource.KeyOrNew(p.IdempotencyKey)}
	var saved api.Subscription
	if err := c.client.Resources().Write(ctx, collection, api.UpsertSubscriptionRequest{Subscription: sub}, opts, &saved); err != nil {
		return err
	}
	if err := c.print(saved); err != nil {
		return err
	}
	if !c.output.IsQuiet() {
		c.watch().WarnIfSilent(ctx, query, p.Notices)
	}
	return nil
}
