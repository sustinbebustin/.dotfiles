-- Rex config. Rex's default keys apply except where a binding below replaces one.
-- The previous tmux/Herdr-mirror keymap (ctrl+b and Caps+b prefixes) is saved in
-- init.herdr-mirror.lua.bak; copy it back over this file to restore it.

-- Swap Rex's defaults: shift+cmd+arrows focus a pane, alt+cmd+arrows split one.
for _, direction in ipairs({ "left", "right", "up", "down" }) do
  rex.bind("shift+cmd+" .. direction, "pane.focus", { direction = direction })
  rex.bind("alt+cmd+" .. direction, "pane.split", { direction = direction })
end

-- Split right, as tmux prefix+\ did.
rex.bind("cmd+\\", "pane.split", { direction = "right" })

-- Sidebar toggle on cmd+b, as in herdr-app, instead of Rex's cmd+/.
rex.unbind("cmd+/")
rex.bind("cmd+b", "client.sidebar.toggle")

-- Go to Anything (sessions, tabs and panes), like Herdr's prefix+g. Needs the
-- experimental New Quick Switcher setting on. Replaces find-next, which enter
-- already does while find is open.
rex.bind("cmd+g", "pane.go_to")

-- Swap Rex's defaults: alt+cmd+n opens a new window, shift+cmd+n a new session on a host.
rex.bind("alt+cmd+n", "client.window.new")
rex.bind("shift+cmd+n", "session.new.on_host")

-- Cycle sessions on shift+cmd+[ and ], replacing Rex's previous/next tab;
-- tabs within a session use cmd+1..9 (Rex's default).
rex.bind("shift+cmd+[", "session.previous")
rex.bind("shift+cmd+]", "session.next")
