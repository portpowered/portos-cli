package api

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// spaces is a body that never ends; JSON allows the padding.
type spaces struct{}

func (spaces) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

func TestHandleResponse_RefusesAnOversizedBody(t *testing.T) {
	client := newTestClientWithTransport(t, nil)
	answer := func(padding int64) error {
		body := io.MultiReader(io.LimitReader(spaces{}, padding), strings.NewReader("{}"))
		return client.handleResponse(&http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body)}, &struct{}{})
	}
	if err := answer(maxResponseBody - 2); err != nil {
		t.Errorf("a body at the limit: %v", err)
	}
	if err := answer(maxResponseBody); err == nil || !strings.Contains(err.Error(), "larger than 64 MB") {
		t.Errorf("a body over the limit: err = %v", err)
	}
}
