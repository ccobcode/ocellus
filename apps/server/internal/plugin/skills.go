package plugin

import "embed"

// skillsFS 嵌入内置插件 Skill (ocellus:<name>).
//
//go:embed skills
var skillsFS embed.FS
