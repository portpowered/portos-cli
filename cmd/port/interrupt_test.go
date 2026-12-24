package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/portpowered/portos-cli/internal/exitcode"
)

const runCLIEnv = "PORTOS_TEST_RUN_CLI"

// TestMain lets a test start this binary as the port CLI itself: only a real process can be interrupted.
func TestMain(m *testing.M) {
	if os.Getenv(runCLIEnv) != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// A robot is driving when the user presses Ctrl+C: port ends the remote-control session before it exits.
func TestInterruptEndsTheRemoteControlSession(t *testing.T) {
	sent, repeated := make(chan string, 8), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Message struct {
				Header struct{ Name string }
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("%s %s: %v", r.Method, r.URL.Path, err)
		}
		sent <- request.Message.Header.Name
		if request.Message.Header.Name == "end-session" {
			<-repeated
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"request","status":"SUCCEEDED","results":[{"routeId":"r","targetId":"e"}],"errors":[],"deadline":"2026-10-27T00:00:30Z","syncDeadlineSeconds":30}`))
	}))
	defer server.Close()

	cmd := exec.Command(os.Args[0], "message", "move", "port1/principals/p/endpoints/01900000-0000-7000-8000-000000000001", "forward 5m", "--config-dir", t.TempDir())
	cmd.Env = append(os.Environ(), runCLIEnv+"=1", "PORTOS_API_BASE_URL="+server.URL, "PORTOS_ACCESS_TOKEN="+unsignedToken())
	cmd.Stderr = os.Stderr
	ownProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill() //nolint:errcheck // already gone when the test passes

	// The npm launcher passes on the Ctrl+C that the terminal already sent, so a repeat must not cut the end short.
	for _, awaited := range [][]string{{"start-session", "move"}, {"end-session"}} {
		for _, want := range awaited {
			select {
			case name := <-sent:
				if name != want {
					t.Errorf("sent %s, want %s", name, want)
				}
			case <-time.After(20 * time.Second):
				t.Fatalf("no %s was sent", want)
			}
		}
		if err := interrupt(cmd.Process); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(100 * time.Millisecond) // for the repeat to arrive
	close(repeated)

	var exit *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exit) || exit.ExitCode() != exitcode.ExitInterrupted {
		t.Errorf("exit = %v, want code %d", err, exitcode.ExitInterrupted)
	}
	server.Close() // waits for a request in progress
	if len(sent) > 0 {
		t.Fatalf("also sent %s", <-sent)
	}
}

func unsignedToken() string {
	encode := base64.RawURLEncoding.EncodeToString
	claims := fmt.Sprintf(`{"sub":"port1/principals/p","exp":%d}`, time.Now().Add(time.Hour).Unix())
	return encode([]byte(`{"alg":"none","typ":"JWT"}`)) + "." + encode([]byte(claims)) + "."
}
