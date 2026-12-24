package upgrade

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
)

// Method is how the running binary was installed, which decides who may replace it.
type Method string

// The install methods.
const (
	// MethodBinary is a release binary the user downloaded. Only this one is swapped in place.
	MethodBinary Method = "binary"
	// MethodPackage is a binary inside a node_modules folder, which npm, pnpm, yarn or bun manages.
	MethodPackage Method = "package-manager"
	// MethodGo is a binary that `go install` built from a release.
	MethodGo Method = "go-install"
	// MethodDevelopment is a local build of any other commit.
	MethodDevelopment Method = "development"
)

const windows = "windows"

// Install is the running binary.
type Install struct {
	Method Method
	// Path is the file itself, with symlinks resolved.
	Path string
	// Version is zero for a development build.
	Version Version
}

// CurrentInstall describes the running binary. stamped is the version its build was given.
func CurrentInstall(stamped string) (Install, error) {
	path, err := os.Executable()
	if err != nil {
		return Install{}, fmt.Errorf("could not find the running port binary: %w", err)
	}
	if path, err = filepath.EvalSymlinks(path); err != nil {
		return Install{}, fmt.Errorf("could not find the running port binary: %w", err)
	}
	module := ""
	if info, ok := debug.ReadBuildInfo(); ok {
		module = info.Main.Version
	}
	return describeInstall(path, stamped, module), nil
}

// describeInstall tells the methods apart: release binaries are stamped with their version, and
// `go install` leaves the stamp at its default and records the module version instead.
func describeInstall(path, stamped, module string) Install {
	if version, ok := ParseVersion(stamped); ok {
		if strings.Contains(filepath.ToSlash(path), "/node_modules/@portpowered/cli-") {
			return Install{Method: MethodPackage, Path: path, Version: version}
		}
		return Install{Method: MethodBinary, Path: path, Version: version}
	}
	if version, ok := ParseVersion(module); ok && stamped == "dev" {
		return Install{Method: MethodGo, Path: path, Version: version}
	}
	return Install{Method: MethodDevelopment, Path: path}
}

// Command is what the user runs to move this install to target. A zero target is the latest release.
func (i Install) Command(target Version) string {
	switch i.Method {
	case MethodPackage:
		tag := "latest"
		if !target.IsZero() {
			tag = strings.TrimPrefix(target.String(), "v")
		}
		return packageCommand(filepath.ToSlash(i.Path)) + " @portpowered/cli@" + tag
	case MethodGo:
		tag := "latest"
		if !target.IsZero() {
			tag = target.String()
		}
		return "go install github.com/portpowered/portos-cli/cmd/port@" + tag
	case MethodBinary:
		if target.IsZero() {
			return "port upgrade"
		}
		return "port upgrade " + target.String()
	default:
		return ""
	}
}

// packageCommand picks the package manager by the folder it keeps its packages in.
func packageCommand(path string) string {
	switch {
	case strings.Contains(path, "/_npx/"):
		return "npx"
	case strings.Contains(path, "/.pnpm/"):
		return "pnpm add -g"
	case strings.Contains(path, "/.bun/"):
		return "bun add -g"
	case strings.Contains(strings.ToLower(path), "/yarn/"):
		return "yarn global add"
	default:
		return "npm install -g"
	}
}
