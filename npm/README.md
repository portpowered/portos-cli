# @portpowered/cli

`port` is the command line interface for [Port OS](https://portoperatingsystem.com),
a cloud operating system for your connected devices.

```bash
npx @portpowered/cli --help          # run it once
npm install -g @portpowered/cli      # or install the port command
port auth login
port endpoint list
port endpoint query --type LIGHT     # find devices
```

Give an SDK or a script the signed-in user's access token:

```bash
export PORTOS_ACCESS_TOKEN=$(port auth token)
```

The package runs a prebuilt binary for Linux, macOS and Windows on x64 and arm64.
npm installs only the binary for your platform, as an optional dependency, so do
not install with `--omit=optional`. Nothing downloads at install time.

Source, release binaries and documentation: https://github.com/portpowered/portos-cli
