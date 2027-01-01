package cli

import (
	"github.com/portpowered/portos-cli/internal/cli/access"
	"github.com/portpowered/portos-cli/internal/cli/account"
	"github.com/portpowered/portos-cli/internal/cli/commandtree"
	"github.com/portpowered/portos-cli/internal/cli/credential"
	"github.com/portpowered/portos-cli/internal/cli/droid"
	"github.com/portpowered/portos-cli/internal/cli/endpoint"
	"github.com/portpowered/portos-cli/internal/cli/flows"
	"github.com/portpowered/portos-cli/internal/cli/group"
	"github.com/portpowered/portos-cli/internal/cli/host"
	"github.com/portpowered/portos-cli/internal/cli/linkedaccount"
	"github.com/portpowered/portos-cli/internal/cli/media"
	"github.com/portpowered/portos-cli/internal/cli/message"
	"github.com/portpowered/portos-cli/internal/cli/motion"
	"github.com/portpowered/portos-cli/internal/cli/route"
	"github.com/portpowered/portos-cli/internal/cli/serve"
	"github.com/portpowered/portos-cli/internal/cli/session"
	"github.com/portpowered/portos-cli/internal/cli/simulator"
	"github.com/portpowered/portos-cli/internal/cli/subscriptions"
	"github.com/portpowered/portos-cli/internal/cli/upgrade"
	"github.com/portpowered/portos-cli/internal/flags"
	"github.com/portpowered/portos-cli/internal/logging"
	"github.com/spf13/cobra"
)

// Router defines the routes and the wiring for all the routes.
type Router struct {
	LoggerRef *logging.LoggerRef
	Flags     *flags.GlobalFlags

	RootCommand *RootCommand

	InitCommand *account.InitCommand

	AuthCommand         *account.AuthCommand
	AuthSetTokenCommand *account.AuthSetTokenCommand
	AuthLoginCommand    *account.AuthLoginCommand
	AuthTokenCommand    *account.AuthTokenCommand

	StatusCommand *account.StatusCommand

	UpgradeCommand *upgrade.UpgradeCommand

	EndpointCommand          *endpoint.EndpointCommand
	EndpointListCommand      *endpoint.EndpointListCommand
	EndpointShowCommand      *endpoint.EndpointShowCommand
	EndpointAttributeCommand *endpoint.EndpointAttributeCommand

	GroupCommand       *group.GroupCommand
	GroupListCommand   *group.GroupListCommand
	GroupRoutesCommand *group.GroupRoutesCommand

	MessageCommand         *message.MessageCommand
	SnapshotCommand        *media.SnapshotCommand
	RecordCommand          *media.RecordCommand
	BridgeCommand          *media.BridgeCommand
	AvatarCommand          *media.AvatarCommand
	PlayAudioCliCommand    *media.PlayAudioCliCommand
	MoveCliCommand         *motion.MoveCliCommand
	ListCommandsCliCommand *message.ListCommandsCliCommand

	RulesCliCommand   *access.RulesCommand
	ListRulesCommand  *access.ListRulesCommand
	CreateRuleCommand *access.CreateRuleCommand
	DeleteRuleCommand *access.DeleteRuleCommand

	EstablishGroupCommand  *access.EstablishGroupCommand
	EstablishGrantCommand  *access.EstablishGrantCommand
	EstablishRevokeCommand *access.EstablishRevokeCommand
	EstablishCheckCommand  *access.EstablishCheckCommand
	EstablishListCommand   *access.EstablishListCommand

	PrincipalsGroupCommand  *access.PrincipalsGroupCommand
	PrincipalsListCommand   *access.PrincipalsListCommand
	PrincipalsDeleteCommand *access.PrincipalsDeleteCommand

	SessionGroupCommand   *session.SessionGroupCommand
	SessionHoldCommand    *session.SessionHoldCommand
	SessionStatusCommand  *session.SessionStatusCommand
	SessionReleaseCommand *session.SessionReleaseCommand

	EndpointManage *endpoint.EndpointManageCommands
	GroupManage    *group.GroupManageCommands
	Routes         *route.RouteCommands
	Subscriptions  *subscriptions.Commands
	LinkedAccounts *linkedaccount.Commands
	Simulators     *simulator.SimulatorCommands
	Droids         *droid.DroidCommands
	Flows          *flows.Commands
	Tokens         *credential.TokenCommands
	OAuthClients   *credential.OAuthClientCommands
	Secrets        *credential.SecretCommands

	ServeCommand *serve.ServeCommand
	HostCommand  *host.HostCommand
}

