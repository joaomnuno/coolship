package main

import (
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"

	"github.com/joaomnuno/coolship/internal/preferences"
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
	n := updateNotifier(prefs, "v0.3.0", none, true, []string{"status"})
	if n == nil || n.StatePath != filepath.Join("home", "coolship", "state.json") || n.Current != "v0.3.0" || n.UserAgent != "coolship/v0.3.0" {
		t.Fatalf("notifier = %+v", n)
	}
	off := false
	for name, got := range map[string]any{
		"json":           updateNotifier(prefs, "v0.3.0", none, true, []string{"status", "--format", "json"}),
		"quiet":          updateNotifier(prefs, "v0.3.0", none, true, []string{"--quiet", "status"}),
		"dry run":        updateNotifier(prefs, "v0.3.0", none, true, []string{"link", "--dry-run"}),
		"not a terminal": updateNotifier(prefs, "v0.3.0", none, false, []string{"status"}),
		"dev":            updateNotifier(prefs, "dev", none, true, []string{"status"}),
		"completion":     updateNotifier(prefs, "v0.3.0", none, true, []string{"__complete", "st"}),
		"no path":        updateNotifier(preferences.Report{}, "v0.3.0", none, true, []string{"status"}),
		"preference":     updateNotifier(preferences.Report{Path: prefs.Path, Preferences: preferences.Preferences{UpdateCheck: &off}}, "v0.3.0", none, true, nil),
		"opt-out": updateNotifier(prefs, "v0.3.0", func(key string) string {
			if key == "COOLSHIP_NO_UPDATE_NOTIFIER" {
				return "1"
			}
			return ""
		}, true, nil),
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
