package subscriptions

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/portpowered/portos-cli/internal/api"
	client "github.com/portpowered/portos-cli/internal/api_client"
	resource "github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/commands/commandtest"
	"github.com/portpowered/portos-cli/internal/commands/events"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/flags"
)

const (
	owner        = "port1/principals/test"
	source       = owner + "/endpoints/01900000-0000-7000-8000-000000000001"
	listener     = owner + "/endpoints/01900000-0000-7000-8000-000000000002"
	subscription = owner + "/subscriptions/01900000-0000-7000-8000-000000000003"
)

type resources struct {
	client.Client
	client.ResourcesClient
	endpoints *lookup
	calls     int
	input     api.SubscriptionInput
	opts      client.WriteOptions
	failure   error
}

func (r *resources) Endpoints() client.EndpointsClient                   { return r.endpoints }
func (r *resources) Resources() client.ResourcesClient                   { return r }
func (r *resources) FullID(_ context.Context, id string) (string, error) { return id, nil }
func (r *resources) Write(_ context.Context, path string, body any, opts client.WriteOptions, out any) error {
	r.calls++
	if path != collection {
		return errors.New("unexpected resource")
	}
	r.input = body.(api.UpsertSubscriptionRequest).Subscription
	r.opts = opts
	return r.failure
}
func (r *resources) Read(_ context.Context, path string, _ url.Values, out any) error {
	r.calls++
	if path != collection && path != "/"+subscription {
		return errors.New("unexpected resource")
	}
	return r.failure
}
func (r *resources) Delete(_ context.Context, path string, opts client.WriteOptions) error {
	r.calls++
	if path != "/"+subscription {
		return errors.New("unexpected resource")
	}
	r.opts = opts
	return r.failure
}

func fixture(t *testing.T) (*Command, *resources) {
	t.Helper()
	t.Setenv("PORTOS_LISTENER_ID", listener)
	r := &resources{endpoints: &lookup{}}
	profile := config.NewManagerProvider(&flags.GlobalFlags{ConfigDirPath: t.TempDir()})
	return NewCommand(r, &commandtest.RecordingFormatter{}, profile), r
}

func TestWatchMutation(t *testing.T) {
	cmd, r := fixture(t)
	ctx := t.Context()
	p := SaveParams{Source: source, Event: "power.changed", Name: "watch", IdempotencyKey: "one"}
	if err := cmd.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	if r.calls != 1 || r.opts.IdempotencyKey != "one" || r.opts.Etag != "" || *r.input.Target.Id != listener || r.input.Query.And == nil || len(*r.input.Query.And) != 4 {
		t.Fatal("wrong watch")
	}
	p.ID, p.Etag = subscription, "v2"
	r.failure = errors.New("conflict")
	if err := cmd.Save(ctx, p); !errors.Is(err, r.failure) || r.calls != 2 || r.opts.Etag != "v2" || *r.input.Id != subscription {
		t.Fatal("replacement retried or dropped conflict")
	}
	r.failure = nil
	if err := cmd.Delete(ctx, resource.DeleteParams{ID: subscription, Yes: true, Etag: "v3"}); err != nil || r.opts.Etag != "v3" || r.calls != 3 {
		t.Fatalf("delete: %v", err)
	}
	if err := cmd.List(ctx, resource.PageParams{}); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Show(ctx, subscription); err != nil {
		t.Fatal(err)
	}
}

