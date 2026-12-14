# Show HN: FoldFerry – self-hosted folder sync with Syncthing's engine and no setup

FoldFerry wraps an unmodified Syncthing in a cloud-drive style app plus a small self-hosted hub.

The hub (one Go binary) handles accounts and pairing and reimplements Syncthing's global discovery, relay and a STUN server, restricted to devices registered on it. Clients run Syncthing as a supervised child process and reconcile the hub's desired state (devices, folders, ignore rules) through Syncthing's REST API, so upstream upgrades are a binary swap.

What a user does: open a connection link on a new computer and click Connect; drop a folder in and it appears on the other computers. Existing Syncthing folders can be migrated in place.

It also exposes an MCP server, so coding agents can call `wait_for_sync` before running something on another machine. Every permission upgrade or pairing goes through an approval dialog in the app.

Core is free; a one-time Pro license is planned. Feedback on the architecture and the trust model is very welcome.

<repo link>
