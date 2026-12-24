package account

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/logging"
	"github.com/portpowered/portos-cli/internal/output"
	"go.uber.org/zap"
)

// StatusCommand handles the `port status` command
type StatusCommand struct {
	configProvider *config.ManagerProvider
	formatter      output.Formatter
	logger         *logging.LoggerRef
	httpClient     *http.Client
}

// NewStatusCommand creates a new status command
func NewStatusCommand(
	configProvider *config.ManagerProvider,
	formatter output.Formatter,
	logger *logging.LoggerRef,
	httpClient *http.Client,
) *StatusCommand {
	return &StatusCommand{
		configProvider: configProvider,
		formatter:      formatter,
		logger:         logger,
		httpClient:     httpClient,
	}
}

// StatusResult represents the result of the status command
type StatusResult struct {
	APIURL    string `json:"api_url"`
	Reachable bool   `json:"reachable"`
	IsPortOS  bool   `json:"is_portos"`
	Message   string `json:"message"`
}

// Run executes the status command, probing the configured server's /ping endpoint.
func (c *StatusCommand) Run(ctx context.Context) error {
	manager, err := c.configProvider.GetManager()
	if err != nil {
		return fmt.Errorf("failed to resolve config: %w", err)
	}

	cfg, err := manager.LoadConfig()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	apiURL := strings.TrimSuffix(cfg.APIBaseURL, "/")
	pingURL := apiURL + "/ping"

	c.logger.Logger().Debug("probing server", zap.String("url", pingURL))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pingURL, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	result := StatusResult{APIURL: apiURL}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		result.Message = fmt.Sprintf("Cannot reach PortOS backend at %s", apiURL)
		return c.report(result)
	}
	defer resp.Body.Close()

	result.Reachable = true
	switch resp.StatusCode {
	case http.StatusOK:
		result.IsPortOS = true
		result.Message = fmt.Sprintf("Connected to PortOS backend at %s", apiURL)
	case http.StatusNotFound:
		result.Message = fmt.Sprintf("Server at %s is not a PortOS backend", apiURL)
	default:
		result.Message = fmt.Sprintf("Server at %s returned unexpected status %d from /ping", apiURL, resp.StatusCode)
	}
	return c.report(result)
}

// report prints the result and fails unless a PortOS backend answered, so the exit code gives the same
// answer with and without --json.
func (c *StatusCommand) report(result StatusResult) error {
	if c.formatter.IsJSON() {
		if err := c.formatter.Print(result); err != nil {
			return err
		}
	}
	if !result.IsPortOS {
		return errors.New(result.Message)
	}
	if c.formatter.IsJSON() {
		return nil
	}
	return c.formatter.Print(result.Message)
}
