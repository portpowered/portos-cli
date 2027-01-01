package droid

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/exitcode"
)

const (
	droidsPath  = "/agents"
	accountKind = "auth-links"

	maxInstructions = 8000
	maxGreeting     = 300
	// minTalk and maxTalk are the shortest and the longest conversation of a gpt-live droid.
	minTalk = time.Minute
	maxTalk = 3 * time.Minute
)

// What --effort and --speech-eagerness take. The voices are only checked by the API, which gets new ones first.
var (
	efforts     = []string{"low", "medium", "high", "xhigh"}
	eagernesses = []string{"low", "medium", "high"}
	apps        = []api.AgentApp{api.AgentAppMIDI, api.AgentAppNOTES, api.AgentAppMESSAGES, api.AgentAppDEVICES}
)

// Settings are what the flags of droid create and edit set. A nil field was not given.
type Settings struct {
	Name, Instructions, InstructionsFile, Effort *string
	// These are only for skydive droids. Apps are names with commas between them, and an empty text means
	// none. Account is the linked ChatGPT account.
	Apps, Account *string
	// These are only for gpt-live droids.
	Greeting, Voice, SpeechEagerness *string
}

// CreateParams contains parameters for droid create.
type CreateParams struct {
	Settings
	// Runtime is skydive or gpt-live; empty takes the server's default.
	Runtime        string
	IdempotencyKey string
}

// EditParams contains parameters for droid edit.
type EditParams struct {
	Settings
	ID             string
	IdempotencyKey string
}

// Create creates a droid.
func (c *DroidCommand) Create(ctx context.Context, params CreateParams) error {
	var input api.AgentInput
	runtime := api.AgentModelRuntimeSKYDIVE
	if params.Runtime != "" {
		runtime = api.AgentModelRuntime(strings.ToUpper(strings.ReplaceAll(params.Runtime, "-", "_")))
		if runtime != api.AgentModelRuntimeSKYDIVE && runtime != api.AgentModelRuntimeGPTLIVE {
			return invalid("--runtime must be skydive or gpt-live, not %q", params.Runtime)
		}
		input.ModelRuntime = &runtime
	}
	settings, err := params.read()
	if err != nil {
		return err
	}
	if err := settings.apply(&input, runtime); err != nil {
		return err
	}
	var droid api.Agent
	if err := c.write(ctx, droidsPath, api.UpsertAgentRequest{Agent: input}, apiclient.WriteOptions{IdempotencyKey: params.IdempotencyKey}, &droid); err != nil {
		return unsure("failed to create the droid", "no answer says whether the droid was created; check with 'port droid list' before you create it again", err)
	}
	return apiresource.PrintDocument(c.formatter, droid, droidText(droid)+params.echo(droid))
}

// ListDroids prints droids, one page at a time.
func (c *DroidCommand) ListDroids(ctx context.Context, page apiresource.PageParams) error {
	if err := page.Validate(); err != nil {
		return err
	}
	var response struct {
		Results           []api.Agent            `json:"results"`
		PaginationContext *api.PaginationContext `json:"paginationContext"`
	}
	if err := c.apiClient.Resources().Read(ctx, droidsPath, page.Values(), &response); err != nil {
		return apiresource.ListError("droids", page, err)
	}
	return apiresource.PrintPage(c.formatter, "droids", "droids", response.Results, response.PaginationContext, droidText)
}

// ShowDroid prints one droid with its instructions.
func (c *DroidCommand) ShowDroid(ctx context.Context, id string) error {
	path, err := apiresource.OwnedPath(id, droidKind)
	if err != nil {
		return err
	}
	droid, _, err := c.readDroid(ctx, path)
	if err != nil {
		return err
	}
	instructions := "none"
	if droid.Instructions != "" {
		instructions = "\n    " + strings.ReplaceAll(strings.TrimSpace(droid.Instructions), "\n", "\n    ")
	}
	return apiresource.PrintDocument(c.formatter, droid, droidText(droid)+settingsText(droid)+"\n  instructions: "+instructions)
}

// Edit changes what the flags name and keeps the rest. When the droid changed in between, it starts again
// once from the new version.
func (c *DroidCommand) Edit(ctx context.Context, params EditParams) error {
	path, err := apiresource.OwnedPath(params.ID, droidKind)
	if err != nil {
		return err
	}
	if params.Settings == (Settings{}) {
		return invalid("give at least one of --name, --instructions, --instructions-file, --effort, --apps, --account, --greeting, --voice and --speech-eagerness")
	}
	settings, err := params.read()
	if err != nil {
		return err
	}
	droid, err := c.edit(ctx, path, settings, params.IdempotencyKey)
	if apiErr := (*apiclient.APIError)(nil); errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusPreconditionFailed {
		droid, err = c.edit(ctx, path, settings, "")
	}
	if err != nil {
		return unsure("failed to change the droid", "no answer says whether the droid was changed; check with 'port droid show'", err)
	}
	return apiresource.PrintDocument(c.formatter, droid, droidText(droid)+params.echo(droid))
}

