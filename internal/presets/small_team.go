// Package presets supplies versioned built-in OpenSpec templates.
package presets

import "embed"

// SmallTeam is embedded so a downloaded AgentFlow binary can initialize projects
// without repository files, Node, a model or a network connection.
//
//go:embed small-team/schema.yaml small-team/templates/task.md
var SmallTeam embed.FS
