package flags

import (
	"os"
	"path/filepath"
	"strings"
)

type GlobalFlags struct {
	OutputInJson  bool   // Output the results in JSON format rather the default format.
	QuietMode     bool   // Suppress all output
	VerboseMode   bool   // Enable verbose/debug output
	ConfigDirPath string // Override directory for Port OS CLI config (default: ~/.portos)
	Lease         string // Hold lease for messages to a held endpoint (default: $PORTOS_LEASE)
}

func NewGlobalFlags() *GlobalFlags {
	return &GlobalFlags{
		OutputInJson:  false,
		QuietMode:     false,
		VerboseMode:   false,
		ConfigDirPath: "",
	}
}

// ConfigDir returns the config directory override (empty means use default ~/.portos).
// Used by config.ManagerProvider to resolve the config directory after flags are parsed.
//
// A leading ~ is the home directory here too. Windows shells and --config-dir=~/x in a POSIX shell pass
// it on as is, and the login would end up in a folder named ~ that the next command does not look in.
func (f *GlobalFlags) ConfigDir() string {
	rest, tilde := strings.CutPrefix(f.ConfigDirPath, "~")
	if !tilde || (rest != "" && rest[0] != '/' && rest[0] != filepath.Separator) {
		return f.ConfigDirPath
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return f.ConfigDirPath
	}
	return filepath.Join(home, rest)
}
