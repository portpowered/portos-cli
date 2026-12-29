package cli

import (
	"strings"
	"testing"

	"github.com/portpowered/portos-cli/internal/flags"
	"github.com/portpowered/portos-cli/internal/logging"
)

func TestRootHelpLeadsANewcomerFromSignInToAWorkingDevice(t *testing.T) {
	cmd := NewRootCommand(logging.NewLoggerRef(), &flags.GlobalFlags{}).Generate()

	for name, text := range map[string]string{"Long": cmd.Long, "Example": cmd.Example} {
		rest := text
		for _, step := range []string{"port auth login", `port simulator create "Desk lamp" LIGHT`, "port message turn-on <endpoint-id>"} {
			_, after, found := strings.Cut(rest, step)
			if !found {
				t.Fatalf("%s should give %q as the next step:\n%s", name, step, text)
			}
			rest = after
		}
		for _, unwanted := range []string{"port init", "localhost"} {
			if strings.Contains(text, unwanted) {
				t.Errorf("%s should not mention %q:\n%s", name, unwanted, text)
			}
		}
	}
	if !strings.Contains(cmd.Long, "PORTOS_ACCESS_TOKEN") {
		t.Errorf("Long should name PORTOS_ACCESS_TOKEN:\n%s", cmd.Long)
	}
}