func TestWatchRejectsInvalidRequestBeforeMutation(t *testing.T) {
	cmd, r := fixture(t)
	file := filepath.Join(t.TempDir(), "query.json")
	if err := os.WriteFile(file, []byte(strings.Repeat(" ", 1<<20+1)), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []SaveParams{
		{Source: source, Event: "unknown"},
		{Source: source, Event: "power.changed", Target: source},
		{Source: source, Event: "power.changed", ID: subscription},
		{Source: source, Event: "power.changed", Etag: "v1"},
		{Source: source, Event: "power.changed", Name: " "},
		{Source: owner + "/endpoints/..", Event: "power.changed"},
		{Source: source, QueryFile: file},
		{QueryFile: file},
	} {
		if err := cmd.Save(t.Context(), p); err == nil {
			t.Errorf("accepted %+v", p)
		}
	}
	if err := cmd.Delete(t.Context(), resource.DeleteParams{ID: subscription}); err == nil || r.calls != 0 {
		t.Fatal("unsafe mutation")
	}
}

// offering builds an endpoint that advertises the members, each written as interface/member. An
// interface without a member lists none, as Ring doorbells and Tuya buttons do.
func offering(id string, members ...string) api.Endpoint {
	version := "1.0"
	endpoint := api.Endpoint{Id: id}
	for _, member := range members {
		capability, name, _ := strings.Cut(member, "/")
		item := api.ApplicationInterface{Name: "port1/systems/zero/capability-interfaces/" + capability, Version: &version}
		switch {
		case name == "":
			item.Attributes, item.Messages = &[]api.ApplicationInterfaceAttribute{}, &[]api.ApplicationInterfaceMessage{}
		case capability == "power", name == "detection-state":
			item.Attributes = &[]api.ApplicationInterfaceAttribute{{Name: name}}
		default:
			item.Messages = &[]api.ApplicationInterfaceMessage{{Name: name}}
		}
		endpoint.Interfaces = append(endpoint.Interfaces, item)
	}
	return endpoint
}

type lookup struct {
	client.EndpointsClient
	response *api.EndpointQueryResponse
	err      error
}

func (l *lookup) GetByIDWithExpand(_ context.Context, id, expand string, force bool) (*api.EndpointQueryResponse, error) {
	if force || id != source || expand != "" {
		return nil, errors.New("unexpected endpoint query")
	}
	return l.response, l.err
}

func (l *lookup) offers(members ...string) {
	l.response = &api.EndpointQueryResponse{Results: api.EndpointsList{offering(source, members...)}}
}

func match(key, value string) api.Query {
	return api.Query{Match: &api.QueryComparator{Key: &key, Value: &value}}
}

func TestEventShortcutsExpandToExactTerms(t *testing.T) {
	const ns = "port1/systems/zero/capability-interfaces/"
	for name, want := range map[string][2]string{
		"power.changed":           {ns + "power", "power"},
		"power.power.1.0.changed": {ns + "power", "power"},
		"doorbell.chime":          {ns + "doorbell", "chime"},
		"motion.detected":         {ns + "motion-sensor", "motion-detected"},
		"camera.motion_detected":  {ns + "motion-sensor", "motion-detected"},
		"button.pressed":          {ns + "button", "pressed"},
	} {
		cmd, r := fixture(t)
		r.endpoints.offers("power/power", "doorbell/chime", "motion-sensor/motion-detected", "button/pressed")
		if err := cmd.Save(t.Context(), SaveParams{Source: source, Event: name}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		expected := []api.Query{match("endpoint.id", source), match("header.namespace", want[0]), match("header.name", want[1]), match("header.version", "1.0")}
		if r.input.Query.And == nil || !reflect.DeepEqual(*r.input.Query.And, expected) {
			t.Errorf("%s: wrong query %+v", name, r.input.Query)
		}
	}
}

func TestUnknownAndUnofferedEventsAreRefusedBeforeSaving(t *testing.T) {
	cmd, r := fixture(t)
	r.endpoints.offers("doorbell/chime", "motion-sensor/motion-detected")
	for name, want := range map[string]string{
		"":               "power.changed, doorbell.chime, motion.detected, button.pressed",
		"doorbell":       "power.changed, doorbell.chime, motion.detected, button.pressed",
		"button.pressed": "does not offer button.pressed. It offers: doorbell.chime, motion.detected",
		"power.changed":  "does not offer power.changed. It offers: doorbell.chime, motion.detected",
	} {
		err := cmd.Save(t.Context(), SaveParams{Source: source, Event: name})
		if exitcode.Code(err) != exitcode.ExitInvalid || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", name, err)
		}
	}
	r.endpoints.offers()
	if err := cmd.Save(t.Context(), SaveParams{Source: source, Event: "doorbell.chime"}); err == nil || !strings.Contains(err.Error(), "offers none of these events") {
		t.Errorf("no events: %v", err)
	}
	if r.calls != 0 {
		t.Fatal("a refused event was saved")
	}
	r.endpoints.err = errors.New("unavailable")
	if err := cmd.Save(t.Context(), SaveParams{Source: source, Event: "doorbell.chime"}); err != nil || r.calls != 1 {
		t.Fatalf("a check that cannot be made stopped the save: %v", err)
	}
}

func TestInteractiveChoiceOffersOnlyWhatTheEndpointSupports(t *testing.T) {
	cmd, r := fixture(t)
	for _, test := range []struct {
		name    string
		members []string
		input   string
		want    string
	}{
		{"one event", []string{"power/power"}, "yes\n", "power.changed"},
		{"one event refused", []string{"power/power"}, "n\n", ""},
		{"one event, Enter", []string{"power/power"}, "\n", ""},
		{"one event, unfinished line", []string{"power/power"}, "y", ""},
		{"by number", []string{"motion-sensor/motion-detected", "doorbell/chime"}, "2\n", "motion.detected"},
		{"by name", []string{"motion-sensor/motion-detected", "doorbell/chime"}, "doorbell.chime\n", "doorbell.chime"},
		{"not offered", []string{"motion-sensor/motion-detected", "doorbell/chime"}, "button.pressed\n", ""},
		{"out of range", []string{"motion-sensor/motion-detected", "doorbell/chime"}, "3\n", ""},
		{"several, Enter", []string{"motion-sensor/motion-detected", "doorbell/chime"}, "\n", ""},
		{"interface without members", []string{"doorbell/"}, "y\n", "doorbell.chime"},
		{"several without members", []string{"motion-sensor/", "doorbell/"}, "2\n", "motion.detected"},
		{"power without its attribute", []string{"power/"}, "y\n", ""},
		{"motion as a state only", []string{"motion-sensor/detection-state"}, "y\n", ""},
		{"none", []string{"doorbell/other"}, "y\n", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			r.endpoints.offers(test.members...)
			var prompt strings.Builder
			got, err := cmd.ChooseEvent(t.Context(), source, strings.NewReader(test.input), &prompt)
			if got != test.want || (err == nil) != (test.want != "") {
				t.Fatalf("got %q, %v", got, err)
			}
			if strings.Contains(prompt.String(), "button.pressed") {
				t.Fatalf("offered an unsupported event: %s", prompt.String())
			}
		})
	}
	endpoint := offering(source, "power/power")
	*endpoint.Interfaces[0].Version = "2.0"
	if len(events.Offered(endpoint)) != 0 {
		t.Fatal("accepted unknown version")
	}
}

