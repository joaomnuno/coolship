package project

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"

	"github.com/joaomnuno/coolship/internal/config"
)

// Plan is what writing a binding would do to the file.
type Plan struct {
	Config    config.Config // the complete configuration to write
	Key       string        // "default" or the target name
	Unchanged bool          // the file already says this; nothing is written
	Review    bool          // an existing binding changes or the form changes
}

// Linked reports whether key already resolves to a binding, without needing
// the finished binding a caller may still be resolving. It is the part of
// Propose's review decision that depends only on what is already on disk:
// converting between the single and named forms always needs review, a
// "default" key already needs review once [project] names anything, and a
// named key needs review once it already appears under [apps]. A caller that
// only wants to add a new named target sees false and keeps going; one that
// would touch an existing binding can refuse before doing any of the work
// Propose's caller would otherwise do first to build the binding to compare.
func Linked(value Project, key string) bool {
	if key == "" {
		key = "default"
	}
	if !value.Exists || !value.Config.Named() && !value.Config.Project.IsSet() {
		return false
	}
	if value.Config.Named() != (key != "default") {
		return true // converting between forms drops the other form's bindings
	}
	if key == "default" {
		return value.Config.Project.IsSet()
	}
	_, present := value.Config.Apps[key]
	return present
}

// Propose composes the configuration that binds key. Adding a new named target
// keeps the others and needs no review; changing an existing binding, or
// converting between the single and named forms, does.
func Propose(value Project, key string, binding config.Binding) (Plan, error) {
	if key == "" {
		key = "default"
	}
	existing := value.Config.Project
	if key != "default" {
		existing = value.Config.Apps[key]
	}
	if existing.IsSet() {
		binding.Dev = existing.Dev
	}
	if binding.Root == "" {
		binding.Root = existing.Root
		if binding.Root == "" {
			binding.Root = "."
		}
	}
	plan := Plan{Key: key}
	if key == "default" {
		plan.Config = config.Config{Version: 1, Project: binding}
	} else {
		if err := config.ValidateTargetName(key); err != nil {
			return Plan{}, err
		}
		apps := make(map[string]config.Binding, len(value.Config.Apps)+1)
		if value.Config.Named() {
			maps.Copy(apps, value.Config.Apps)
		}
		apps[key] = binding
		plan.Config = config.Config{Version: 1, Apps: apps}
	}
	if err := config.Validate(plan.Config); err != nil {
		return Plan{}, err
	}
	if !value.Exists {
		return plan, nil
	}
	if config.Equal(value.Config, plan.Config) {
		plan.Unchanged = true
		return plan, nil
	}
	switch {
	case !value.Config.Named() && !value.Config.Project.IsSet():
	case value.Config.Named() != plan.Config.Named():
		plan.Review = true // converting between forms drops the other form's bindings
	case key == "default":
		plan.Review = !pinsOnly(value.Config.Project, binding)
	default:
		existing, present := value.Config.Apps[key]
		plan.Review = present && existing != binding && !pinsOnly(existing, binding)
	}
	return plan, nil
}

// pinsOnly reports whether two bindings differ in their UUID pins alone: the
// same names, context, root, and dev command. Writing such a change adds or
// refreshes pins for the resources the file already names, which is what
// link does to a name-only file or after a pin went missing, so it needs no
// review.
func pinsOnly(existing, proposed config.Binding) bool {
	unpin := func(b config.Binding) config.Binding {
		b.ProjectUUID, b.EnvironmentUUID, b.ApplicationUUID = "", "", ""
		if b.Root == "" {
			b.Root = "."
		}
		return b
	}
	return unpin(existing) == unpin(proposed)
}

// WriteBinding publishes a complete file without clobbering an existing one.
// Reviewed changes require replace and the original file fingerprint.
func WriteBinding(value Project, key string, binding config.Binding, replace bool) error {
	plan, err := Propose(value, key, binding)
	if err != nil {
		return err
	}
	data, err := config.Marshal(plan.Config)
	if err != nil {
		return err
	}
	if value.ConfigPath == "" || value.ConfigRoot != filepath.Dir(value.ConfigPath) {
		return fmt.Errorf("%w: invalid configuration destination", config.ErrInvalid)
	}
	proposed := value
	proposed.Exists = true
	proposed.Config = plan.Config
	if _, err := Select(proposed, plan.Key, ""); err != nil {
		return err
	}
	return editConfig(value, func(original []byte) ([]byte, error) {
		if plan.Unchanged {
			return nil, nil
		}
		if plan.Review && !replace {
			return nil, ErrReplacementRequired
		}
		if !value.Exists {
			return data, nil
		}
		path := []string{"project"}
		oldBinding, newBinding := value.Config.Project, plan.Config.Project
		if plan.Config.Named() {
			path = []string{"apps", plan.Key}
			oldBinding, newBinding = value.Config.Apps[plan.Key], plan.Config.Apps[plan.Key]
		}
		if value.Config.Named() != plan.Config.Named() {
			other := []string{"project"}
			if value.Config.Named() {
				other = []string{"apps"}
			}
			original, err = removeTOMLPath(original, other)
			if err != nil {
				return nil, err
			}
		}
		updated, err := editTOMLBinding(original, path, oldBinding, newBinding)
		if err != nil {
			return nil, err
		}
		return updated, checkTOMLEdit(updated, plan.Config)
	})
}