func (c *DroidCommand) edit(ctx context.Context, path string, settings Settings, key string) (api.Agent, error) {
	droid, input, err := c.readDroid(ctx, path)
	if err != nil {
		return droid, err
	}
	if err := settings.apply(&input, droid.ModelRuntime); err != nil {
		return droid, err
	}
	var changed api.Agent
	err = c.write(ctx, droidsPath, api.UpsertAgentRequest{Agent: input}, apiclient.WriteOptions{Etag: droid.Etag, IdempotencyKey: key}, &changed)
	return changed, err
}

// Delete deletes a droid with its sessions, notes and files.
func (c *DroidCommand) Delete(ctx context.Context, params apiresource.DeleteParams) error {
	path, err := apiresource.OwnedPath(params.ID, droidKind)
	if err != nil {
		return err
	}
	return apiresource.DeleteResource(ctx, c.apiClient, c.formatter, apiresource.Deletion{
		What: "droid", ID: params.ID, Path: path, Etag: params.Etag, ReadEtag: apiresource.EtagAt(c.apiClient, path),
		Yes: params.Yes, IdempotencyKey: params.IdempotencyKey,
	})
}

// readDroid returns a droid, and the same settings as the input that saves them unchanged. An input
// replaces everything, so it starts from all that the API said.
func (c *DroidCommand) readDroid(ctx context.Context, path string) (droid api.Agent, input api.AgentInput, err error) {
	var document json.RawMessage
	if err := c.apiClient.Resources().Read(ctx, path, nil, &document); err != nil {
		return droid, input, fmt.Errorf("failed to read the droid: %w", err)
	}
	return droid, input, errors.Join(json.Unmarshal(document, &droid), json.Unmarshal(document, &input))
}

// read checks the settings, and reads the instructions from their file.
func (s Settings) read() (Settings, error) {
	if s.InstructionsFile != nil {
		if s.Instructions != nil {
			return s, invalid("give either --instructions or --instructions-file, not both")
		}
		content, err := os.ReadFile(*s.InstructionsFile)
		if err != nil {
			return s, invalid("failed to read the instructions: %w", err)
		}
		if !utf8.Valid(content) {
			return s, invalid("%s is not a UTF-8 text file", *s.InstructionsFile)
		}
		text := string(content)
		s.Instructions, s.InstructionsFile = &text, nil
	}
	if s.Instructions != nil && utf8.RuneCountInString(*s.Instructions) > maxInstructions {
		return s, invalid("the instructions can be at most %d characters long", maxInstructions)
	}
	if s.Greeting != nil && utf8.RuneCountInString(*s.Greeting) > maxGreeting {
		return s, invalid("--greeting can be at most %d characters long", maxGreeting)
	}
	if s.Effort != nil && *s.Effort != "" && !slices.Contains(efforts, *s.Effort) {
		return s, invalid("--effort must be low, medium, high or xhigh, not %q", *s.Effort)
	}
	if s.SpeechEagerness != nil && *s.SpeechEagerness != "" && !slices.Contains(eagernesses, *s.SpeechEagerness) {
		return s, invalid("--speech-eagerness must be low, medium or high, not %q", *s.SpeechEagerness)
	}
	if s.Apps != nil {
		if _, err := chosenApps(*s.Apps); err != nil {
			return s, err
		}
	}
	if s.Account != nil && *s.Account != "" {
		if _, err := apiresource.OwnedPath(*s.Account, accountKind); err != nil {
			return s, err
		}
	}
	return s, nil
}

// chosenApps reads the value of --apps. It is never nil, because the API gives a droid without a list
// the apps that it starts with.
func chosenApps(value string) ([]api.AgentApp, error) {
	chosen := []api.AgentApp{}
	for name := range strings.SplitSeq(value, ",") {
		app := api.AgentApp(strings.ToUpper(strings.TrimSpace(name)))
		if app == "" || slices.Contains(chosen, app) {
			continue
		}
		if !slices.Contains(apps, app) {
			return nil, invalid("--apps takes %s, not %q", appNames(apps), strings.TrimSpace(name))
		}
		chosen = append(chosen, app)
	}
	return chosen, nil
}

func appNames(list []api.AgentApp) string {
	names := make([]string, len(list))
	for i, app := range list {
		names[i] = strings.ToLower(string(app))
	}
	return strings.Join(names, ", ")
}

