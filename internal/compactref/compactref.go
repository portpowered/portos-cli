// Package compactref converts between full resource IDs and the short references Port OS prints, such
// as me/ep/AZAAAAAAcACAAAAAAAAAAQ. It mirrors the backend's grammar
// (backend/internal/platform/data_types/identifiers/compact.go) because the REST API takes full IDs only.
package compactref

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

const (
	ownerMe    = "me"
	ownerZero  = "0"
	systemZero = "port1/systems/zero"
	uuidBytes  = 16

	// capabilityInterfaces is the resource kind of the interfaces an endpoint offers.
	capabilityInterfaces = "capability-interfaces"
)

// kinds maps a short resource kind to its full one. The interface and operation kinds are left out:
// their IDs are names, which the CLI takes bare or in full.
var kinds = map[string]string{
	"ep": "endpoints", "g": "endpoint-groups", "r": "routes", "gr": "endpoint-group-routes",
	"pl": "plugins", "al": "auth-links", "sub": "subscriptions", "req": "message-requests",
	"fl": "flows", "sim": "endpoint-simulators", "acl": "access-control-rules", "con": "connections",
}

// IsShort reports whether ref is written as a short reference: me/<kind>/<id>, 0/<kind>/<id>, or
// <kind>/<id> for one of the caller's own resources.
func IsShort(ref string) bool {
	_, _, _, ok := split(ref)
	return ok
}

// Expand returns the full ID ref stands for, with me read as principal (port1/principals/<id>). A
// reference that is not short is returned unchanged.
func Expand(ref, principal string) (string, error) {
	owner, kind, id, ok := split(ref)
	if !ok {
		return ref, nil
	}
	full, known := kinds[kind]
	if !known {
		return "", fmt.Errorf("%q is not a known short ID: %q is not a resource kind", ref, kind)
	}
	ownerID := systemZero
	if owner == ownerMe {
		if principal == "" {
			return "", fmt.Errorf("%q names one of your own resources, but the signed-in principal is unknown", ref)
		}
		ownerID = principal
	}
	resourceID, err := expandResourceID(owner, id)
	if err != nil {
		return "", fmt.Errorf("%q is not a valid short ID: %w", ref, err)
	}
	return ownerID + "/" + full + "/" + resourceID, nil
}

// Shorten returns the short reference of a full ID owned by principal or by system zero, and id
// unchanged when it has none.
func Shorten(id, principal string) string {
	parts := strings.Split(id, "/")
	if len(parts) != 5 {
		return id
	}
	owner := ""
	switch strings.Join(parts[:3], "/") {
	case systemZero:
		owner = ownerZero
	case principal:
		owner = ownerMe
	default:
		return id
	}
	resource, err := uuid.Parse(parts[4])
	if err != nil || resource.String() != parts[4] {
		return id
	}
	for short, full := range kinds {
		if full == parts[3] {
			return owner + "/" + short + "/" + base64.RawURLEncoding.EncodeToString(resource[:])
		}
	}
	return id
}

// ExpandInterface returns the full ID of a capability interface given by its bare name, such as power.
// Any other spelling is returned unchanged.
func ExpandInterface(name string) string {
	if name == "" || strings.Contains(name, "/") {
		return name
	}
	return systemZero + "/" + capabilityInterfaces + "/" + name
}

func split(ref string) (owner, kind, id string, ok bool) {
	parts := strings.Split(ref, "/")
	switch {
	case len(parts) == 3 && (parts[0] == ownerMe || parts[0] == ownerZero):
		return parts[0], parts[1], parts[2], true
	case len(parts) == 2:
		if _, known := kinds[parts[0]]; known {
			return ownerMe, parts[0], parts[1], true
		}
	}
	return "", "", "", false
}

// expandResourceID decodes the base64url UUID of a short reference. System zero also has resources
// with plain names: a ~ marks one that would otherwise read as an encoded UUID.
func expandResourceID(owner, id string) (string, error) {
	if owner == ownerZero && strings.HasPrefix(id, "~") {
		return strings.TrimPrefix(id, "~"), nil
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(id)
	if err == nil && len(raw) == uuidBytes {
		resource, err := uuid.FromBytes(raw)
		if err != nil {
			return "", err
		}
		return resource.String(), nil
	}
	if owner == ownerZero && id != "" && len(id) != 22 && !strings.Contains(id, "=") {
		return id, nil
	}
	return "", fmt.Errorf("its last part must be the 22 characters Port OS prints")
}
