package auth

import (
	"errors"
	"slices"
	"strings"

	"github.com/portpowered/portos-cli/internal/endpointid"
)

// DeviceLogin selects a dedicated event grant or the existing general device login.
type DeviceLogin struct {
	ClientID  string
	Events    bool
	AllowSend bool
}

func (login DeviceLogin) scopes() []string {
	if !login.Events {
		return nil
	}
	scopes := []string{"endpoint:read", "message:read", "subscription:read", "subscription:write"}
	if login.AllowSend {
		scopes = append(scopes, "message:send")
	}
	return scopes
}

// An older server may silently issue its default login despite the scope request.
// Do not save that login or accept a different permission set on refresh.
func (login DeviceLogin) validateGrant(token *TokenResponse) error {
	granted := strings.Fields(token.Scope)
	wanted := login.scopes()
	slices.Sort(granted)
	slices.Sort(wanted)
	if !slices.Equal(granted, wanted) {
		return errors.New("the server did not grant the requested listener permissions")
	}
	if !endpointid.FullListener(token.ListenerID) {
		return errors.New("the server did not return a paired listener endpoint")
	}
	return nil
}
