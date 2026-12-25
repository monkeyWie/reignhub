// Package brandicons shares platform, Agent and browser artwork with the website.
package brandicons

import (
	"embed"
	"encoding/json"
	"strings"
)

//go:embed paths.json
var pathsJSON []byte

//go:embed agents/*.svg
var agents embed.FS

// AgentSVGs keeps the product artwork's own fills and gradients. Each
// filename is the exact Provider ID, independent of display name or model.
func AgentSVGs() map[string][]byte {
	files, err := agents.ReadDir("agents")
	if err != nil {
		panic(err)
	}
	icons := make(map[string][]byte, len(files))
	for _, file := range files {
		data, err := agents.ReadFile("agents/" + file.Name())
		if err != nil {
			panic(err)
		}
		icons[strings.TrimSuffix(file.Name(), ".svg")] = data
	}
	return icons
}

func Paths() map[string]string {
	var paths map[string]string
	if err := json.Unmarshal(pathsJSON, &paths); err != nil {
		panic(err)
	}
	return paths
}
