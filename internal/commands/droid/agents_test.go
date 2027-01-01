package droid

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/exitcode"
)

const linkID = owner + "/auth-links/chatgpt"

func droid(runtime, extra string) step {
	return step{body: `{"id":"` + agentID + `","name":{"type":"PLAIN","value":"Front door"},"modelRuntime":"` + runtime + `","etag":"\"4\"","ownerId":"` + owner + `","principalId":"p","createdAt":"2026-12-28T00:00:00Z"` + extra + `}`}
}

func text(value string) *string { return &value }

func exits(t *testing.T, err error, code int, want string) {
	t.Helper()
	if err == nil || exitcode.Code(err) != code || !strings.Contains(err.Error(), want) {
		t.Errorf("error %v with exit code %d, want %d and %q", err, exitcode.Code(err), code, want)
	}
}

func TestCreateSendsWhatTheFlagsName(t *testing.T) {
	file := filepath.Join(t.TempDir(), "front-door.txt")
	if err := os.WriteFile(file, []byte("Never open the door.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	command, fake, _ := setup(t, step{err: errors.New("request failed: EOF")}, droid("GPT_LIVE", ""))
	settings := Settings{Name: text("Front door"), InstructionsFile: &file, Greeting: text("I am an automated assistant."),
		Voice: text("vesper"), SpeechEagerness: text("high"), Effort: text("low")}
	if err := command.Create(t.Context(), CreateParams{Settings: settings, Runtime: "gpt-live", IdempotencyKey: "mine"}); err != nil {
		t.Fatal(err)
	}
	want := `{"agent":{"effort":"LOW","greeting":"I am an automated assistant.","instructions":"Never open the door.\n","modelRuntime":"GPT_LIVE","name":{"type":"PLAIN","value":"Front door"},"speechEagerness":"HIGH","voice":"vesper"}}`
	if len(fake.sent) != 2 || fake.sent[0] != (sent{"POST", "/agents", want, "mine"}) || fake.sent[1] != fake.sent[0] {
		t.Errorf("sent %+v, want twice %s", fake.sent, want)
	}
}

func TestSettingsThatCannotBeSaved(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.txt")
	for want, params := range map[string]CreateParams{
		"skydive or gpt-live":                      {Runtime: "gpt-5"},
		"not both":                                 {Settings: Settings{Instructions: text("a"), InstructionsFile: text("b")}},
		"failed to read":                           {Settings: Settings{InstructionsFile: &missing}},
		"8000 characters":                          {Settings: Settings{Instructions: text(strings.Repeat("é", maxInstructions+1))}},
		"300 characters":                           {Settings: Settings{Greeting: text(strings.Repeat("é", maxGreeting+1))}, Runtime: "gpt-live"},
		"only for droids with":                     {Settings: Settings{Greeting: text("Hi")}},
		"--effort must be":                         {Settings: Settings{Effort: text("max")}},
		"--speech-eagerness m":                     {Settings: Settings{SpeechEagerness: text("eager")}, Runtime: "gpt-live"},
		"--voice is only":                          {Settings: Settings{Voice: text("vesper")}},
		"--speech-eagerness i":                     {Settings: Settings{SpeechEagerness: text("low")}},
		"--apps takes midi,":                       {Settings: Settings{Apps: text("notes,mail")}},
		"--apps and --account":                     {Settings: Settings{Apps: text("")}, Runtime: "gpt-live"},
		"only for droids with the runtime skydive": {Settings: Settings{Account: text(linkID)}, Runtime: "gpt-live"},
		"of the kind auth-lin":                     {Settings: Settings{Account: text(agentID)}},
		"the name is empty":                        {Settings: Settings{Name: text(" ")}},
	} {
		command, _, _ := setup(t)
		exits(t, command.Create(t.Context(), params), exitcode.ExitInvalid, want)
	}
	command, _, _ := setup(t)
	exits(t, command.Edit(t.Context(), EditParams{ID: agentID}), exitcode.ExitInvalid, "at least one of")
}

func TestEditKeepsTheRest(t *testing.T) {
	saved := `,"instructions":"Be kind.","greeting":"I am an automated assistant.","apps":["NOTES"],"selfEditing":false,"cameraInstructions":"Look up.","effort":"LOW","voice":"vesper","speechEagerness":"HIGH"`
	command, fake, _ := setup(t, droid("GPT_LIVE", saved), droid("GPT_LIVE", saved))
	if err := command.Edit(t.Context(), EditParams{ID: agentID, Settings: Settings{Name: text("Porch"), Greeting: text("")}}); err != nil {
		t.Fatal(err)
	}
	want := `{"agent":{"apps":["NOTES"],"cameraInstructions":"Look up.","effort":"LOW","id":"` + agentID + `","instructions":"Be kind.","modelRuntime":"GPT_LIVE","name":{"type":"PLAIN","value":"Porch"},"selfEditing":false,"speechEagerness":"HIGH","voice":"vesper"}}`
	if fake.sent[1].body != want {
		t.Errorf("sent %s, want %s", fake.sent[1].body, want)
	}

	command, fake, printed := setup(t, droid("GPT_LIVE", saved), droid("GPT_LIVE", saved))
	if err := command.Edit(t.Context(), EditParams{ID: agentID, Settings: Settings{Voice: text(""), SpeechEagerness: text("low"), Effort: text("")}}); err != nil {
		t.Fatal(err)
	}
	if body := fake.sent[1].body; strings.Contains(body, "voice") || strings.Contains(body, "effort") || !strings.Contains(body, `"speechEagerness":"LOW"`) {
		t.Errorf("sent %s, want the default voice and effort", body)
	}
	if want := "\n  voice:    vesper\n  speech eagerness: high\n  effort:   low"; !strings.Contains(printed.out.String(), want) {
		t.Errorf("printed %s, want %s", printed.out.String(), want)
	}
}

func TestEditChoosesAppsAndAccount(t *testing.T) {
	for name, tc := range map[string]struct {
		settings             Settings
		saved, want, printed string
	}{
		"two apps":          {Settings{Apps: text("notes, DEVICES,notes")}, `,"apps":["NOTES","DEVICES"],"authLinkId":"` + linkID + `"`, `"apps":["NOTES","DEVICES"],"authLinkId":"` + linkID + `",`, "\n  apps:     notes, devices\n  account:  " + linkID},
		"no apps":           {Settings{Apps: text("")}, `,"apps":[],"authLinkId":"` + linkID + `"`, `"apps":[],"authLinkId":"` + linkID + `",`, "\n  apps:     none\n"},
		"the usual account": {Settings{Account: text("")}, `,"apps":["MIDI"]`, `{"apps":["MIDI"],"id"`, "\n  apps:     midi"},
	} {
		command, fake, printed := setup(t, droid("SKYDIVE", `,"apps":["MIDI"],"authLinkId":"`+linkID+`"`), droid("SKYDIVE", tc.saved))
		if err := command.Edit(t.Context(), EditParams{ID: agentID, Settings: tc.settings}); err != nil {
			t.Fatal(err)
		}
		if body := fake.sent[1].body; !strings.Contains(body, tc.want) {
			t.Errorf("%s: sent %s, want %s", name, body, tc.want)
		}
		if !strings.Contains(printed.out.String(), tc.printed) {
			t.Errorf("%s: printed %s, want %s", name, printed.out.String(), tc.printed)
		}
	}
}

func TestEditStartsAgainOnceWhenTheDroidChanged(t *testing.T) {
	params := EditParams{ID: agentID, Settings: Settings{Name: text("Porch")}, IdempotencyKey: "mine"}
	changed := refusal(412, "PRECONDITION_FAILED", nil)
	command, fake, _ := setup(t, droid("SKYDIVE", ""), changed, droid("SKYDIVE", `,"instructions":"New."`), droid("SKYDIVE", ""))
	if err := command.Edit(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fake.sent[3].body, `"instructions":"New."`) || fake.sent[3].key == "mine" {
		t.Errorf("the second attempt sent %+v", fake.sent[3])
	}
	command, _, _ = setup(t, droid("SKYDIVE", ""), changed, droid("SKYDIVE", ""), changed)
	exits(t, command.Edit(t.Context(), params), exitcode.ExitInvalid, "failed to change the droid")
	command, _, _ = setup(t, droid("SKYDIVE", ""))
	exits(t, command.Edit(t.Context(), EditParams{ID: agentID, Settings: Settings{Greeting: text("Hi")}}), exitcode.ExitInvalid, "only for droids with")
}

func TestStartNamesTheLimitsOfAConversation(t *testing.T) {
	for _, wrong := range []time.Duration{59 * time.Second, 4 * time.Minute} {
		command, _, _ := setup(t, droid("GPT_LIVE", ""))
		exits(t, command.Start(t.Context(), StartParams{Endpoint: device, Droid: agentID, MaxTime: wrong}), exitcode.ExitInvalid, "--max-time must be between 1m and 3m for gpt-live")
	}

	code, message, retry := string(api.ErrorCodeAGENTDAILYLIMITREACHED), "20 of 20 minutes used today", 3600
	again := time.Now().Add(time.Hour)
	command, _, _ := setup(t, step{err: &apiclient.APIError{StatusCode: 429, Code: &code, Message: &message, Details: &api.ErrorDetails{RetryAfterSeconds: &retry}, Err: errors.New(message)}})
	err := command.Start(t.Context(), StartParams{Endpoint: device})
	if later := time.Now().Add(time.Hour); later.Format("15:04") == again.Format("15:04") {
		exits(t, err, exitcode.ExitBusy, "20 of 20 minutes used today. Try again after "+again.Format("15:04"))
	}
}
