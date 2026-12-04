package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ReadContexts reads only public instance metadata, including all default
// markers so a malformed selection remains visible and can be repaired.
// A missing credential file is an empty context list.
func ReadContexts(path string) (string, []Instance, error) {
	if path == "" {
		var err error
		path, err = DefaultPath()
		if err != nil {
			return "", nil, err
		}
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return path, []Instance{}, nil
	}
	if err != nil {
		return path, nil, fmt.Errorf("read Coolify CLI configuration: %w", err)
	}
	var document *struct {
		Instances []struct {
			Name    string `json:"name"`
			FQDN    string `json:"fqdn"`
			Default bool   `json:"default"`
		} `json:"instances"`
	}
	if err := json.Unmarshal(data, &document); err != nil || document == nil {
		return path, nil, fmt.Errorf("%w: Coolify CLI configuration is not valid JSON with an instances array", ErrInvalid)
	}
	instances := make([]Instance, 0, len(document.Instances))
	for i, stored := range document.Instances {
		if strings.TrimSpace(stored.Name) == "" {
			return path, nil, fmt.Errorf("%w: instance %d needs a name", ErrInvalid, i+1)
		}
		address, err := normalizeURL(stored.FQDN)
		if err != nil {
			return path, nil, fmt.Errorf("instance %d: %w", i+1, err)
		}
		instances = append(instances, Instance{Name: stored.Name, URL: address, Default: stored.Default})
	}
	return path, instances, nil
}

// NamedContext resolves one exact name and reports the names available for
// correction when a context was missing or duplicated.
func NamedContext(instances []Instance, name string) (Instance, error) {
	var matches int
	var selected Instance
	names := make([]string, 0, len(instances))
	for _, current := range instances {
		names = append(names, current.Name)
		if current.Name == name {
			selected = current
			matches++
		}
	}
	switch matches {
	case 0:
		return Instance{}, contextNotFound(name, names)
	case 1:
		return selected, nil
	default:
		return Instance{}, fmt.Errorf("%w: context %q is ambiguous. Run coolship context list to choose a unique name, or fix the duplicate names", ErrInvalid, name)
	}
}

// SetDefault changes only the saved default markers in the existing store.
// It leaves the original bytes intact when the selected context is already
// the sole default.
func SetDefault(path, name string) (string, bool, error) {
	if strings.TrimSpace(name) == "" {
		return path, false, fmt.Errorf("%w: context name is required", ErrInvalid)
	}
	if path == "" {
		var err error
		path, err = DefaultPath()
		if err != nil {
			return "", false, err
		}
	}
	resolved, err := filepath.EvalSymlinks(path)
	if errors.Is(err, os.ErrNotExist) {
		return path, false, contextNotFound(name, nil)
	}
	if err != nil {
		return path, false, fmt.Errorf("resolve Coolify CLI configuration: %w", err)
	}
	path, release, err := lockStore(resolved, false)
	if err != nil {
		return path, false, err
	}
	defer release()
	_, document, entries, err := readDocument(path)
	if err != nil {
		return path, false, err
	}
	instances := make([]Instance, 0, len(entries))
	for _, entry := range entries {
		storedName, _ := entry["name"].(string)
		instances = append(instances, Instance{Name: storedName})
	}
	if _, err := NamedContext(instances, name); err != nil {
		return path, false, err
	}
	changed := false
	for _, entry := range entries {
		want := entry["name"] == name
		have, _ := entry["default"].(bool)
		if want != have {
			entry["default"] = want
			changed = true
		}
	}
	if !changed {
		return path, false, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return path, false, fmt.Errorf("inspect Coolify CLI configuration: %w", err)
	}
	if err := writeDocumentMode(path, document, info.Mode().Perm()); err != nil {
		return path, false, err
	}
	return path, true, nil
}
