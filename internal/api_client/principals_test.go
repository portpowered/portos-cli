package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPrincipalDeleteSendsTheVersionAndAKeyToTheKeyPath(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodDelete || r.URL.Path != "/principals/0192-key" || r.Header.Get("If-Match") != `"v3"` || r.Header.Get("Idempotency-Key") == "" {
			t.Errorf("unexpected erase transport: %s %s %v", r.Method, r.URL.Path, r.Header)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	client, _ := newTestClient(t, server.URL)

	if err := (&PrincipalsClientImpl{client: client}).Delete(t.Context(), "port1/principals/0192-key", `"v3"`); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("expected one request, got %d", calls)
	}
}
