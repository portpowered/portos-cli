package auth

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// fakeDeviceServer answers the device authorization and token endpoints and records each call.
type fakeDeviceServer struct {
	token string
	paths []string
	forms []url.Values
	dpop  []string
	// denied makes the token endpoint answer as it does once the user presses Deny.
	denied bool
	// approvedAt is when the user approves; until then the token endpoint answers that it is waiting.
	approvedAt time.Time
}

func (s *fakeDeviceServer) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.ParseForm(); err != nil {
		return nil, err
	}
	s.paths = append(s.paths, r.URL.Path)
	s.forms = append(s.forms, r.PostForm)
	s.dpop = append(s.dpop, r.Header.Get("DPoP"))
	body := `{"error":"not_found"}`
	status := http.StatusNotFound
	switch r.URL.Path {
	case "/auth/device-authorization":
		status, body = http.StatusOK, `{"device_code":"dc","user_code":"ABCD-1234","verification_uri":"https://www.example.test/oauth/verify-device","verification_uri_complete":"https://www.example.test/oauth/verify-device?user_code=ABCD-1234","expires_in":600,"interval":5}`
	case "/auth/token":
		status, body = http.StatusOK, `{"access_token":"a","refresh_token":"r","token_type":"DPoP","expires_in":3600}`
	}
	if s.token != "" && r.URL.Path == "/auth/token" {
		body = s.token
	}
	if s.denied && r.URL.Path == "/auth/token" {
		status, body = http.StatusBadRequest, `{"error":"access_denied","error_description":"the user denied the request"}`
	}
	if r.URL.Path == "/auth/token" && time.Now().Before(s.approvedAt) {
		status, body = http.StatusBadRequest, `{"error":"authorization_pending"}`
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
}

func TestDeviceLoginUsesTheServerEndpointsAndTheCLIClient(t *testing.T) {
	server := &fakeDeviceServer{}
	httpClient := &http.Client{Transport: server}
	svc, storage := newRefreshServiceAt(t, httpClient, refreshTestAuthBase, &Credentials{})
	svc.deviceClient = NewDeviceAuthClient(httpClient, svc.configProvider)

	var shown []string
	if err := svc.Login(context.Background(), DeviceLogin{}, func(m string) { shown = append(shown, m) }); err != nil {
		t.Fatal(err)
	}

	if want := []string{"/auth/device-authorization", "/auth/token"}; strings.Join(server.paths, ",") != strings.Join(want, ",") {
		t.Fatalf("paths = %v, want %v", server.paths, want)
	}
	for i, form := range server.forms {
		if form.Get("client_id") != defaultCLIClientID {
			t.Fatalf("call %d client_id = %q, want the CLI client", i, form.Get("client_id"))
		}
		if server.dpop[i] == "" {
			t.Fatalf("call %d has no DPoP proof", i)
		}
	}
	if form := server.forms[1]; form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:device_code" || form.Get("device_code") != "dc" {
		t.Fatalf("token form = %v", form)
	}
	if !strings.Contains(strings.Join(shown, ""), "ABCD-1234") {
		t.Fatalf("instructions %q do not carry the user code", shown)
	}
	if storage.creds.AccessToken != "a" || storage.creds.RefreshToken != "r" {
		t.Fatalf("stored credentials = %+v", storage.creds)
	}
}

func TestDeviceLoginStopsAtOnceWhenDeniedInTheBrowser(t *testing.T) {
	server := &fakeDeviceServer{denied: true}
	httpClient := &http.Client{Transport: server}
	svc, storage := newRefreshServiceAt(t, httpClient, refreshTestAuthBase, &Credentials{})
	svc.deviceClient = NewDeviceAuthClient(httpClient, svc.configProvider)

	err := svc.Login(context.Background(), DeviceLogin{}, func(string) {})
	if err == nil || !strings.Contains(err.Error(), "denied in the browser") {
		t.Fatalf("error = %v, want it to say the sign-in was denied", err)
	}
	if got := strings.Join(server.paths, ","); got != "/auth/device-authorization,/auth/token" {
		t.Fatalf("paths = %s, want one poll and no more", got)
	}
	if storage.creds.AccessToken != "" {
		t.Fatalf("stored credentials = %+v, want none", storage.creds)
	}
}

