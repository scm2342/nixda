package hook

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// outputPaths reads the output paths from the JSON of `nix derivation show`. The format changed between Nix versions:
// the derivations are at the top level or under "derivations", and the paths are full store paths or base names.
// Outputs without a known path (floating content-addressed) are left out.
func outputPaths(data []byte) ([]string, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, fmt.Errorf("parse nix derivation show: %w", err)
	}
	drvs := top
	if raw, ok := top["derivations"]; ok {
		drvs = nil
		if err := json.Unmarshal(raw, &drvs); err != nil {
			return nil, fmt.Errorf("parse nix derivation show: %w", err)
		}
	}
	var paths []string
	for _, raw := range drvs {
		var d struct {
			Outputs map[string]struct {
				Path string `json:"path"`
			} `json:"outputs"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			continue // for example the "version" field of the new format
		}
		for _, o := range d.Outputs {
			switch {
			case o.Path == "":
			case strings.HasPrefix(o.Path, "/"):
				paths = append(paths, o.Path)
			default:
				paths = append(paths, "/nix/store/"+o.Path)
			}
		}
	}
	sort.Strings(paths)
	return paths, nil
}