func TestDiscoveryChecksEndpointBeforeOffering(t *testing.T) {
	cmd, r := fixture(t)
	ask := func() error {
		_, err := cmd.ChooseEvent(t.Context(), source, strings.NewReader("yes\n"), new(strings.Builder))
		return err
	}
	if err := ask(); err == nil {
		t.Fatal("accepted empty result")
	}
	r.endpoints.err = errors.New("permission denied")
	if err := ask(); !errors.Is(err, r.endpoints.err) {
		t.Fatal("ignored failure")
	}
	r.endpoints.err = nil
	r.endpoints.response = &api.EndpointQueryResponse{Results: api.EndpointsList{offering(listener, "power/power")}}
	if err := ask(); err == nil {
		t.Fatal("accepted a different device")
	}
	r.endpoints.offers("power/power")
	if err := ask(); err != nil {
		t.Fatal(err)
	}
	if r.calls != 0 {
		t.Fatal("discovery made a mutation")
	}
}

func TestReadErrorsAndInvalidPagination(t *testing.T) {
	cmd, r := fixture(t)
	ctx := t.Context()
	if cmd.List(ctx, resource.PageParams{MaxResults: 101}) == nil || cmd.Show(ctx, source) == nil || cmd.Delete(ctx, resource.DeleteParams{ID: source, Yes: true}) == nil || r.calls != 0 {
		t.Fatal("invalid references reached server")
	}
	r.failure = errors.New("read unavailable")
	if cmd.Show(ctx, subscription) == nil || cmd.List(ctx, resource.PageParams{}) == nil || r.calls != 2 {
		t.Fatal("dropped read failure")
	}
}
