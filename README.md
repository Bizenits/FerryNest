# FerryNest

English | [简体中文](README.zh-CN.md)

**Keep folders in sync across your own computers, and keep AI agents from wrecking them.**

FerryNest syncs folders directly between your Macs, Windows PCs and Linux machines, end-to-end encrypted, with no cloud in between. It runs an unmodified [Syncthing](https://syncthing.net) engine and takes care of everything that makes Syncthing hard to set up. When coding agents work in those folders, FerryNest keeps a copy before every change and stops mass deletions before they reach your other computers.

```
At home:      one computer becomes the host → the others pick it and type a 6-digit code → drop in a folder → done
Anywhere:     install the server with one command → open a link on the new computer → drop in a folder → done
```

## Why not just Syncthing?

Syncthing is an excellent sync engine. Setting it up means copying 56-character device IDs back and forth, accepting every folder on every device and writing ignore rules by hand.

| | Syncthing | FerryNest |
|---|---|---|
| Server | none (uses public servers) | any computer on your network can be the host; or run your own small server |
| Add a computer | exchange device IDs on both sides | type a 6-digit code or open a link, then click "It is mine" once |
| Add a folder | accept it and choose a path on every device | drop it in once, it appears on the others |
| Ignore rules | write `.stignore` by hand on each device | detected from the project type and shared by all computers |
| Network | public discovery and relay servers | private discovery, relay and NAT traversal; picks the fastest of LAN, Tailscale and internet paths |
| Getting files back | look through `.stversions` | restore old versions and resolve conflicts with a click |
| App | web page in the browser | native window, tray icon, start at login, notifications |

FerryNest is available in English, Simplified Chinese and Traditional Chinese.

## Working with AI agents

Agents can use FerryNest through MCP: check the sync status, wait until a change has arrived on another computer and verify that both sides are identical, create spaces, bring back old versions.

```bash
claude mcp add ferrynest -- ferrynest mcp
```

- **A copy before every change.** While agents have access, FerryNest keeps local copies and checkpoints you can go back to.
- **A brake on mass deletions.** If an agent deletes many files at once, the deletion is held on that computer. You decide whether to sync it or restore the files. The agent cannot decide this for you.
- **Permission per agent.** Each agent has its own access level and its own set of folders. You approve it in a dialog and can revoke it at any time.
- **Several agents, several computers.** A write lease lets them take turns on one project. A scoped link brings in a sandbox, a CI runner or a server for selected folders only, and removes it when its time is up.

More in [MCP setup](docs/09-MCP.md) and [agent devices](docs/12-AGENT-DEVICES.md) (in Chinese for now).

## Quick start

### 1. Run a server (skip this if all computers are on one network)

```bash
curl -fsSL https://github.com/Bizenits/FerryNest/releases/latest/download/install-hub.sh | sudo bash
```

For a server on the internet, add your domain to get HTTPS automatically: `| sudo DOMAIN=sync.example.com bash`.

To reach it from the internet, allow TCP 22080-22082 and UDP 22083-22084 (with a domain, TCP 80 and 443 instead of 22080). On a router, forward each port to the same port number. See [ports](docs/13-PORTS.md) (in Chinese for now).

The installer prints an address and a one-time setup code. Open the address and create your account.

### 2. Connect your computers

Download the app from [Releases](https://github.com/Bizenits/FerryNest/releases/latest) or from your server's page, paste the connection link and click **Connect**. Then click **It is mine** on a computer that is already connected. Nothing is synced with a new computer before you confirm it.

### 3. Drop in a folder

Drag a folder into the FerryNest window and click **Start syncing**. It shows up on your other computers.

## Security

- Files travel only between your computers, over TLS with mutual authentication. Neither the server nor the relay can read them.
- A new computer gets files only after you confirmed it on one of your computers. The confirmation is signed there, so someone who takes over the server cannot quietly add theirs.
- The server stores account names, computer names, folder names and sync statistics. It does not know file names or local paths.

Details, limits and how to report a problem: [SECURITY.md](SECURITY.md).

## What it does not do

- No phone app yet.
- It is not a backup. Old versions are kept for 30 days by default, on the same computers.
- Do not sync the same `.git` folder between two computers. FerryNest leaves it out; use `git push` and `git pull` for history.

## Documentation

[Deployment](docs/04-DEPLOY.md) · [User guide](docs/05-USER-GUIDE.md) · [Troubleshooting](docs/10-TROUBLESHOOTING.md) · [Architecture](docs/02-ARCHITECTURE.md) · [API](docs/08-API.md) · [Development](docs/07-DEVELOPMENT.md) · [Changelog](CHANGELOG.md) (in Chinese for now)

## License

FerryNest is dual-licensed: [GNU AGPL-3.0](LICENSE), or a [commercial license](COMMERCIAL-LICENSE.md) for organizations that cannot accept the AGPL. Please read [CONTRIBUTING.md](CONTRIBUTING.md) before you send code (it requires agreeing to the [CLA](CLA.md)). The Syncthing engine is shipped as an unmodified binary under the MPL-2.0, see [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
