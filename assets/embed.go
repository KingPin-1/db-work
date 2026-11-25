// Package assets embeds the guides, the dashboard and the setup template into the binary.
package assets

import (
	"embed"
	"io/fs"
)

//go:embed guide.md guide/*.md public examples/config.example.json
var files embed.FS

// Guide returns guide.md, or guide/TOPIC.md.
func Guide(topic string) string {
	name := "guide.md"
	if topic != "" {
		name = "guide/" + topic + ".md"
	}
	data, _ := files.ReadFile(name)
	return string(data)
}

// ExampleConfig is the default setup template.
func ExampleConfig() []byte {
	data, _ := files.ReadFile("examples/config.example.json")
	return data
}

// Public is the dashboard directory.
func Public() fs.FS {
	sub, _ := fs.Sub(files, "public")
	return sub
}
