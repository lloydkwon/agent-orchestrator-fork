@AGENTS.md

# CLAUDE.md

`backend/`, `frontend/` and `packages/mobile/` each have their own guide, loaded when you work there.

(LADO fork) The opt-in Start at login setting is one more write outside `~/.ao`,
beside the ones `AGENTS.md` lists under "Writes outside `~/.ao`". It registers
the OS login item: Electron's login item API on Windows and macOS, and one
`agent-orchestrator.desktop` entry in the XDG autostart directory on Linux
(`~/.config/autostart` unless `XDG_CONFIG_HOME` is set). Turning it off removes
the item. That is OS login integration, not app state; the setting's own value
stays under `~/.ao`.
