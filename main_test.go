package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/joaomnuno/coolship/cmd"
	"github.com/joaomnuno/coolship/internal/preferences"
	"github.com/joaomnuno/coolship/internal/service"
	"github.com/joaomnuno/coolship/internal/ui"
	"github.com/joaomnuno/coolship/internal/update"
)

func TestJSONFormatReadsRawArguments(t *testing.T) {
	for _, test := range []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"status"}, false},
		{[]string{"status", "--format", "json"}, true},
		{[]string{"--format=json", "status"}, true},
		{[]string{"status", "--format", "human"}, false},
		{[]string{"status", "--format=json", "--format=human"}, false},
		{[]string{"status", "--format"}, false},
		{[]string{"dev", "--", "--format", "json"}, false},
		{[]string{"--json", "status"}, true},
		{[]string{"status", "--json", "--json=false"}, false},
		{[]string{"status", "--format=human", "--json"}, true},
		{[]string{"dev", "--", "--json"}, false},
	} {
		if got := jsonFormat(test.args); got != test.want {
			t.Errorf("jsonFormat(%q) = %v, want %v", test.args, got, test.want)
		}
	}
}

func TestUpdateNotifierGates(t *testing.T) {
	prefs := preferences.Report{Path: filepath.Join("home", "coolship", "preferences.toml")}
	none := func(string) string { return "" }
	n := updateNotifier(prefs, "v0.3.0", none, true)
	if n == nil || n.StatePath != filepath.Join("home", "coolship", "state.json") || n.Current != "v0.3.0" || n.UserAgent != "coolship/v0.3.0" {
		t.Fatalf("notifier = %+v", n)
	}
	off := false
	for name, got := range map[string]any{
		"not a terminal": updateNotifier(prefs, "v0.3.0", none, false),
		"dev":            updateNotifier(prefs, "dev", none, true),
		"no path":        updateNotifier(preferences.Report{}, "v0.3.0", none, true),
		"preference":     updateNotifier(preferences.Report{Path: prefs.Path, Preferences: preferences.Preferences{UpdateCheck: &off}}, "v0.3.0", none, true),
		"opt-out": updateNotifier(prefs, "v0.3.0", func(key string) string {
			if key == "COOLSHIP_NO_UPDATE_NOTIFIER" {
				return "1"
			}
			return ""
		}, true),
	} {
		if got != (*update.Notifier)(nil) {
			t.Errorf("%s: notifier created", name)
		}
	}
}

func TestResolveVersionPrefersBuildFlagThenRevision(t *testing.T) {
	info := &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "0123456789abcdef0123"}, {Key: "vcs.modified", Value: "true"}}}
	for _, test := range []struct {
		built string
		info  *debug.BuildInfo
		ok    bool
		want  string
	}{
		{"v0.1.0", info, true, "v0.1.0"},
		{"", info, true, "dev (0123456789ab-dirty)"},
		// go install …@vX.Y.Z records the module version and no VCS revision.
		{"", &debug.BuildInfo{Main: debug.Module{Version: "v0.3.0"}}, true, "v0.3.0"},
		{"v0.3.1", &debug.BuildInfo{Main: debug.Module{Version: "v0.3.0"}}, true, "v0.3.1"},
		// A local build records "(devel)", which says nothing; the revision does.
		{"", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: info.Settings}, true, "dev (0123456789ab-dirty)"},
		{"", &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "abc"}}}, true, "dev (abc)"},
		{"", &debug.BuildInfo{}, true, "dev"},
		{"", nil, false, "dev"},
	} {
		if got := resolveVersion(test.built, test.info, test.ok); got != test.want {
			t.Errorf("resolveVersion(%q) = %q, want %q", test.built, got, test.want)
		}
	}
}