// Defines the overall routing structure of commands as part of the CLI application.
func (c Router) BuildRoot() *cobra.Command {
	root := commandtree.NewPath("port", c.RootCommand.Generate())

	root.AddCommand(commandtree.NewPath("init", c.InitCommand.Generate()))
	root.AddCommand(commandtree.NewPath("status", c.StatusCommand.Generate()))
	root.AddCommand(commandtree.NewPath("upgrade [version]", c.UpgradeCommand.Generate()))
	root.AddCommand(commandtree.NewPath("serve", c.ServeCommand.Generate()))
	root.AddCommand(commandtree.NewPath("__host", c.HostCommand.Generate()))

	c.addAuth(root)
	c.addEndpoints(root)
	c.addGroups(root)
	c.addRoutesAndSimulators(root)
	root.AddCommand(c.LinkedAccounts.Group())
	root.AddCommand(c.Subscriptions.Group())
	c.addMessages(root)
	c.addSessions(root)
	c.addDroids(root)
	root.AddCommand(c.Flows.Group())
	c.addRules(root)
	c.addCredentials(root)

	cmd := root.CreateCommand()
	cmd.PersistentFlags().BoolVarP(&c.Flags.OutputInJson, "json", "j", false, "Output in JSON format")
	cmd.PersistentFlags().BoolVarP(&c.Flags.QuietMode, "quiet", "q", false, "Suppress all output")
	cmd.PersistentFlags().BoolVarP(&c.Flags.VerboseMode, "verbose", "v", false, "Enable verbose/debug output")
	cmd.PersistentFlags().StringVarP(&c.Flags.ConfigDirPath, "config-dir", "C", "", "Directory for Port OS CLI config (default: ~/.portos)")
	cmd.PersistentFlags().StringVar(&c.Flags.Lease, "lease", "", "Hold lease for messages to a held endpoint (default: $PORTOS_LEASE)")
	// Pre-register --version with -V (uppercase) shorthand. Cobra's default shorthand is -v,
	// which conflicts with --verbose. Cobra skips adding its own version flag when one already exists.
	cmd.Flags().BoolP("version", "V", false, "Print the version number")

	return cmd
}

// addAuth adds the auth group.
func (c Router) addAuth(root commandtree.CommandPath) {
	authGroup := commandtree.NewPath("auth", c.AuthCommand.Generate())
	authGroup.AddCommand(commandtree.NewPath("set-token <token>", c.AuthSetTokenCommand.Generate()))
	authGroup.AddCommand(commandtree.NewPath("login", c.AuthLoginCommand.Generate()))
	authGroup.AddCommand(commandtree.NewPath("token", c.AuthTokenCommand.Generate()))
	authGroup.AddCommand(commandtree.NewPath("logout", c.AuthTokenCommand.GenerateLogout()))
	root.AddCommand(authGroup)
}

// addEndpoints adds the endpoint group.
func (c Router) addEndpoints(root commandtree.CommandPath) {
	endpointGroup := commandtree.NewPath("endpoint", c.EndpointCommand.Generate())
	endpointGroup.AddCommand(commandtree.NewPath("list", c.EndpointListCommand.Generate()))
	endpointGroup.AddCommand(commandtree.NewPath("query [query]", c.EndpointManage.Query()))
	endpointGroup.AddCommand(commandtree.NewPath("show <endpoint-id>", c.EndpointShowCommand.Generate()))
	endpointGroup.AddCommand(commandtree.NewPath("attribute <endpoint-id> <interface>/<attribute>", c.EndpointAttributeCommand.Generate()))
	endpointGroup.AddCommand(commandtree.NewPath("rename <endpoint-id> <name>", c.EndpointManage.Rename()))
	endpointGroup.AddCommand(commandtree.NewPath("enable <endpoint-id>", c.EndpointManage.Enable()))
	endpointGroup.AddCommand(commandtree.NewPath("disable <endpoint-id>", c.EndpointManage.Disable()))
	endpointGroup.AddCommand(commandtree.NewPath("merge <source-endpoint-id> <target-endpoint-id>", c.EndpointManage.Merge()))
	endpointGroup.AddCommand(commandtree.NewPath("delete <endpoint-id>", c.EndpointManage.Delete()))
	root.AddCommand(endpointGroup)
}

