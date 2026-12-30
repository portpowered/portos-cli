//go:build wireinject
// +build wireinject

//go:generate wire

package wire

import (
	"net/http"

	"github.com/google/wire"
	api "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/auth"
	"github.com/portpowered/portos-cli/internal/cli"
	accesscli "github.com/portpowered/portos-cli/internal/cli/access"
	accountcli "github.com/portpowered/portos-cli/internal/cli/account"
	credentialcli "github.com/portpowered/portos-cli/internal/cli/credential"
	droidcli "github.com/portpowered/portos-cli/internal/cli/droid"
	endpointcli "github.com/portpowered/portos-cli/internal/cli/endpoint"
	flowcli "github.com/portpowered/portos-cli/internal/cli/flows"
	groupcli "github.com/portpowered/portos-cli/internal/cli/group"
	hostcli "github.com/portpowered/portos-cli/internal/cli/host"
	linkedaccountcli "github.com/portpowered/portos-cli/internal/cli/linkedaccount"
	mediacli "github.com/portpowered/portos-cli/internal/cli/media"
	messagecli "github.com/portpowered/portos-cli/internal/cli/message"
	motioncli "github.com/portpowered/portos-cli/internal/cli/motion"
	routecli "github.com/portpowered/portos-cli/internal/cli/route"
	servecli "github.com/portpowered/portos-cli/internal/cli/serve"
	sessioncli "github.com/portpowered/portos-cli/internal/cli/session"
	simulatorcli "github.com/portpowered/portos-cli/internal/cli/simulator"
	subscriptioncli "github.com/portpowered/portos-cli/internal/cli/subscriptions"
	upgradecli "github.com/portpowered/portos-cli/internal/cli/upgrade"
	accesscommands "github.com/portpowered/portos-cli/internal/commands/access"
	accountcommands "github.com/portpowered/portos-cli/internal/commands/account"
	avatarcommands "github.com/portpowered/portos-cli/internal/commands/avatar"
	bridgecommands "github.com/portpowered/portos-cli/internal/commands/bridge"
	capturecommands "github.com/portpowered/portos-cli/internal/commands/capture"
	credentialcommands "github.com/portpowered/portos-cli/internal/commands/credential"
	droidcommands "github.com/portpowered/portos-cli/internal/commands/droid"
	endpointcommands "github.com/portpowered/portos-cli/internal/commands/endpoint"
	flowcommands "github.com/portpowered/portos-cli/internal/commands/flows"
	groupcommands "github.com/portpowered/portos-cli/internal/commands/group"
	linkedaccountcommands "github.com/portpowered/portos-cli/internal/commands/linkedaccount"
	messagecommands "github.com/portpowered/portos-cli/internal/commands/message"
	motioncommands "github.com/portpowered/portos-cli/internal/commands/motion"
	playaudiocommands "github.com/portpowered/portos-cli/internal/commands/playaudio"
	recordcommands "github.com/portpowered/portos-cli/internal/commands/record"
	routecommands "github.com/portpowered/portos-cli/internal/commands/route"
	servecommands "github.com/portpowered/portos-cli/internal/commands/serve"
	sessioncommands "github.com/portpowered/portos-cli/internal/commands/session"
	simulatorcommands "github.com/portpowered/portos-cli/internal/commands/simulator"
	subscriptioncommands "github.com/portpowered/portos-cli/internal/commands/subscriptions"
	upgradecommands "github.com/portpowered/portos-cli/internal/commands/upgrade"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/flags"
	"github.com/portpowered/portos-cli/internal/http_client"
	"github.com/portpowered/portos-cli/internal/logging"
	"github.com/portpowered/portos-cli/internal/output"
	"github.com/portpowered/portos-cli/internal/transport"
)

// ConfigSet provides configuration-related dependencies.
// ManagerProvider is created with a ConfigDirResolver (bound from *flags.GlobalFlags in wire.Build)
// so the config directory is resolved after CLI flags are parsed; the manager is created once on first use.
var ConfigSet = wire.NewSet(
	config.NewManagerProvider,
)

// LoggerSet provides logging-related dependencies. The logger is configured
// from CLI flags in RootCommand.PersistentPreRun after Cobra parses flags.
var LoggerSet = wire.NewSet(
	logging.NewLoggerRef,
)

// AuthSet provides authentication-related dependencies
var AuthSet = wire.NewSet(
	auth.NewTokenStorage,
	auth.NewDeviceAuthClient,
	auth.NewBrowserAuthClient,
	auth.NewService,
	auth.NewExecRunner,
	auth.NewOperatorLogin,
)

// FlagsSet provides global flags dependencies
var FlagsSet = wire.NewSet(
	flags.NewGlobalFlags,
)