// apply puts the settings into the input of a droid. An empty text takes back the default.
func (s Settings) apply(input *api.AgentInput, runtime api.AgentModelRuntime) error {
	if s.Name != nil {
		name, err := apiresource.PlainName(*s.Name)
		if err != nil {
			return err
		}
		input.Name = &name
	}
	if s.Instructions != nil {
		input.Instructions = s.Instructions
	}
	if s.Effort != nil {
		input.Effort = choice[api.AgentEffort](*s.Effort)
	}
	if runtime == api.AgentModelRuntimeGPTLIVE && (s.Apps != nil || s.Account != nil) {
		return invalid("--apps and --account are only for droids with the runtime skydive; a gpt-live droid opens no apps and needs no ChatGPT account")
	}
	if s.Apps != nil {
		chosen, err := chosenApps(*s.Apps)
		if err != nil {
			return err
		}
		input.Apps = &chosen
	}
	if s.Account != nil {
		input.AuthLinkId = apiresource.Optional(*s.Account)
	}
	for _, flag := range []struct {
		name  string
		given *string
	}{{"--greeting", s.Greeting}, {"--voice", s.Voice}, {"--speech-eagerness", s.SpeechEagerness}} {
		if flag.given != nil && runtime != api.AgentModelRuntimeGPTLIVE {
			return invalid("%s is only for droids with the runtime gpt-live", flag.name)
		}
	}
	if s.Greeting != nil {
		input.Greeting = apiresource.Optional(*s.Greeting)
	}
	if s.Voice != nil {
		input.Voice = apiresource.Optional(*s.Voice)
	}
	if s.SpeechEagerness != nil {
		input.SpeechEagerness = choice[api.AgentSpeechEagerness](*s.SpeechEagerness)
	}
	return nil
}

// choice returns the API's value for one of a flag, or nil for an empty one.
func choice[Value ~string](flag string) *Value {
	if flag == "" {
		return nil
	}
	value := Value(strings.ToUpper(flag))
	return &value
}

// checkMaxTime refuses a time that a gpt-live droid cannot have. The API has the last word; this names the flag.
func (c *DroidCommand) checkMaxTime(ctx context.Context, params StartParams) error {
	if params.Droid == "" || params.MaxTime == 0 || params.MaxTime >= minTalk && params.MaxTime <= maxTalk {
		return nil
	}
	path, err := apiresource.OwnedPath(params.Droid, droidKind)
	if err != nil {
		return err
	}
	droid, _, err := c.readDroid(ctx, path)
	if err != nil {
		return err
	}
	if droid.ModelRuntime == api.AgentModelRuntimeGPTLIVE {
		return invalid("--max-time must be between 1m and 3m for %s", runtimeName(droid.ModelRuntime))
	}
	return nil
}

func invalid(format string, args ...any) error {
	return exitcode.NewInvalidArgument(fmt.Errorf(format, args...))
}

// unsure explains a failed write, and says what to check when no answer tells whether it worked.
func unsure(failed, check string, err error) error {
	var usage *exitcode.InvalidArgumentError
	if errors.As(err, &usage) {
		return err
	}
	if apiresource.Unanswered(err) {
		return explain(err, check)
	}
	return fmt.Errorf("%s: %w", failed, err)
}

func runtimeName(runtime api.AgentModelRuntime) string {
	return strings.ToLower(strings.ReplaceAll(string(runtime), "_", "-"))
}

func droidText(droid api.Agent) string {
	text := fmt.Sprintf("%s\n  name:     %s\n  runtime:  %s", droid.Id, droid.Name.Value, runtimeName(droid.ModelRuntime))
	if droid.Greeting != nil {
		text += "\n  greeting: " + *droid.Greeting
	}
	if droid.Voice != nil {
		text += "\n  voice:    " + *droid.Voice
	}
	if droid.SpeechEagerness != nil {
		text += "\n  speech eagerness: " + strings.ToLower(string(*droid.SpeechEagerness))
	}
	if droid.Effort != nil {
		text += "\n  effort:   " + strings.ToLower(string(*droid.Effort))
	}
	return text
}

// echo shows the settings that only droid show prints when one of their flags was given.
func (s Settings) echo(droid api.Agent) string {
	if s.Apps == nil && s.Account == nil {
		return ""
	}
	return settingsText(droid)
}

// settingsText is what droid show adds for a skydive droid: the settings that change less often.
func settingsText(droid api.Agent) string {
	if droid.ModelRuntime == api.AgentModelRuntimeGPTLIVE {
		return ""
	}
	names := "none"
	if len(droid.Apps) > 0 {
		names = appNames(droid.Apps)
	}
	text := "\n  apps:     " + names
	if droid.AuthLinkId != nil {
		text += "\n  account:  " + *droid.AuthLinkId
	}
	return text
}
