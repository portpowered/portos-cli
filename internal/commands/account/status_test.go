package account

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/portpowered/portos-cli/internal/commands/commandtest"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/flags"
	"github.com/portpowered/portos-cli/internal/logging"
)

// A script asks `port status` by its exit code, so the answer is the same with and without --json; --json
// also prints the result.
func TestStatusFailsUnlessAPortOSBackendAnswers(t *testing.T) {
	answering := func(status int) func(*testing.T) string {
		return func(t *testing.T) string {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
			t.Cleanup(server.Close)
			return server.URL
		}
	}
	for name, tc := range map[string]struct {
		server        func(*testing.T) string
		wantReachable bool
		wantPortOS    bool
	}{
		"port os answers": {server: answering(http.StatusOK), wantReachable: true, wantPortOS: true},
		"another server":  {server: answering(http.StatusNotFound), wantReachable: true},
		"failing server":  {server: answering(http.StatusBadGateway), wantReachable: true},
		"nothing listens": {server: func(*testing.T) string {
			server := httptest.NewServer(http.NotFoundHandler())
			server.Close()
			return server.URL
		}},
	} {
		for _, asJSON := range []bool{false, true} {
			mode := "text"
			if asJSON {
				mode = "json"
			}
			t.Run(name+"/"+mode, func(t *testing.T) {
				t.Setenv(config.EnvAPIBaseURL, tc.server(t))
				formatter := &commandtest.RecordingFormatter{JSON: asJSON}
				provider := config.NewManagerProvider(&flags.GlobalFlags{ConfigDirPath: t.TempDir()})
				err := NewStatusCommand(provider, formatter, logging.NewLoggerRef(), http.DefaultClient).Run(t.Context())

				if (err == nil) != tc.wantPortOS {
					t.Fatalf("err = %v, want success = %v", err, tc.wantPortOS)
				}
				if !asJSON {
					return
				}
				if len(formatter.Printed) != 1 {
					t.Fatalf("printed %v, want one result", formatter.Printed)
				}
				result := formatter.Printed[0].(StatusResult)
				if result.Reachable != tc.wantReachable || result.IsPortOS != tc.wantPortOS {
					t.Fatalf("result = %+v, want reachable = %v, Port OS = %v", result, tc.wantReachable, tc.wantPortOS)
				}
			})
		}
	}
}