var CommandsSet = wire.NewSet(
	capturecommands.NewRecorder,
	accountcommands.NewInitCommand,
	accountcommands.NewStatusCommand,
	upgradecommands.NewUpgradeCommand,
	upgradecommands.NewNotifier,
	accountcommands.NewAuthCommand,
	endpointcommands.NewEndpointCommand,
	groupcommands.NewGroupCommand,
	messagecommands.NewMessageCommand,
	recordcommands.NewSnapshotCommand,
	recordcommands.NewRecordCommand,
	bridgecommands.NewBridgeCommand,
	avatarcommands.NewAvatarCommand,
	motioncommands.NewMoveCommand,
	playaudiocommands.NewPlayAudioCommand,
	accesscommands.NewRulesCommand,
	accesscommands.NewEstablishCommand,
	accesscommands.NewPrincipalsCommand,
	accountcommands.NewOperatorAuthCommand,
	servecommands.NewServeCommand,
	sessioncommands.NewSessionCommand,
	credentialcommands.NewInputReader,
	subscriptioncommands.NewCommand,
	linkedaccountcommands.NewCommand,
	routecommands.NewRouteCommand,
	simulatorcommands.NewSimulatorCommand,
	droidcommands.NewDroidCommand,
	flowcommands.NewCommand,
	credentialcommands.NewTokenCommand,
	credentialcommands.NewOAuthClientCommand,
	credentialcommands.NewSecretCommand,
)

var CliSet = wire.NewSet(
	wire.Struct(new(cli.Router), "*"),
	accountcli.NewInitCommand,
	accountcli.NewStatusCommand,
	upgradecli.NewUpgradeCommand,
	accountcli.NewAuthCommand,
	accountcli.NewAuthSetTokenCommand,
	accountcli.NewAuthLoginCommand,
	accountcli.NewAuthTokenCommand,
	endpointcli.NewEndpointCommand,
	endpointcli.NewEndpointListCommand,
	endpointcli.NewEndpointShowCommand,
	endpointcli.NewEndpointAttributeCommand,
	groupcli.NewGroupCommand,
	groupcli.NewGroupListCommand,
	groupcli.NewGroupRoutesCommand,
	messagecli.NewMessageCommand,
	mediacli.NewSnapshotCommand,
	mediacli.NewRecordCommand,
	mediacli.NewBridgeCommand,
	mediacli.NewAvatarCommand,
	motioncli.NewMoveCliCommand,
	mediacli.NewPlayAudioCliCommand,
	messagecli.NewListCommandsCliCommand,
	accesscli.NewRulesCommand,
	accesscli.NewListRulesCommand,
	accesscli.NewCreateRuleCommand,
	accesscli.NewDeleteRuleCommand,
	accesscli.NewEstablishGroupCommand,
	accesscli.NewEstablishGrantCommand,
	accesscli.NewEstablishRevokeCommand,
	accesscli.NewEstablishCheckCommand,
	accesscli.NewEstablishListCommand,
	accesscli.NewPrincipalsGroupCommand,
	accesscli.NewPrincipalsListCommand,
	accesscli.NewPrincipalsDeleteCommand,
	sessioncli.NewSessionGroupCommand,
	sessioncli.NewSessionHoldCommand,
	sessioncli.NewSessionStatusCommand,
	sessioncli.NewSessionReleaseCommand,
	endpointcli.NewEndpointManageCommands,
	groupcli.NewGroupManageCommands,
	subscriptioncli.NewCommands,
	linkedaccountcli.NewCommands,
	routecli.NewRouteCommands,
	simulatorcli.NewSimulatorCommands,
	droidcli.NewDroidCommands,
	flowcli.NewCommands,
	credentialcli.NewTokenCommands,
	credentialcli.NewOAuthClientCommands,
	credentialcli.NewSecretCommands,
	servecli.NewServeCommand,
	hostcli.NewHostCommand,
	cli.NewRootCommand,
)

// TransportSet provides the resolver that picks cloud or session host per message.
var TransportSet = wire.NewSet(
	transport.NewResolver,
)

// OutputSet provides output formatting dependencies
var OutputSet = wire.NewSet(
	output.NewRootFormatter,
	output.NewHumanFormatter,
	output.NewJSONFormatter,
)

// APISet provides API client dependencies
var APISet = wire.NewSet(
	api.NewClient,
)

var HTTPClientSet = wire.NewSet(
	http_client.ProvideHTTPClient,
)

var CliWriterSet = wire.NewSet(
	output.NewCLIWriter,
)

// CLISet combines all dependency sets for CLI
var CLISet = wire.NewSet(
	cli.NewCLIApp,
	ConfigSet,
	LoggerSet,
	AuthSet,
	OutputSet,
	APISet,
	CliSet,
	FlagsSet,
	CommandsSet,
	TransportSet,
)

// InitializeCLI sets up dependencies for CLI using Wire
func InitializeCLI() (*cli.CLIApp, error) {
	wire.Build(
		HTTPClientSet,
		CliWriterSet,
		CLISet,
		wire.Bind(new(config.ConfigDirResolver), new(*flags.GlobalFlags)),
	)
	return &cli.CLIApp{}, nil
}

// Used to initialize the CLI but with test responses from the cloud
func InitializeMockCLI(httpClient *http.Client, cliWriter output.Writer) (*cli.CLIApp, error) {
	wire.Build(
		CLISet,
		wire.Bind(new(config.ConfigDirResolver), new(*flags.GlobalFlags)),
	)
	return &cli.CLIApp{}, nil
}