// addGroups adds the group group, with its provider routes.
func (c Router) addGroups(root commandtree.CommandPath) {
	groupGroup := commandtree.NewPath("group", c.GroupCommand.Generate())
	groupGroup.AddCommand(commandtree.NewPath("list", c.GroupListCommand.Generate()))
	groupGroup.AddCommand(commandtree.NewPath("show <group-id>", c.GroupManage.Show()))
	groupGroup.AddCommand(commandtree.NewPath("create <name> [endpoint-ids...]", c.GroupManage.Create()))
	groupGroup.AddCommand(commandtree.NewPath("rename <group-id> <name>", c.GroupManage.Rename()))
	groupGroup.AddCommand(commandtree.NewPath("add-members <group-id> <endpoint-ids...>", c.GroupManage.AddMembers()))
	groupGroup.AddCommand(commandtree.NewPath("remove-members <group-id> <endpoint-ids...>", c.GroupManage.RemoveMembers()))
	groupGroup.AddCommand(commandtree.NewPath("move-member <endpoint-id> <source-group-id> <target-group-id>", c.GroupManage.MoveMember()))
	groupGroup.AddCommand(commandtree.NewPath("merge <target-group-id> <source-group-ids...>", c.GroupManage.Merge()))
	groupGroup.AddCommand(commandtree.NewPath("enable <group-id>", c.GroupManage.Enable()))
	groupGroup.AddCommand(commandtree.NewPath("disable <group-id>", c.GroupManage.Disable()))
	groupGroup.AddCommand(commandtree.NewPath("delete <group-id>", c.GroupManage.Delete()))
	groupRoutes := commandtree.NewPath("routes", c.GroupRoutesCommand.Generate())
	groupRoutes.AddCommand(commandtree.NewPath("list", c.GroupRoutesCommand.GenerateList()))
	groupRoutes.AddCommand(commandtree.NewPath("disable <group-route-id>", c.GroupRoutesCommand.GenerateDisable()))
	groupRoutes.AddCommand(commandtree.NewPath("enable <group-route-id>", c.GroupRoutesCommand.GenerateEnable()))
	groupRoutes.AddCommand(commandtree.NewPath("delete <group-route-id>", c.GroupRoutesCommand.GenerateDelete()))
	groupGroup.AddCommand(groupRoutes)
	root.AddCommand(groupGroup)
}

// addRoutesAndSimulators adds the route, relationship and simulator groups.
func (c Router) addRoutesAndSimulators(root commandtree.CommandPath) {
	routeGroup := commandtree.NewPath("route", commandtree.Documented("port.route", nil))
	routeGroup.AddCommand(commandtree.NewPath("list", c.Routes.List()))
	routeGroup.AddCommand(commandtree.NewPath("show <route-id>", c.Routes.Show()))
	routeGroup.AddCommand(commandtree.NewPath("delete <route-id>", c.Routes.Delete()))
	root.AddCommand(routeGroup)

	relationshipGroup := commandtree.NewPath("relationship", commandtree.Documented("port.relationship", nil))
	relationshipGroup.AddCommand(commandtree.NewPath("list", c.Routes.Relationships()))
	root.AddCommand(relationshipGroup)

	simulatorGroup := commandtree.NewPath("simulator", commandtree.Documented("port.simulator", nil))
	simulatorGroup.AddCommand(commandtree.NewPath("list", c.Simulators.List()))
	simulatorGroup.AddCommand(commandtree.NewPath("show <simulator-id>", c.Simulators.Show()))
	simulatorGroup.AddCommand(commandtree.NewPath("create <name> <device-type>", c.Simulators.Create()))
	simulatorGroup.AddCommand(commandtree.NewPath("delete <simulator-id>", c.Simulators.Delete()))
	root.AddCommand(simulatorGroup)
}

