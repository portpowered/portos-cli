package integration

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/portpowered/portos-cli/internal/clidocs"
	"github.com/portpowered/portos-cli/internal/wire"
)

// TestResourceCommandsMatchTheContract checks that every command of these groups has a contract
// entry whose arguments are the ones its usage line names.
func TestResourceCommandsMatchTheContract(t *testing.T) {
	app, err := wire.InitializeMockCLI(nil, NewTestWriter())
	if err != nil {
		t.Fatal(err)
	}
	groups := map[string]bool{"endpoint": true, "group": true, "route": true, "relationship": true, "simulator": true, "token": true, "oauth-client": true, "secret": true, "rules": true, "auth": true}
	checked := 0
	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		id := strings.ReplaceAll(cmd.CommandPath(), " ", ".")
		doc, ok := clidocs.Command(id)
		if !ok {
			t.Errorf("%s has no entry in api/cli/commands.yaml", id)
		}
		if usage := strings.Fields(cmd.Use); len(usage)-1 != len(doc.Arguments) && cmd.Runnable() {
			t.Errorf("%s: usage %q names %d arguments, the contract %d", id, cmd.Use, len(usage)-1, len(doc.Arguments))
		}
		for _, flag := range doc.Flags {
			if cmd.Flags().Lookup(flag.Name) == nil {
				t.Errorf("%s documents --%s but does not take it", id, flag.Name)
			}
		}
		checked++
		for _, child := range cmd.Commands() {
			walk(child)
		}
	}
	for _, cmd := range app.Generate().Commands() {
		if groups[cmd.Name()] {
			walk(cmd)
		}
	}
	if checked < 50 {
		t.Fatalf("checked only %d commands", checked)
	}
}