func TestDeviceLoginWaitsAsLongAsTheLinkWorks(t *testing.T) {
	for name, tc := range map[string]struct {
		approvedAfter time.Duration
		wantErr       string
	}{
		"approved near the end":   {approvedAfter: 9*time.Minute + 30*time.Second},
		"approved after it ended": {approvedAfter: 11 * time.Minute, wantErr: "sign-in link expired"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				server := &fakeDeviceServer{approvedAt: start.Add(tc.approvedAfter)}
				httpClient := &http.Client{Transport: server}
				svc, storage := newRefreshServiceAt(t, httpClient, refreshTestAuthBase, &Credentials{})
				svc.deviceClient = NewDeviceAuthClient(httpClient, svc.configProvider)

				err := svc.Login(context.Background(), DeviceLogin{}, func(string) {})
				if tc.wantErr == "" {
					if err != nil || storage.creds.AccessToken != "a" {
						t.Fatalf("error = %v, stored credentials = %+v, want a sign-in", err, storage.creds)
					}
					return
				}
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
				if waited := time.Since(start); waited > 10*time.Minute {
					t.Fatalf("waited %s, longer than the link works", waited)
				}
			})
		})
	}
}

const (
	eventScopes      = "endpoint:read message:read subscription:read subscription:write"
	listenerEndpoint = "port1/principals/fixture/endpoints/cli-0000000000000000000000000000000000000000000000000000000000000001"
)

func listenerToken(scopes, id string) string {
	return `{"access_token":"paired","refresh_token":"new","token_type":"DPoP","expires_in":3600,"scope":"` + scopes + `","listener_endpoint_id":"` + id + `"}`
}

func TestEventGrantSurvivesRefresh(t *testing.T) {
	for _, tc := range []struct {
		send  bool
		scope string
	}{{false, eventScopes}, {true, eventScopes + " message:send"}} {
		server := &fakeDeviceServer{token: listenerToken(tc.scope, listenerEndpoint)}
		client := &http.Client{Transport: server}
		svc, storage := newRefreshServiceAt(t, client, refreshTestAuthBase, &Credentials{})
		svc.deviceClient = NewDeviceAuthClient(client, svc.configProvider)
		if err := svc.Login(t.Context(), DeviceLogin{Events: true, AllowSend: tc.send}, nil); err != nil {
			t.Fatal(err)
		}
		if server.forms[0].Get("scope") != tc.scope || storage.creds.ListenerID != listenerEndpoint || storage.creds.AllowSend != tc.send {
			t.Fatal("login requested or stored wrong grant")
		}
		key := storage.creds.DPoPPrivateKey
		if err := svc.RefreshToken(t.Context()); err != nil {
			t.Fatal(err)
		}
		if storage.creds.ListenerID != listenerEndpoint || key == "" || key != storage.creds.DPoPPrivateKey || server.dpop[2] == "" {
			t.Fatal("refresh lost the pairing")
		}
		server.token = listenerToken(tc.scope, strings.Replace(listenerEndpoint, "0001", "0002", 1))
		if err := svc.RefreshToken(t.Context()); err == nil || storage.creds.ListenerID != listenerEndpoint {
			t.Fatal("accepted another installation")
		}
	}
}

func TestEventGrantDoesNotReplaceLoginOnMismatch(t *testing.T) {
	for _, token := range []string{"", listenerToken(eventScopes, ""), listenerToken("endpoint:read", listenerEndpoint), listenerToken(eventScopes+" message:send", listenerEndpoint)} {
		server := &fakeDeviceServer{token: token}
		client := &http.Client{Transport: server}
		svc, storage := newRefreshServiceAt(t, client, refreshTestAuthBase, &Credentials{AccessToken: "old"})
		svc.deviceClient = NewDeviceAuthClient(client, svc.configProvider)
		if err := svc.Login(t.Context(), DeviceLogin{Events: true}, nil); err == nil || storage.creds.AccessToken != "old" {
			t.Fatal("wrong grant replaced existing credentials")
		}
	}
}
