package commandtest

import (
	"bytes"
	"context"
	"io"
	"sync"

	"github.com/portpowered/portos-cli/internal/auth"
	"github.com/portpowered/portos-cli/internal/logging"
	"go.uber.org/zap"
)

// Writer captures stdout and stderr.
type Writer struct {
	Out    *bytes.Buffer
	stderr *bytes.Buffer
}

func NewWriter() *Writer {
	return &Writer{Out: &bytes.Buffer{}, stderr: &bytes.Buffer{}}
}

func (w *Writer) Stdout() io.Writer { return w.Out }

func (w *Writer) Stderr() io.Writer { return w.stderr }

type RecordingFormatter struct {
	JSON    bool
	Printed []interface{}
}

func (r *RecordingFormatter) Print(data interface{}) error {
	r.Printed = append(r.Printed, data)
	return nil
}

func (r *RecordingFormatter) PrintError(error) error { return nil }

func (r *RecordingFormatter) IsJSON() bool { return r.JSON }

func (r *RecordingFormatter) IsQuiet() bool { return false }

type DirResolver string

func (d DirResolver) ConfigDir() string { return string(d) }

// LockedFormatter captures output
type LockedFormatter struct {
	Mu      sync.Mutex
	Outputs []interface{}
	JSON    bool
	quiet   bool
}

func (f *LockedFormatter) Print(data interface{}) error {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	f.Outputs = append(f.Outputs, data)
	return nil
}

func (f *LockedFormatter) PrintError(err error) error { return nil }

func (f *LockedFormatter) IsJSON() bool { return f.JSON }

func (f *LockedFormatter) IsQuiet() bool { return f.quiet }

// mockAuthService implements auth.Service
type SignedInAuth struct{}

func (m *SignedInAuth) GetAccessToken(ctx context.Context) (string, error) {
	return "test-token", nil
}

func (m *SignedInAuth) SetToken(ctx context.Context, token string) error { return nil }

func (m *SignedInAuth) IsAuthenticated(ctx context.Context) (bool, error) { return true, nil }

func (m *SignedInAuth) Login(ctx context.Context, clientID string, handler auth.LoginMessageHandler) error {
	return nil
}

func (m *SignedInAuth) Logout(context.Context) (bool, error) { return false, nil }

func (m *SignedInAuth) BrowserLogin(ctx context.Context, handler auth.LoginMessageHandler) error {
	return nil
}

func (m *SignedInAuth) RefreshToken(ctx context.Context) error { return nil }

func (m *SignedInAuth) GetPrincipalPathFromToken(ctx context.Context) (string, string, string, error) {
	return "port1", "users", "test", nil
}

func NewLogger() *logging.LoggerRef {
	ref := logging.NewLoggerRef()
	ref.Set(zap.NewNop())
	return ref
}
