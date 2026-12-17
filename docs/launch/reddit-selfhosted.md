# I built a "cloud drive"-style front end for Syncthing: one link to add a computer, drag a folder to sync it

**Title:** FerryNest: self-hosted folder sync that feels like a cloud drive (Syncthing under the hood, no device IDs to copy)

Hi r/selfhosted,

I love Syncthing's engine but never managed to get my family to use it: device IDs to exchange, folders to accept on every machine, `.stignore` files that differ per computer. So I built **FerryNest**, which runs an unmodified Syncthing for the actual syncing and replaces the setup with something a non-technical person can handle.

**How it works**

- **Hub** (single ~8 MB binary or Docker image) on your VPS/NAS. It does accounts, pairing, and runs its own Syncthing-compatible **discovery, relay (token protected) and STUN** server. It never stores files; the relay only sees end-to-end encrypted traffic.
- **Desktop app** (macOS/Windows/Linux, or headless): open a connection link on a new computer, click Connect. Drop a folder in; it shows up and syncs on all your computers.

**Things I think you'll care about**

- No public Syncthing infrastructure is used unless you allow it
- Ignore rules are detected from the project (node_modules, .venv, target…) and pushed to every computer
- File history and a conflict center with one-click restore
- **In-place migration from an existing Syncthing**: no re-download, old folders get paused so two engines never touch the same files, and a second computer recognizes the same folder
- MCP server so AI agents (Claude Code etc.) can check status, wait until files reached another machine, or create spaces, always behind a one-click approval dialog
- `docker run -d --network host -v ferrynest:/data ghcr.io/bizenits/ferrynest-hub`

**Pricing:** everything is free during the public beta, with no limits on computers or spaces. If you want to support it, pay what you like; supporters get Pro free if it ever launches.

Links: <repo> · <docs>

I'd love feedback on the hub design and on what you'd want before trusting it with real data.
