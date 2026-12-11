// Package anam is a small client for Anam's streaming avatars in audio-passthrough mode: the avatar
// speaks audio the caller sends (PCM over the signalling socket) and lip-syncs to it, with no Anam
// language model or voice in the loop. The protocol follows Anam's JavaScript SDK: a session token
// minted with the API key, an engine session started with that token, then a WebSocket for
// signalling. The caller's own WebRTC peer makes the offer.
package anam

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// DefaultBaseURL is Anam's public API.
const DefaultBaseURL = "https://api.anam.ai"

// DefaultAvatarModel is the avatar model the docs pair with audio passthrough.
const DefaultAvatarModel = "cara-4.1-express"

// maxErrorBody bounds how much of a failed response is kept in an error.
const maxErrorBody = 512

// Client calls Anam's REST API with an API key. Keep the key on the caller's machine: only the
// session token and the engine session leave it.
type Client struct {
	APIKey  string
	BaseURL string
	HTTP    *http.Client
}

// Persona is the passthrough persona: an avatar that speaks the caller's audio.
type Persona struct {
	AvatarID         string
	AvatarModel      string
	MaxSessionLength int // seconds; 0 leaves Anam's default
}

// ICEServer is one RTCIceServer from the engine's client configuration.
type ICEServer struct {
	URLs       Strings `json:"urls"`
	Username   string  `json:"username,omitempty"`
	Credential string  `json:"credential,omitempty"`
}

// Strings decodes a JSON string or array of strings (RTCIceServer.urls may be either).
type Strings []string

// UnmarshalJSON accepts "a" or ["a","b"].
func (s *Strings) UnmarshalJSON(data []byte) error {
	var one string
	if err := json.Unmarshal(data, &one); err == nil {
		*s = Strings{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(data, &many); err != nil {
		return fmt.Errorf("ice server urls: %w", err)
	}
	*s = many
	return nil
}

// Engine is a started engine session: where to signal and how the peer should gather.
type Engine struct {
	SessionID          string
	SignallingURL      string
	ICEServers         []ICEServer
	ICETransportPolicy string
	HeartbeatSeconds   int
}

// SessionToken mints a short-lived session token for a passthrough persona.
func (c *Client) SessionToken(ctx context.Context, persona Persona) (string, error) {
	if persona.AvatarID == "" {
		return "", errors.New("anam: an avatar id is required")
	}
	model := persona.AvatarModel
	if model == "" {
		model = DefaultAvatarModel
	}
	config := map[string]any{"avatarId": persona.AvatarID, "avatarModel": model, "enableAudioPassthrough": true}
	if persona.MaxSessionLength > 0 {
		config["maxSessionLengthSeconds"] = persona.MaxSessionLength
	}
	var out struct {
		SessionToken string `json:"sessionToken"`
	}
	body := map[string]any{"clientLabel": "portos-avatar", "personaConfig": config}
	if err := c.post(ctx, "/v1/auth/session-token", c.APIKey, body, &out); err != nil {
		return "", fmt.Errorf("anam session token: %w", err)
	}
	if out.SessionToken == "" {
		return "", errors.New("anam session token: the response has no sessionToken")
	}
	return out.SessionToken, nil
}

// StartEngine starts an engine session with a session token. The offer then goes over the
// signalling socket (the client declares no sdp_over_http capability).
func (c *Client) StartEngine(ctx context.Context, sessionToken string) (Engine, error) {
	var out struct {
		SessionID          string `json:"sessionId"`
		EngineHost         string `json:"engineHost"`
		EngineProtocol     string `json:"engineProtocol"`
		SignallingEndpoint string `json:"signallingEndpoint"`
		ClientConfig       struct {
			HeartbeatIntervalSeconds int         `json:"heartbeatIntervalSeconds"`
			ICEServers               []ICEServer `json:"iceServers"`
			ICETransportPolicy       string      `json:"iceTransportPolicy"`
		} `json:"clientConfig"`
	}
	body := map[string]any{"clientMetadata": map[string]any{"client": "portos-avatar", "version": "0.1.0"}}
	if err := c.post(ctx, "/v1/engine/session", sessionToken, body, &out); err != nil {
		return Engine{}, fmt.Errorf("anam engine session: %w", err)
	}
	if out.SessionID == "" || out.EngineHost == "" {
		return Engine{}, errors.New("anam engine session: the response has no sessionId or engineHost")
	}
	return Engine{
		SessionID:          out.SessionID,
		SignallingURL:      signallingURL(out.EngineProtocol, out.EngineHost, out.SignallingEndpoint, out.SessionID),
		ICEServers:         out.ClientConfig.ICEServers,
		ICETransportPolicy: out.ClientConfig.ICETransportPolicy,
		HeartbeatSeconds:   out.ClientConfig.HeartbeatIntervalSeconds,
	}, nil
}

// signallingURL is {ws|wss}://{host}{endpoint}?session_id={id}; ws only when the engine speaks http.
func signallingURL(protocol, host, endpoint, sessionID string) string {
	scheme := "wss"
	if protocol == "http" {
		scheme = "ws"
	}
	if endpoint == "" {
		endpoint = "/ws"
	}
	// engineHost may carry a path of its own (a routing prefix); like the SDK (URL.pathname =
	// signallingEndpoint), the endpoint replaces it, since the endpoint repeats that prefix.
	if i := strings.Index(host, "/"); i >= 0 {
		host = host[:i]
	}
	if !strings.HasPrefix(endpoint, "/") {
		endpoint = "/" + endpoint
	}
	return fmt.Sprintf("%s://%s%s?session_id=%s", scheme, host, endpoint, url.QueryEscape(sessionID))
}

func (c *Client) post(ctx context.Context, path, bearer string, body, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	base := c.BaseURL
	if base == "" {
		base = DefaultBaseURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(base, "/")+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", "application/json")
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if len(raw) > maxErrorBody {
			raw = raw[:maxErrorBody]
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return json.Unmarshal(raw, out)
}
