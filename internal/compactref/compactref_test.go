package compactref

import "testing"

const (
	principal = "port1/principals/01900000-0000-7000-8000-0000000000aa"
	fullID    = principal + "/endpoints/01900000-0000-7000-8000-000000000001"
	shortID   = "me/ep/AZAAAAAAcACAAAAAAAAAAQ"
)

func TestExpandReadsEveryShortSpelling(t *testing.T) {
	for ref, want := range map[string]string{
		shortID:                        fullID,
		"ep/AZAAAAAAcACAAAAAAAAAAQ":    fullID,
		"g/AZAAAAAAcACAAAAAAAAAAQ":     principal + "/endpoint-groups/01900000-0000-7000-8000-000000000001",
		"0/ep/AZAAAAAAcACAAAAAAAAAAQ":  "port1/systems/zero/endpoints/01900000-0000-7000-8000-000000000001",
		"0/pl/matter":                  "port1/systems/zero/plugins/matter",
		"0/pl/~aaaaaaaaaaaaaaaaaaaaaa": "port1/systems/zero/plugins/aaaaaaaaaaaaaaaaaaaaaa",
		fullID:                         fullID,
		"kitchen-lamp":                 "kitchen-lamp",
		"power/turn-on":                "power/turn-on",
	} {
		got, err := Expand(ref, principal)
		if err != nil || got != want {
			t.Errorf("Expand(%q) = %q, %v; want %q", ref, got, err, want)
		}
	}
}

func TestExpandRefusesAMalformedShortID(t *testing.T) {
	for _, ref := range []string{"me/ep/tooshort", "ep/tooshort", "me/zz/AZAAAAAAcACAAAAAAAAAAQ", "me/ep/", "0/ep/"} {
		if got, err := Expand(ref, principal); err == nil {
			t.Errorf("Expand(%q) = %q, want an error", ref, got)
		}
	}
	if _, err := Expand(shortID, ""); err == nil {
		t.Error("an unknown principal must not expand me")
	}
}

func TestShortenIsTheInverseOfExpand(t *testing.T) {
	if got := Shorten(fullID, principal); got != shortID {
		t.Fatalf("Shorten = %q", got)
	}
	foreign := "port1/principals/someone/endpoints/01900000-0000-7000-8000-000000000001"
	for _, id := range []string{foreign, "kitchen-lamp", principal + "/endpoints/not-a-uuid"} {
		if got := Shorten(id, principal); got != id {
			t.Errorf("Shorten(%q) = %q, want it unchanged", id, got)
		}
	}
}

func TestExpandInterfaceTakesBareNames(t *testing.T) {
	full := "port1/systems/zero/capability-interfaces/power"
	if ExpandInterface("power") != full || ExpandInterface(full) != full {
		t.Fatal("interface names must expand once")
	}
}
