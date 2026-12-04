package auth

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// Stored is one instance as written to the Coolify CLI configuration.
type Stored struct {
	Name    string
	URL     string
	Token   string `json:"-"`
	Replace bool   `json:"-"`
}

// ErrContextExists reports that changing an existing context needs approval.
var ErrContextExists = errors.New("context already exists")

// NormalizeURL exposes the instance URL rules for callers that collect input.
func NormalizeURL(value string) (string, error) { return normalizeURL(value) }

// ValidateName accepts the context names Coolify CLI accepts on the command line.
func ValidateName(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("%w: context name is required", ErrInvalid)
	}
	if strings.IndexFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return fmt.Errorf("%w: context name must not contain whitespace", ErrInvalid)
	}
	return nil
}

// Save adds or replaces one instance in the Coolify CLI configuration and
// returns the path written. Fields this package does not know, on the file
// and on other instances, are kept as they are so Coolify CLI's own data
// survives. The first instance, or an explicit request, becomes the default.
func Save(path string, instance Stored, makeDefault bool) (string, error) {
	if err := ValidateName(instance.Name); err != nil {
		return "", err
	}
	address, err := normalizeURL(instance.URL)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(instance.Token) == "" || strings.ContainsAny(instance.Token, "\r\n") {
		return "", fmt.Errorf("%w: token must be nonempty and contain no line breaks", ErrInvalid)
	}
	path, release, err := lockStore(path, true)
	if err != nil {
		return "", err
	}
	defer release()
	path, document, instances, err := readDocument(path)
	if err != nil {
		return "", err
	}
	var current map[string]any
	var duplicate string
	defaultCount := 0
	for _, entry := range instances {
		name, _ := entry["name"].(string)
		if name == instance.Name {
			if current != nil {
				return "", fmt.Errorf("%w: multiple entries are named %q", ErrInvalid, name)
			}
			current = entry
		} else if name != "" && sameLogin(entry, address, instance.Token) {
			duplicate = name
		}
		if isDefault, _ := entry["default"].(bool); isDefault {
			defaultCount++
		}
	}
	same := current != nil && sameLogin(current, address, instance.Token)
	if !same && duplicate != "" {
		return "", &DuplicateLoginError{Name: duplicate, URL: address}
	}
	if same {
		if isDefault, _ := current["default"].(bool); !makeDefault || isDefault && defaultCount == 1 {
			return path, nil
		}
	} else {
		if current == nil {
			current = map[string]any{"name": instance.Name, "default": false}
			makeDefault = makeDefault || len(instances) == 0
			instances = append(instances, current)
		} else if !instance.Replace {
			return "", fmt.Errorf("%w: %q; pass --replace to change it", ErrContextExists, instance.Name)
		}
		current["fqdn"], current["token"] = address, instance.Token
	}
	if makeDefault {
		for _, existing := range instances {
			existing["default"] = existing["name"] == instance.Name
		}
	}
	document["instances"] = instances
	return path, writeDocument(path, document)
}

func sameLogin(entry map[string]any, address, token string) bool {
	fqdn, _ := entry["fqdn"].(string)
	normalized, err := normalizeURL(fqdn)
	saved, _ := entry["token"].(string)
	return err == nil && normalized == address && strings.TrimSpace(saved) == token
}

// Remove deletes one instance by name and reports whether it was the default.
func Remove(path, name string) (string, bool, error) {
	path, release, err := lockStore(path, false)
	if errors.Is(err, os.ErrNotExist) {
		return path, false, contextNotFound(name, nil)
	}
	if err != nil {
		return path, false, err
	}
	defer release()
	path, document, instances, err := readDocument(path)
	if err != nil {
		return "", false, err
	}
	var names []string
	for _, existing := range instances {
		if existingName, _ := existing["name"].(string); existingName != "" {
			names = append(names, existingName)
		}
	}
	kept := instances[:0]
	found, wasDefault := false, false
	for _, existing := range instances {
		if existingName, _ := existing["name"].(string); existingName == name {
			found = true
			wasDefault, _ = existing["default"].(bool)
			continue
		}
		kept = append(kept, existing)
	}
	if !found {
		return path, false, contextNotFound(name, names)
	}
	document["instances"] = kept
	return path, wasDefault, writeDocument(path, document)
}

func lockStore(path string, createDir bool) (string, func(), error) {
	if path == "" {
		var err error
		path, err = DefaultPath()
		if err != nil {
			return "", nil, err
		}
	}
	if createDir {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			return path, nil, fmt.Errorf("create configuration directory: %w", err)
		}
	}
	lock, err := os.OpenFile(path+".lock", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return path, nil, fmt.Errorf("lock Coolify CLI configuration: %w", err)
	}
	release := func() { _ = os.Remove(lock.Name()) }
	if err := lock.Close(); err != nil {
		release()
		return path, nil, fmt.Errorf("close Coolify CLI configuration lock: %w", err)
	}
	return path, release, nil
}

func readDocument(path string) (string, map[string]any, []map[string]any, error) {
	if path == "" {
		var err error
		if path, err = DefaultPath(); err != nil {
			return "", nil, nil, err
		}
	}
	document := map[string]any{}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", nil, nil, fmt.Errorf("read Coolify CLI configuration: %w", err)
	}
	if err == nil && len(strings.TrimSpace(string(data))) > 0 {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if err := decoder.Decode(&document); err != nil || document == nil || decoder.Decode(new(any)) != io.EOF {
			return "", nil, nil, fmt.Errorf("%w: Coolify CLI configuration is not a JSON object; fix or remove %s", ErrInvalid, path)
		}
	}
	var instances []map[string]any
	if value, present := document["instances"]; present && value != nil {
		raw, ok := value.([]any)
		if !ok {
			return "", nil, nil, fmt.Errorf("%w: Coolify CLI configuration instances must be an array", ErrInvalid)
		}
		for _, item := range raw {
			entry, ok := item.(map[string]any)
			if !ok {
				return "", nil, nil, fmt.Errorf("%w: Coolify CLI configuration contains an invalid instance", ErrInvalid)
			}
			instances = append(instances, entry)
		}
	}
	return path, document, instances, nil
}

// writeDocument replaces the file atomically with private permissions, as
// Coolify CLI does (directory 0750, file 0600).
func writeDocument(path string, document map[string]any) error {
	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode &= info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect Coolify CLI configuration: %w", err)
	}
	return writeDocumentMode(path, document, mode)
}

func writeDocumentMode(path string, document map[string]any, mode os.FileMode) error {
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return fmt.Errorf("encode Coolify CLI configuration: %w", err)
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("write Coolify CLI configuration: %w", err)
	}
	defer os.Remove(temporary.Name())
	if err := temporary.Chmod(mode); err != nil {
		temporary.Close()
		return err
	}
	if _, err := temporary.Write(append(data, '\n')); err != nil {
		temporary.Close()
		return fmt.Errorf("write Coolify CLI configuration: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporary.Name(), path); err != nil {
		return fmt.Errorf("replace Coolify CLI configuration: %w", err)
	}
	return nil
}
