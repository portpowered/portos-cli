package transport

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/endpointid"
	"github.com/portpowered/portos-cli/internal/flags"
	"github.com/portpowered/portos-cli/internal/host"
	"github.com/portpowered/portos-cli/internal/hostclient"
	"github.com/portpowered/portos-cli/internal/services/holds"
)

// LeaseEnv names the environment variable that carries a hold lease when
// --lease is not given.
const LeaseEnv = "PORTOS_LEASE"

// kindNamespaces are the capability namespaces each hold kind covers.
var kindNamespaces = map[string][]string{
	"motion": {api.INTERFACE_PORTOS_REMOTE_CONTROL},
	"camera": {api.INTERFACE_PORTOS_SNAPSHOT, api.INTERFACE_PORTOS_MEDIA_PLAYER, api.INTERFACE_PORTOS_RTC_SESSION},
}

type resolver struct {
	configDir func() (string, error)
	lease     func() string
	cloud     Sender
	dial      func(ctx context.Context, configDir string) (hostAPI, error)
}

// NewResolver returns the Resolver the commands use. It looks for a running
// session host but never starts one.
func NewResolver(configProvider *config.ManagerProvider, client apiclient.Client, global *flags.GlobalFlags) Resolver {
	return &resolver{
		configDir: func() (string, error) {
			manager, err := configProvider.GetManager()
			if err != nil {
				return "", err
			}
			return manager.ConfigDir(), nil
		},
		lease: func() string {
			if global != nil && global.Lease != "" {
				return global.Lease
			}
			return os.Getenv(LeaseEnv)
		},
		cloud: Cloud(client),
		dial:  dialHost,
	}
}

func dialHost(ctx context.Context, configDir string) (hostAPI, error) {
	return hostclient.Dial(ctx, configDir)
}

// For returns the host sender when a live hold on the endpoint covers the
// message (its namespace, or for go-to-point the message itself), even if no lease was given: the host then answers
// hold_lease_required instead of the cloud racing the hold.
//
// A lease means "I operate under a hold". With a lease and a namespace a hold
// covers, the cloud is never an answer: when no live hold matches, the sender
// refuses with hold_ended (an ended hold on the endpoint is known) or
// hold_not_found (no host, or no hold), so a stale lease cannot drive the
// robot unheld. Everything else goes to the cloud.
func (r *resolver) For(ctx context.Context, endpointID, namespace, name string) (Sender, error) {
	dir, err := r.configDir()
	if err != nil {
		return nil, err
	}
	lease := r.lease()
	leased := lease != "" && coveredNamespace(namespace, name)
	hostConn, err := r.dial(ctx, dir)
	if errors.Is(err, hostclient.ErrNotRunning) {
		return r.noLiveHold(leased, endpointID, nil), nil
	}
	if err != nil {
		return nil, err
	}
	holds, err := hostConn.ListHolds(ctx)
	if errors.Is(err, hostclient.ErrNotRunning) || errors.Is(err, hostclient.ErrRouteNotServed) {
		return r.noLiveHold(leased, endpointID, nil), nil // the host went away, or serves no holds
	}
	if err != nil {
		return nil, err
	}
	_, keyed := endpointid.Key(endpointID)
	var ended *host.HoldStatus // the newest ended hold on the endpoint
	for _, hold := range holds {
		if !covers(hold.Kinds, namespace, name) {
			continue
		}
		if hold.State == host.StateEnded {
			if endpointid.Same(hold.EndpointID, endpointID) {
				ended = &hold
			}
			continue
		}
		// An id with no local key (an alias) cannot be matched to a hold, so
		// fail safe toward any live hold: the host refuses with a typed error
		// instead of the cloud racing the hold's session.
		if !keyed || endpointid.Same(hold.EndpointID, endpointID) {
			return &hostSender{host: hostConn, lease: lease}, nil
		}
	}
	return r.noLiveHold(leased, endpointID, ended), nil
}

// noLiveHold is the sender when no live hold matches: the cloud, unless the
// caller holds a lease.
func (r *resolver) noLiveHold(leased bool, endpointID string, ended *host.HoldStatus) Sender {
	if !leased {
		return r.cloud
	}
	if ended != nil {
		var ending host.EndingStatus
		if ended.Ending != nil {
			ending = *ended.Ending
		}
		deadMan := time.Duration(ended.DeadManSeconds) * time.Second
		message := holds.EndedText(ended.ID, holds.Reason(ending.Reason), ending.At, ending.Detail, deadMan)
		return &refusingSender{endpointID: endpointID, code: holds.CodeHoldEnded, message: message}
	}
	return &refusingSender{endpointID: endpointID, code: host.CodeHoldNotFound, message: "no live hold on " + endpointID + " is running; open one with `port session`"}
}

// kindMessages are single messages a hold kind covers in a namespace the kind
// does not cover as a whole: go-to-point is the motion hold's, while the rest
// of the robotic-vacuum-cleaner messages (return-to-dock, say) take the cloud path. The camera
// hold likewise covers step-ptz, move-ptz and stop-ptz alone, since PTZ needs the hold's own session.
var kindMessages = map[string][]struct{ namespace, name string }{
	"motion": {{api.INTERFACE_PORTOS_ROBOTIC_VACUUM_CLEANER, api.INTERFACE_PORTOS_ROBOTIC_VACUUM_CLEANER_GO_TO_POINT}},
	"camera": {
		{api.INTERFACE_PORTOS_CAMERA, api.INTERFACE_PORTOS_CAMERA_STEP_PTZ},
		{api.INTERFACE_PORTOS_CAMERA, api.INTERFACE_PORTOS_CAMERA_MOVE_PTZ},
		{api.INTERFACE_PORTOS_CAMERA, api.INTERFACE_PORTOS_CAMERA_STOP_PTZ},
	},
}

func coveredNamespace(namespace, name string) bool {
	for kind := range kindNamespaces {
		if covers([]string{kind}, namespace, name) {
			return true
		}
	}
	for kind := range kindMessages {
		if covers([]string{kind}, namespace, name) {
			return true
		}
	}
	return false
}

func covers(kinds []string, namespace, name string) bool {
	for _, kind := range kinds {
		for _, ns := range kindNamespaces[kind] {
			if ns == namespace {
				return true
			}
		}
		for _, m := range kindMessages[kind] {
			if m.namespace == namespace && m.name == name {
				return true
			}
		}
	}
	return false
}