func TestColorEnabledNeedsTerminalAndNoOptOut(t *testing.T) {
	for _, test := range []struct {
		name     string
		terminal bool
		env      map[string]string
		args     []string
		want     bool
	}{
		{"terminal", true, nil, []string{"status"}, true},
		{"pipe", false, nil, nil, false},
		{"NO_COLOR", true, map[string]string{"NO_COLOR": "1"}, nil, false},
		{"NO_COLOR empty is unset", true, map[string]string{"NO_COLOR": ""}, nil, true},
		{"TERM=dumb", true, map[string]string{"TERM": "dumb"}, nil, false},
		{"TERM=xterm", true, map[string]string{"TERM": "xterm-256color"}, nil, true},
		{"CI", true, map[string]string{"CI": "true"}, nil, false},
		{"--no-color", true, nil, []string{"deploy", "--no-color"}, false},
		{"--no-color=true", true, nil, []string{"--no-color=true", "status"}, false},
		{"--no-color=1", true, nil, []string{"--no-color=1", "status"}, false},
		{"--no-color=TRUE", true, nil, []string{"--no-color=TRUE", "status"}, false},
		{"--no-color=T", true, nil, []string{"--no-color=T", "status"}, false},
		{"--no-color=True", true, nil, []string{"--no-color=True", "status"}, false},
		{"--no-color=false", true, nil, []string{"--no-color=false", "status"}, true},
		{"--no-color=0", true, nil, []string{"--no-color=0", "status"}, true},
		{"--no-color=FALSE", true, nil, []string{"--no-color=FALSE", "status"}, true},
		{"--no-color=garbage is ignored", true, nil, []string{"--no-color=garbage", "status"}, true},
		{"later --no-color=false overrides earlier --no-color", true, nil, []string{"--no-color", "--no-color=false"}, true},
		{"later --no-color overrides earlier --no-color=false", true, nil, []string{"--no-color=false", "--no-color"}, false},
		{"--no-color after --", true, nil, []string{"dev", "--", "npm", "--no-color"}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			env := func(key string) string { return test.env[key] }
			if got := colorEnabled(test.terminal, preferences.ColorAuto, env, test.args); got != test.want {
				t.Errorf("colorEnabled(%v, %v, %v) = %v, want %v", test.terminal, test.env, test.args, got, test.want)
			}
		})
	}
}

