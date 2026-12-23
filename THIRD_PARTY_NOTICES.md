# Third-party notices

## Syncthing

FerryNest bundles the unmodified Syncthing executable as its synchronization engine.

- Project: https://syncthing.net — source: https://github.com/syncthing/syncthing
- Version: v2.1.7 (see `scripts/fetch-engine.sh`)
- License: Mozilla Public License 2.0 — the license text ships next to the engine binary as `SYNCTHING-LICENSE.txt`.

FerryNest communicates with Syncthing only through its documented REST API. The FerryNest Hub implements the Syncthing global discovery and relay wire protocols independently; it contains no Syncthing source code.

## Go modules and npm packages

- Wails v3 (MIT) — desktop window, tray and dialogs
- golang.org/x/crypto (BSD-3-Clause) — bcrypt, ACME autocert
- github.com/syncthing/notify (MIT) — file change notifications
- Vue 3 (MIT), Vite (MIT) — user interface

See `go.sum` and `ui/package-lock.json` for the complete dependency list.
