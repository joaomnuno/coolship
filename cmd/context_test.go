package cmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/joaomnuno/coolship/cmd"
	"github.com/joaomnuno/coolship/internal/auth"
	"github.com/joaomnuno/coolship/internal/service"
	"github.com/joaomnuno/coolship/internal/ui"
)

const contextFixture = `{
  "lastUpdateCheckTime": 9007199254740993,
  "instances": [
    {"name":"home","fqdn":"https://home.example.test","token":"fixture-home-token","default":true,"extra":{"keep":true}},
    {"name":"work","fqdn":"https://work.example.test","token":"fixture-work-token","default":true}
  ]
}
`

func TestContextCommandsStayOfflineAndPreserveSharedCredentials(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(contextFixture), 0o640); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(dir, "coolship.toml")
	projectContents := "version = 1\n[project]\ncontext = 'home'\nproject = 'Personal'\nenvironment = 'production'\napplication = 'app'\n"
	if err := os.WriteFile(project, []byte(projectContents), 0o600); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	app := offlineContextApp(t, "", "")
	run := func(args ...string) (string, error) {
		return runContextCommand(t, app, append([]string{"--cwd", dir, "--coolify-config", path}, args...)...)
	}
	var status service.ContextStatusResult
	out, err := run("context", "list", "--json")
	if err != nil || json.Unmarshal([]byte(out), &status) != nil || len(status.Saved) != 2 || status.DefaultState != "ambiguous" || status.Effective != nil {
		t.Fatalf("list: %s (%v)", out, err)
	}
	out, err = run("context", "use", "typo")
	if !errors.Is(err, auth.ErrContextNotFound) || !strings.Contains(err.Error(), "home, work") {
		t.Fatalf("unknown context: %q (%v)", out, err)
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if !bytes.Equal(read(path), []byte(contextFixture)) {
		t.Fatal("an unsuccessful selection changed the store")
	}
	out, err = run("context", "use", "work", "--json")
	if err != nil || !strings.Contains(out, `"changed":true`) {
		t.Fatalf("use: %s (%v)", out, err)
	}
	after := read(path)
	expected := strings.Replace(contextFixture, `"default":true,"extra"`, `"default":false,"extra"`, 1)
	decode := func(data []byte) any {
		t.Helper()
		var value any
		d := json.NewDecoder(bytes.NewReader(data))
		d.UseNumber()
		if err := d.Decode(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	if !reflect.DeepEqual(decode([]byte(expected)), decode(after)) || string(read(project)) != projectContents {
		t.Fatal("selection changed data outside the default marker")
	}
	afterInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if afterInfo.Mode().Perm() != beforeInfo.Mode().Perm() || os.SameFile(beforeInfo, afterInfo) {
		t.Fatal("expected an atomic replacement with the same permissions")
	}
	out, err = run("context", "use", "work", "--json")
	if err != nil || !strings.Contains(out, `"changed":false`) || !bytes.Equal(read(path), after) {
		t.Fatalf("no-op: %s (%v)", out, err)
	}
	out, err = run("context", "current")
	if err != nil || !strings.Contains(out, "Saved default  work") || !strings.Contains(out, "home  https://home.example.test (project)") {
		t.Fatalf("current: %s (%v)", out, err)
	}
	out, err = run("--context", "work", "context", "current", "--json")
	if err != nil || json.Unmarshal([]byte(out), &status) != nil || status.EffectiveSource != "override" || status.Effective.Name != "work" {
		t.Fatalf("override: %s (%v)", out, err)
	}
	_, err = run("--context", "work", "--target", "missing", "context", "current")
	if !errors.Is(err, service.ErrInput) || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("unknown target under override: %v", err)
	}

	duplicates := strings.Replace(string(after), `"name": "work"`, `"name": "home"`, 1)
	if err := os.WriteFile(path, []byte(duplicates), 0o640); err != nil {
		t.Fatal(err)
	}
	_, err = run("context", "use", "home")
	if !errors.Is(err, auth.ErrInvalid) || !strings.Contains(err.Error(), "ambiguous") || string(read(path)) != duplicates {
		t.Fatalf("duplicate name selection: %v", err)
	}
}

func TestContextMissingStoreAndEnvironmentCredentials(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	path, err := auth.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	out, err := runContextCommand(t, offlineContextApp(t, "", ""), "--cwd", home, "context", "list", "--json")
	if err != nil || !strings.Contains(out, `"saved":[]`) || !strings.Contains(out, `"default_state":"missing"`) {
		t.Fatalf("missing file: %q (%v)", out, err)
	}
	if _, err := runContextCommand(t, offlineContextApp(t, "", ""), "context", "use", "work"); !errors.Is(err, auth.ErrContextNotFound) {
		t.Fatalf("use with missing store: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("use created a store: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	saved := strings.Replace(contextFixture, `"default":true,"extra"`, `"default":false,"extra"`, 1)
	if err := os.WriteFile(path, []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = runContextCommand(t, offlineContextApp(t, "https://ci.example.test", "fixture-ci-token"), "context", "current", "--json")
	var status service.ContextStatusResult
	if err != nil || json.Unmarshal([]byte(out), &status) != nil || status.SavedDefault == nil || status.SavedDefault.Name != "work" || status.EffectiveSource != "environment" || status.Effective.URL != "https://ci.example.test" {
		t.Fatalf("CI credentials: %q (%v)", out, err)
	}
}

func offlineContextApp(t *testing.T, address, token string) *service.App {
	t.Helper()
	return service.New(service.Dependencies{
		CredentialURL: address, CredentialToken: token,
		NewBackend: func(auth.Credentials) (service.Backend, error) {
			t.Fatal("context commands started a Coolify backend")
			return nil, nil
		},
	})
}

func runContextCommand(t *testing.T, app *service.App, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := cmd.Execute(context.Background(), app, ui.Streams{Out: &out, Err: &errOut}, "v0.4.0", args, cmd.WithUpdateCheck(func() {
		t.Fatal("context commands started a release check")
	}))
	if strings.Contains(out.String()+errOut.String(), "fixture-") {
		t.Fatal("context output exposed credentials")
	}
	return out.String(), err
}