func TestSavedColorPreference(t *testing.T) {
	tests := []struct {
		name, setting string
		terminal      bool
		env           map[string]string
		args          []string
		want          bool
	}{
		{name: "always on a pipe", setting: preferences.ColorAlways, want: true},
		{name: "never on a terminal", setting: preferences.ColorNever, terminal: true},
		{name: "no color environment", setting: preferences.ColorAlways, env: map[string]string{"NO_COLOR": "1"}},
		{name: "dumb terminal", setting: preferences.ColorAlways, terminal: true, env: map[string]string{"TERM": "dumb"}},
		{name: "CI", setting: preferences.ColorAlways, terminal: true, env: map[string]string{"CI": "1"}},
		{name: "no color flag", setting: preferences.ColorAlways, args: []string{"--no-color"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := func(key string) string { return tt.env[key] }
			if got := colorEnabled(tt.terminal, tt.setting, env, tt.args); got != tt.want {
				t.Fatalf("color enabled = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIsTerminalRejectsDevNullAndPipes(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if isTerminal(null) {
		t.Fatalf("%s counts as a terminal", os.DevNull)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	if isTerminal(reader) || isTerminal(writer) {
		t.Fatal("a pipe counts as a terminal")
	}
	if isTerminal(nil) {
		t.Fatal("no file counts as a terminal")
	}
}

func TestReleasedBuildKeepsHelpAndCompletionOffline(t *testing.T) {
	const version = "v0.4.0"
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"bare", nil, "coolship link"},
		{"global flags only", []string{"--quiet=false", "--no-color"}, "Get started"},
		{"help", []string{"--no-input", "help", "init"}, "coolship init --target web"},
		{"leaf help", []string{"--json", "env", "push", "--help"}, "coolship env push --target web --file - --no-input --yes"},
		{"root help", []string{"--no-color", "--help"}, "coolship status --target web --json"},
		{"env help", []string{"--no-color", "env"}, "coolship env pull --target web --file -"},
		{"long version", []string{"--context", "work", "--version"}, "coolship " + version},
		{"short version", []string{"--no-input", "-v"}, "coolship " + version},
		{"generate bash", []string{"--no-color", "completion", "bash"}, "__complete"},
		{"generate zsh", []string{"completion", "zsh", "--no-color"}, "__complete"},
		{"generate fish", []string{"--no-color", "completion", "fish"}, "__complete"},
		{"generate powershell", []string{"completion", "powershell", "--no-color"}, "__complete"},
		{"generated request", []string{"--no-color", "__complete", "st"}, "status"},
		{"generated request without description", []string{"--no-input", "__completeNoDesc", "status", "--format", ""}, "human"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefs := brokenPreferences(t)
			// A stale cached release detects a suppressed transport with an
			// accidental notice or state write just as well as a fresh request.
			statePath := filepath.Join(filepath.Dir(prefs.Path), update.StateFile)
			state := []byte(`{"checked_at":"2020-01-01T00:00:00Z","latest_version":"v9.0.0"}`)
			if err := os.WriteFile(statePath, state, 0o600); err != nil {
				t.Fatal(err)
			}
			n := updateNotifier(prefs, version, func(string) string { return "" }, true)
			n.Client.Transport = updateTransport(func(*http.Request) (*http.Response, error) {
				t.Error("offline invocation performed an update HTTP request")
				return nil, errors.New("unexpected update request")
			})
			var out, errOut bytes.Buffer
			started := false
			ctx := context.Background()
			err := cmd.Execute(ctx, service.New(service.Dependencies{}), ui.Streams{Out: &out, Err: &errOut}, version, tc.args,
				cmd.WithPreferences(prefs), cmd.WithUpdateCheck(func() {
					started = true
					n.Start(ctx)
				}))
			if started {
				t.Errorf("offline invocation started the notifier, notice %q", n.Finish(true))
			}
			if err != nil || !strings.Contains(out.String(), tc.want) || strings.Contains(errOut.String(), "Preferences not read") ||
				strings.Contains(out.String()+errOut.String(), "new Coolship release") {
				t.Errorf("%v: stdout=%q, stderr=%q, error=%v", tc.args, out.String(), errOut.String(), err)
			}
			after, err := os.ReadFile(statePath)
			if err != nil || !bytes.Equal(state, after) {
				t.Errorf("state was changed: %q, error %v", after, err)
			}
		})
	}
}

func TestReleasedBuildChecksUpdatesOnlyForEligibleWork(t *testing.T) {
	const version = "v0.4.0"
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"status"}, true},
		{[]string{"--quiet=false", "status"}, true},
		{[]string{"--json", "status"}, false},
		{[]string{"status", "--format", "json"}, false},
		{[]string{"--quiet", "status"}, false},
		{[]string{"unlink", "--dry-run"}, false},
		{[]string{"--cwd", ".", "context", "current"}, false},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			prefs := brokenPreferences(t)
			n := updateNotifier(prefs, version, func(string) string { return "" }, true)
			requests := make(chan struct{}, 1)
			n.Client.Transport = updateTransport(func(*http.Request) (*http.Response, error) {
				requests <- struct{}{}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"tag_name":"v9.0.0"}`))}, nil
			})
			ctx := context.Background()
			dir := t.TempDir()
			args := append([]string{"--cwd", dir, "--coolify-config", filepath.Join(dir, "unused.json")}, tc.args...)
			started := false
			// A local resolution failure still reaches the command's pre-run.
			_ = cmd.Execute(ctx, service.New(service.Dependencies{}), ui.Streams{}, version, args,
				cmd.WithPreferences(prefs), cmd.WithUpdateCheck(func() {
					started = true
					n.Start(ctx)
				}))
			if started {
				defer n.Finish(false)
			}
			if started != tc.want {
				t.Fatalf("notifier started = %v, want %v", started, tc.want)
			}
			if tc.want {
				select {
				case <-requests:
				case <-time.After(time.Second):
					t.Fatal("eligible command did not request the release")
				}
			} else if _, err := os.Stat(n.StatePath); !os.IsNotExist(err) {
				t.Fatalf("ineligible command wrote update state: %v", err)
			}
		})
	}
}

type updateTransport func(*http.Request) (*http.Response, error)

func (f updateTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func brokenPreferences(t *testing.T) preferences.Report {
	t.Helper()
	path := filepath.Join(t.TempDir(), "preferences.toml")
	if err := os.WriteFile(path, []byte("color = [broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	prefs := preferences.Inspect(path)
	if prefs.Err == nil {
		t.Fatal("malformed fixture was accepted")
	}
	return prefs
}
