package agent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/Bizenits/FerryNest/internal/guard"
)

// LocalSpace is per-device state of a space that never leaves this computer.
type LocalSpace struct {
	Path   string `json:"path"`
	Paused bool   `json:"paused"`
	// Guard turns the agent guard on or off for this space (nil: on while
	// AI agents have access, see guard.go). Brake overrides the delete
	// brake thresholds.
	Guard *bool        `json:"guard,omitempty"`
	Brake *guard.Brake `json:"brake,omitempty"`
}

// Config is persisted to <configdir>/client.json.
type Config struct {
	HubURL string `json:"hubUrl"`
	Token  string `json:"token"`
	HubID  string `json:"hubId"`
	// HubPin is the hub ID its TLS certificate must have (LAN hosts use
	// self-signed certificates; the pin comes from pairing).
	HubPin string `json:"hubPin,omitempty"`
	// LANHost: this computer runs the hub for the local network itself.
	LANHost bool `json:"lanHost,omitempty"`
	// HostedHub: data folder of the standalone server FerryNest runs on
	// this computer (the one that used to be started in a terminal).
	HostedHub string `json:"hostedHub,omitempty"`
	// SetupPending: just connected; the user still picks which spaces to
	// sync to this computer and where.
	SetupPending bool   `json:"setupPending,omitempty"`
	HubName      string `json:"hubName"`
	Username     string `json:"username"`
	IsAdmin      bool   `json:"isAdmin"`
	DeviceRowID  string `json:"deviceRowId"`
	DeviceName   string `json:"deviceName"`

	APIKey      string `json:"apiKey"`
	GUIPassword string `json:"guiPassword"`
	ListenPort  int    `json:"listenPort"`

	SyncRoot string                 `json:"syncRoot"`
	Spaces   map[string]*LocalSpace `json:"spaces"`
	// Former: folder ID → where a space was on this computer before it
	// stopped syncing here, so that joining again continues in place.
	Former        map[string]string `json:"former,omitempty"`
	MaxSendKbps   int               `json:"maxSendKbps"`
	MaxRecvKbps   int               `json:"maxRecvKbps"`
	Notifications *bool             `json:"notifications"`
	UpdateCheck   *bool             `json:"updateCheck,omitempty"` // nil: on
	CloseToTray   *bool             `json:"closeToTray"`
	// MCP controls access for AI agents: "" / "off", "read" or "manage".
	// Since per-agent grants it is the default for agents without their own
	// level (see AgentClient).
	MCP    string         `json:"mcp"`
	Agents []*AgentClient `json:"agents,omitempty"`
	// Trust in the account's other computers (trust.go). TrustHub is the
	// hub the records belong to; TrustJoining: just joined, the computers
	// already there are accepted once. TrustNew switches confirming off.
	Trust        map[string]*TrustEntry `json:"trust,omitempty"`
	TrustHub     string                 `json:"trustHub,omitempty"`
	TrustJoining bool                   `json:"trustJoining,omitempty"`
	TrustNew     bool                   `json:"trustNew,omitempty"`
	// Language of the UI and messages ("" = follow the system).
	Language string `json:"language"`
}

// MCP access levels.
const (
	MCPOff    = "off"
	MCPRead   = "read"
	MCPManage = "manage"
)

func (c *Config) MCPLevel() string {
	switch c.MCP {
	case MCPRead, MCPManage:
		return c.MCP
	}
	return MCPOff
}

func (c *Config) LoggedIn() bool { return c.Token != "" && c.HubURL != "" }

func (c *Config) NotificationsOn() bool { return c.Notifications == nil || *c.Notifications }

func loadConfig(path string) (*Config, error) {
	c := &Config{}
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if err := json.Unmarshal(b, c); err != nil {
			return nil, err
		}
	}
	if c.Spaces == nil {
		c.Spaces = map[string]*LocalSpace{}
	}
	return c, nil
}

func saveConfig(path string, c *Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