// addMessages adds the message group.
func (c Router) addMessages(root commandtree.CommandPath) {
	msgGroup := commandtree.NewPath("message", c.MessageCommand.Generate())
	msgGroup.AddCommand(commandtree.NewPath("query <command> <query> [args...]", c.MessageCommand.GenerateQuery()))
	msgGroup.AddCommand(commandtree.NewPath("snapshot <endpoint-id> [output-path]", c.SnapshotCommand.Generate()))
	msgGroup.AddCommand(commandtree.NewPath("record <endpoint-id>", c.RecordCommand.Generate()))
	msgGroup.AddCommand(commandtree.NewPath("bridge <camera-id>", c.BridgeCommand.Generate()))
	msgGroup.AddCommand(commandtree.NewPath("avatar <tv-endpoint-id>", c.AvatarCommand.Generate()))
	msgGroup.AddCommand(commandtree.NewPath("play-audio <endpoint-id>", c.PlayAudioCliCommand.Generate()))
	msgGroup.AddCommand(commandtree.NewPath("move <endpoint-id> <instructions...>", c.MoveCliCommand.Generate()))
	msgGroup.AddCommand(commandtree.NewPath("go-to-point <endpoint-id> <x> <y>", c.MoveCliCommand.GenerateGoToPoint()))
	msgGroup.AddCommand(commandtree.NewPath("step-ptz <endpoint-id> <direction>", c.MoveCliCommand.GenerateStepPTZ()))
	msgGroup.AddCommand(commandtree.NewPath("move-ptz <endpoint-id> <direction>", c.MoveCliCommand.GenerateMovePTZ()))
	msgGroup.AddCommand(commandtree.NewPath("stop-ptz <endpoint-id>", c.MoveCliCommand.GenerateStopPTZ()))
	msgGroup.AddCommand(commandtree.NewPath("list-commands <endpoint-id>", c.ListCommandsCliCommand.Generate()))
	root.AddCommand(msgGroup)
}

// addSessions adds the session group.
func (c Router) addSessions(root commandtree.CommandPath) {
	sessionGroup := commandtree.NewPath("session", c.SessionGroupCommand.Generate())
	sessionGroup.AddCommand(commandtree.NewPath("hold <endpoint-id>", c.SessionHoldCommand.Generate()))
	sessionGroup.AddCommand(commandtree.NewPath("status [hold-id]", c.SessionStatusCommand.Generate()))
	sessionGroup.AddCommand(commandtree.NewPath("release <hold-id>", c.SessionReleaseCommand.Generate()))
	root.AddCommand(sessionGroup)
}

// addDroids adds the droid group.
func (c Router) addDroids(root commandtree.CommandPath) {
	droidGroup := commandtree.NewPath("droid", commandtree.Documented("port.droid", nil))
	droidGroup.AddCommand(commandtree.NewPath("create", c.Droids.Create()))
	droidGroup.AddCommand(commandtree.NewPath("list", c.Droids.List()))
	droidGroup.AddCommand(commandtree.NewPath("show <droid-id>", c.Droids.Show()))
	droidGroup.AddCommand(commandtree.NewPath("edit <droid-id>", c.Droids.Edit()))
	droidGroup.AddCommand(commandtree.NewPath("delete <droid-id>", c.Droids.Delete()))
	droidGroup.AddCommand(commandtree.NewPath("start <endpoint-id>", c.Droids.Start()))
	droidGroup.AddCommand(commandtree.NewPath("status [session-id]", c.Droids.Status()))
	droidGroup.AddCommand(commandtree.NewPath("tell <session-id> <instruction>", c.Droids.Tell()))
	droidGroup.AddCommand(commandtree.NewPath("pause <session-id>", c.Droids.Pause()))
	droidGroup.AddCommand(commandtree.NewPath("resume <session-id>", c.Droids.Resume()))
	droidGroup.AddCommand(commandtree.NewPath("stop <session-id>", c.Droids.Stop()))
	root.AddCommand(droidGroup)
}