func editConfig(value Project, edit func([]byte) ([]byte, error)) error {
	lock, err := os.OpenFile(value.ConfigPath+".lock", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return ErrConflict
	}
	if err != nil {
		return fmt.Errorf("lock project configuration: %w", err)
	}
	defer os.Remove(lock.Name())
	if err := lock.Close(); err != nil {
		return fmt.Errorf("close configuration lock: %w", err)
	}
	mode, original, err := checkOriginal(value)
	if err != nil {
		return err
	}
	data, err := edit(original)
	if err != nil || data == nil {
		return err
	}
	if len(data) == 0 {
		if err := os.Remove(value.ConfigPath); err != nil {
			return fmt.Errorf("remove project configuration: %w", err)
		}
		return nil
	}
	temporary, err := os.CreateTemp(value.ConfigRoot, ".coolship-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary configuration: %w", err)
	}
	defer os.Remove(temporary.Name())
	defer temporary.Close()
	if err := temporary.Chmod(mode); err != nil {
		return fmt.Errorf("set configuration permissions: %w", err)
	}
	if _, err := temporary.Write(data); err != nil {
		return fmt.Errorf("write temporary configuration: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		return fmt.Errorf("sync temporary configuration: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close temporary configuration: %w", err)
	}
	if _, _, err := checkOriginal(value); err != nil {
		return err
	}
	if value.Exists {
		if err := os.Rename(temporary.Name(), value.ConfigPath); err != nil {
			return fmt.Errorf("replace project configuration: %w", err)
		}
	} else {
		// A hard link publishes the complete file atomically and fails if the
		// destination appeared since discovery. Rename would silently clobber it.
		if err := os.Link(temporary.Name(), value.ConfigPath); errors.Is(err, os.ErrExist) {
			return ErrConflict
		} else if err != nil {
			return fmt.Errorf("publish project configuration: %w", err)
		}
	}
	return nil
}

func checkOriginal(value Project) (os.FileMode, []byte, error) {
	info, err := os.Lstat(value.ConfigPath)
	if errors.Is(err, os.ErrNotExist) {
		if value.Exists {
			return 0, nil, ErrConflict
		}
		return 0644, nil, nil
	}
	if err != nil {
		return 0, nil, fmt.Errorf("inspect existing configuration: %w", err)
	}
	if !value.Exists || !info.Mode().IsRegular() {
		return 0, nil, ErrConflict
	}
	data, err := os.ReadFile(value.ConfigPath)
	if err != nil {
		return 0, nil, fmt.Errorf("read existing configuration: %w", err)
	}
	if value.Fingerprint == "" || fingerprint(data) != value.Fingerprint {
		return 0, nil, ErrConflict
	}
	return info.Mode().Perm(), data, nil
}

// BindingToRemove uses normal target selection, including directory matching.
// An explicit target can still be removed after its application root is gone.
func BindingToRemove(value Project, key string) (string, config.Binding, error) {
	return choose(value, key)
}

// RemoveBinding removes key, or all bindings when key is empty. A change
// since discovery is a conflict.
func RemoveBinding(value Project, key string) error {
	if !value.Exists || value.ConfigPath == "" {
		return ErrNotLinked
	}
	expected := value.Config
	expected.Apps = maps.Clone(expected.Apps)
	path := []string{"apps", key}
	switch {
	case !expected.Named():
		expected.Project = config.Binding{}
		path = []string{"project"}
	case key == "":
		expected.Apps = nil
		path = []string{"apps"}
	default:
		if _, ok := expected.Apps[key]; !ok {
			return ErrTargetSelection
		}
		delete(expected.Apps, key)
	}
	return editConfig(value, func(original []byte) ([]byte, error) {
		data, err := removeTOMLPath(original, path)
		if err != nil {
			return nil, err
		}
		if err := checkTOMLEdit(data, expected); err != nil {
			return nil, err
		}
		if !expected.Named() && !hasTOMLComments(data) {
			return []byte{}, nil
		}
		return data, nil
	})
}
