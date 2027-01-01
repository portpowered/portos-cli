package linkedaccount

import (
	"testing"

	"github.com/portpowered/portos-cli/internal/api"
)

func TestReportsState(t *testing.T) {
	for _, test := range []struct {
		plugin, namespace, name string
		want                    bool
	}{
		{devicePlugin, api.INTERFACE_PORTOS_POWER, "power", true},
		{sonosPlugin, "", "", true},
		{sonosPlugin, api.INTERFACE_PORTOS_MEDIA_PLAYER, "playback-state", true},
		{sonosPlugin, api.INTERFACE_PORTOS_SPEAKER, "", true},
		{sonosPlugin, api.INTERFACE_PORTOS_MEDIA_PLAYER, "now-playing", false},
		{sonosPlugin, api.INTERFACE_PORTOS_POWER, "power", false},
		{tuyaPlugin, api.INTERFACE_PORTOS_POWER, "power", false},
	} {
		if got := ReportsState(test.plugin, test.namespace, test.name); got != test.want {
			t.Errorf("ReportsState(%q, %q, %q) = %v", test.plugin, test.namespace, test.name, got)
		}
	}
}