// addRules adds the rules and principals groups.
func (c Router) addRules(root commandtree.CommandPath) {
	rulesGroup := commandtree.NewPath("rules", c.RulesCliCommand.Generate())
	rulesGroup.AddCommand(commandtree.NewPath("list", c.ListRulesCommand.Generate()))
	rulesGroup.AddCommand(commandtree.NewPath("create", c.CreateRuleCommand.Generate()))
	rulesGroup.AddCommand(commandtree.NewPath("delete <rule-id>", c.DeleteRuleCommand.Generate()))
	rulesGroup.AddCommand(commandtree.NewPath("update <rule-id>", c.CreateRuleCommand.GenerateUpdate()))
	rulesGroup.AddCommand(commandtree.NewPath("check", c.ListRulesCommand.GenerateCheck()))
	rulesGroup.AddCommand(commandtree.NewPath("audit", c.ListRulesCommand.GenerateAudit()))
	establishGroup := commandtree.NewPath("establish", c.EstablishGroupCommand.Generate())
	establishGroup.AddCommand(commandtree.NewPath("grant", c.EstablishGrantCommand.Generate()))
	establishGroup.AddCommand(commandtree.NewPath("revoke", c.EstablishRevokeCommand.Generate()))
	establishGroup.AddCommand(commandtree.NewPath("check", c.EstablishCheckCommand.Generate()))
	establishGroup.AddCommand(commandtree.NewPath("list", c.EstablishListCommand.Generate()))
	rulesGroup.AddCommand(establishGroup)
	root.AddCommand(rulesGroup)

	principalsGroup := commandtree.NewPath("principals", c.PrincipalsGroupCommand.Generate())
	principalsGroup.AddCommand(commandtree.NewPath("list", c.PrincipalsListCommand.Generate()))
	principalsGroup.AddCommand(commandtree.NewPath("delete", c.PrincipalsDeleteCommand.Generate()))
	root.AddCommand(principalsGroup)
}

// addCredentials adds the token, oauth-client and secret groups.
func (c Router) addCredentials(root commandtree.CommandPath) {
	tokenGroup := commandtree.NewPath("token", commandtree.Documented("port.token", nil))
	tokenGroup.AddCommand(commandtree.NewPath("list", c.Tokens.List()))
	tokenGroup.AddCommand(commandtree.NewPath("show <token-id>", c.Tokens.Show()))
	tokenGroup.AddCommand(commandtree.NewPath("create", c.Tokens.Create()))
	tokenGroup.AddCommand(commandtree.NewPath("rename <token-id> <label>", c.Tokens.Rename()))
	tokenGroup.AddCommand(commandtree.NewPath("revoke <token-id>", c.Tokens.Revoke()))
	root.AddCommand(tokenGroup)

	oauthClientGroup := commandtree.NewPath("oauth-client", commandtree.Documented("port.oauth-client", nil))
	oauthClientGroup.AddCommand(commandtree.NewPath("list", c.OAuthClients.List()))
	oauthClientGroup.AddCommand(commandtree.NewPath("show <oauth-client-id>", c.OAuthClients.Show()))
	oauthClientGroup.AddCommand(commandtree.NewPath("create", c.OAuthClients.Create()))
	oauthClientGroup.AddCommand(commandtree.NewPath("update <oauth-client-id>", c.OAuthClients.Update()))
	oauthClientGroup.AddCommand(commandtree.NewPath("delete <oauth-client-id>", c.OAuthClients.Delete()))
	oauthClientSecrets := commandtree.NewPath("secret", commandtree.Documented("port.oauth-client.secret", nil))
	oauthClientSecrets.AddCommand(commandtree.NewPath("list <oauth-client-id>", c.OAuthClients.SecretList()))
	oauthClientSecrets.AddCommand(commandtree.NewPath("create <oauth-client-id>", c.OAuthClients.SecretCreate()))
	oauthClientSecrets.AddCommand(commandtree.NewPath("delete <oauth-client-id> <secret-id>", c.OAuthClients.SecretDelete()))
	oauthClientGroup.AddCommand(oauthClientSecrets)
	root.AddCommand(oauthClientGroup)

	secretGroup := commandtree.NewPath("secret", commandtree.Documented("port.secret", nil))
	secretGroup.AddCommand(commandtree.NewPath("list", c.Secrets.List()))
	secretGroup.AddCommand(commandtree.NewPath("create <type>", c.Secrets.Create()))
	secretGroup.AddCommand(commandtree.NewPath("delete <secret-id>", c.Secrets.Delete()))
	root.AddCommand(secretGroup)
}
