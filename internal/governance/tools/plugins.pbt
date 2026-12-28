control {
  name: "plugins-name"
  msg: "The plugin, by the name it reports."
}

control {
  name: "plugins"
  msg: "The plugins this node runs: what each serves and how healthy it is; added from a repository after it is checked, enabled, disabled, paused, resumed, restarted and archived."
}

control {
  name: "plugins-list"
  msg: "Every plugin this node knows: its metadata, its last probed health, its state and the sigils it serves, and every enabled one that failed to load."
}

control {
  name: "plugins-routes"
  msg: "What each running plugin serves: its HTTP and socket paths, the roles it plays, its handlers, schedules and watchers, and the core endpoints its roles are asked through."
}

control {
  name: "plugins-elements"
  msg: "The canvas elements running plugins define, with where each one's content, style and module are served."
}

control {
  name: "plugins-add"
  msg: "Add a plugin by its repository URL. It starts disabled; its config is set and it is enabled from the plugin element."
}

control {
  name: "plugins-add-repo"
  msg: "The repository URL, or a tree URL naming a plugin inside one. Its last segment is the plugin's name."
}

control {
  name: "plugins-check"
  msg: "Whether a repository URL is there on GitHub, and the plugin's directory in it, asked as the node, before adding it; with its README when it has one. Nothing is written or installed."
}

control {
  name: "plugins-check-repo"
  msg: "The repository URL, or a tree URL naming a plugin inside one."
}

control {
  name: "plugins-pause"
  msg: "Pause a running plugin. Paused is intended, so it stays healthy."
}

control {
  name: "plugins-resume"
  msg: "Resume a paused plugin."
}

control {
  name: "plugins-restart"
  msg: "Restart an enabled plugin with its config read again. It answers at once; the restart completes after."
}

control {
  name: "plugins-enable"
  msg: "Enable a plugin and start it from its build. With no build yet, it says why, and it starts when its build lands under the runner."
}

control {
  name: "plugins-disable"
  msg: "Disable a plugin, stop it, and remove its handlers and watchers."
}

control {
  name: "plugins-archive"
  msg: "Archive a plugin: disable and stop it, and take it off the node. Its record stays; it is listed no more, and its name can be added again."
}
