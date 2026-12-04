package cmd_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/joaomnuno/coolship/cmd"
	"github.com/joaomnuno/coolship/internal/preferences"
	"github.com/joaomnuno/coolship/internal/service"
	"github.com/joaomnuno/coolship/internal/ui"
)

// TestStageEventsPrintPlainlyOffATerminal drives deploy, start, restart, and
// preview with the events a real deployment produces, stderr being a buffer:
// each stage is one plain line among the status lines and the build log, in
// the order it arrived, and the target on the first event prints nothing.
func TestStageEventsPrintPlainlyOffATerminal(t *testing.T) {
	target := service.TargetInfo{Application: "web", ApplicationUUID: "app-1", Environment: "production"}
	events := []service.Event{
		{Type: "warning", Message: "the proxy learns the domain later"},
		{Type: "deployment", DeploymentUUID: "d-1", Status: "queued", Target: &target},
		{Type: "deployment", DeploymentUUID: "d-1", Status: "in_progress"},
		{Type: "build", DeploymentUUID: "d-1", Logs: "Starting deployment.\nBuilding docker image started.\n"},
		{Type: "stage", DeploymentUUID: "d-1", Stage: service.StageBuild, Status: service.StageStarted},
		{Type: "build", DeploymentUUID: "d-1", Logs: "Building docker image completed.\n"},
		{Type: "stage", DeploymentUUID: "d-1", Stage: service.StageBuild, Status: service.StageDone},
		{Type: "build", DeploymentUUID: "d-1", Logs: "Rolling update started.\nNew container started.\n"},
		{Type: "stage", DeploymentUUID: "d-1", Stage: service.StageRollingUpdate, Status: service.StageStarted},
		{Type: "stage", DeploymentUUID: "d-1", Stage: service.StageContainer, Status: service.StageStarted},
		{Type: "deployment", DeploymentUUID: "d-1", Status: "finished"},
	}
	result := service.DeployResult{Target: target, DeploymentUUID: "d-1", Status: "finished", URL: "https://web.example.com", URLKind: "application"}
	replay := func(emit service.Emitter) (service.DeployResult, error) {
		for _, event := range events {
			if err := emit(event); err != nil {
				return service.DeployResult{}, err
			}
		}
		return result, nil
	}
	app := fakeApplication{
		deploy: func(_ context.Context, _ service.DeployOptions, emit service.Emitter) (service.DeployResult, error) {
			return replay(emit)
		},
		start: func(_ context.Context, _ service.StartOptions, emit service.Emitter) (service.DeployResult, error) {
			return replay(emit)
		},
		rstart: func(_ context.Context, _ service.StartOptions, _ service.ConfirmRestart, emit service.Emitter) (service.DeployResult, error) {
			return replay(emit)
		},
	}
	want := "Warning: the proxy learns the domain later\n" +
		"Deployment d-1: queued\n" +
		"Deployment d-1: in_progress\n" +
		"Starting deployment.\nBuilding docker image started.\n" +
		"Stage build: started\n" +
		"Building docker image completed.\n" +
		"Stage build: done\n" +
		"Rolling update started.\nNew container started.\n" +
		"Stage rolling update: started\n" +
		"Stage container: started\n" +
		"Deployment d-1: finished\n"
	for _, args := range [][]string{{"deploy"}, {"deploy", "--logs"}, {"deploy", "--no-logs"}, {"start"}, {"restart", "--yes"}, {"preview", "--pr", "7"}} {
		wantRun := want
		if len(args) > 1 && args[1] == "--no-logs" {
			for _, event := range events {
				if event.Logs != "" {
					wantRun = strings.Replace(wantRun, event.Logs, "", 1)
				}
			}
		}
		out, diagnostic, err := execute(t, app, args...)
		if err != nil || diagnostic != wantRun || out != "Deployment: d-1\nApplication: web (app-1)\nStatus: finished\nhttps://web.example.com\n" {
			t.Fatalf("%v: out=%q stderr=%q err=%v", args, out, diagnostic, err)
		}
		// --format json keeps the same stderr and prints the result on stdout.
		out, diagnostic, err = execute(t, app, append(args, "--format", "json")...)
		if err != nil || diagnostic != wantRun || !strings.Contains(out, `"deployment_uuid":"d-1"`) || strings.Contains(out, "Stage") {
			t.Fatalf("%v json: out=%q stderr=%q err=%v", args, out, diagnostic, err)
		}
	}
	// A preference does not change piped output either.
	streams := ui.Streams{}
	yes := true
	root := cmd.NewRootCommand(app, streams, "test-version", cmd.WithPreferences(preferences.Report{Path: "prefs.toml", Present: true, Preferences: preferences.Preferences{BuildLogs: &yes}}))
	root.SetArgs([]string{"deploy"})
	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestQuietAndExplicitLogControls(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		args         []string
		wantBuild    bool
		wantProgress bool
	}{
		{"quiet JSON", "finished", []string{"--quiet", "--verbose", "--format=json"}, false, false},
		{"explicit logs in quiet JSON", "finished", []string{"--quiet", "--logs", "--format=json"}, true, false},
		{"failure excerpt in quiet", "failed", []string{"--quiet", "--no-logs"}, true, false},
		{"observation stopped", "in_progress", []string{"--no-logs"}, false, true},
		{"unobserved deployment", "queued", []string{"--no-wait", "--logs"}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := fakeApplication{deploy: func(_ context.Context, opts service.DeployOptions, emit service.Emitter) (service.DeployResult, error) {
				if err := emit(service.Event{Type: "warning", Message: "material warning"}); err != nil {
					return service.DeployResult{}, err
				}
				if !opts.NoWait {
					for _, e := range []service.Event{
						{Type: "stage", Stage: "build", Status: service.StageStarted},
						{Type: "build", Logs: "early output\n" + strings.Repeat("x", 10000) + "\nlatest output\n"},
					} {
						if err := emit(e); err != nil {
							return service.DeployResult{}, err
						}
					}
				}
				result := service.DeployResult{DeploymentUUID: "d-1", Status: tc.status}
				if tc.status == "failed" || tc.status == "in_progress" {
					return result, errors.New("deployment observation ended")
				}
				return result, nil
			}}
			out, diagnostic, err := execute(t, app, append([]string{"deploy"}, tc.args...)...)
			if (tc.status == "failed" || tc.status == "in_progress") != (err != nil) ||
				!strings.Contains(diagnostic, "material warning") ||
				strings.Contains(diagnostic, "latest output") != tc.wantBuild ||
				strings.Contains(diagnostic, "Stage build") != tc.wantProgress || strings.Contains(out, "latest output") {
				t.Fatalf("out=%q stderr length=%d err=%v", out, len(diagnostic), err)
			}
			if tc.status == "failed" && (strings.Contains(diagnostic, "early output") || len(diagnostic) > 8250) {
				t.Fatalf("failure excerpt was not bounded: %d bytes", len(diagnostic))
			}
		})
	}
}

func TestInitDeployHonorsNoLogs(t *testing.T) {
	app := fakeApplication{init: func(_ context.Context, options service.InitOptions, _ service.Selector, _ service.ConfirmInit, emit service.Emitter) (service.InitResult, error) {
		if !options.Deploy {
			t.Fatal("init ran without a deployment")
		}
		err := emit(service.Event{Type: "build", Logs: "build chunk\n"})
		return service.InitResult{Deployment: &service.DeployResult{DeploymentUUID: "d-1", Status: "finished"}}, err
	}}
	out, diagnostic, err := execute(t, app, "init", "--deploy", "--no-logs", "--format=json")
	if err != nil || strings.Contains(diagnostic, "build chunk") || !strings.Contains(out, `"deployment_uuid":"d-1"`) {
		t.Fatalf("out=%q stderr=%q err=%v", out, diagnostic, err)
	}
	if _, _, err := execute(t, app, "init", "--logs"); !errors.Is(err, service.ErrInput) {
		t.Fatalf("log flags require --deploy: %v", err)
	}
}

// TestFailedDeploymentEndsWithANextStep checks the hint after a failure:
// a deployment the server failed names where to follow up, right after its
// Deployment page line; an observation that only stopped, and JSON output,
// print no hint.
func TestFailedDeploymentEndsWithANextStep(t *testing.T) {
	const page = "https://coolify.example.com/deployment/d-1"
	hint := "Next: coolship deployments to compare with earlier runs, or coolship open --dashboard to retry from Coolify\n"
	for _, test := range []struct {
		name, status string
		args         []string
		wantHint     bool
	}{
		{"failed", "failed", []string{"deploy"}, true},
		{"cancelled", "cancelled-by-user", []string{"deploy"}, true},
		{"stopped", "in_progress", []string{"deploy"}, false},
		{"json", "failed", []string{"deploy", "--format", "json"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			app := fakeApplication{deploy: func(context.Context, service.DeployOptions, service.Emitter) (service.DeployResult, error) {
				return service.DeployResult{DeploymentUUID: "d-1", Status: test.status, URL: page, URLKind: "deployment"}, errors.New("ended with status " + test.status)
			}}
			_, diagnostic, err := executeInteractive(t, app, "", test.args...)
			if err == nil {
				t.Fatal("a failed deployment returned no error")
			}
			if got := strings.HasSuffix(diagnostic, hint); got != test.wantHint {
				t.Fatalf("stderr = %q; hint wanted %v", diagnostic, test.wantHint)
			}
			if test.wantHint && !strings.HasSuffix(diagnostic, "Deployment page: "+page+"\n"+hint) {
				t.Fatalf("hint does not follow the Deployment page line: %q", diagnostic)
			}
		})
	}
}

// TestLogFlagsAreExclusiveAndDocumented checks the two flags on every
// command that observes a deployment: both at once is invalid input before
// anything runs, and the help names them.
func TestLogFlagsAreExclusiveAndDocumented(t *testing.T) {
	app := fakeApplication{
		deploy: func(context.Context, service.DeployOptions, service.Emitter) (service.DeployResult, error) {
			t.Fatal("deploy ran with contradictory flags")
			return service.DeployResult{}, nil
		},
		start: func(context.Context, service.StartOptions, service.Emitter) (service.DeployResult, error) {
			t.Fatal("start ran with contradictory flags")
			return service.DeployResult{}, nil
		},
		rstart: func(context.Context, service.StartOptions, service.ConfirmRestart, service.Emitter) (service.DeployResult, error) {
			t.Fatal("restart ran with contradictory flags")
			return service.DeployResult{}, nil
		},
	}
	for _, args := range [][]string{{"deploy"}, {"start"}, {"restart", "--yes"}, {"preview", "--pr", "7"}, {"init", "--deploy"}} {
		_, _, err := execute(t, app, append(args, "--logs", "--no-logs")...)
		if !errors.Is(err, service.ErrInput) || !strings.Contains(err.Error(), "--logs and --no-logs cannot be combined") {
			t.Fatalf("%v with both flags: %v", args, err)
		}
		out, _, err := execute(t, app, append(args[:1:1], "--help")...)
		if err != nil || !strings.Contains(out, "--logs ") || !strings.Contains(out, "--no-logs ") {
			t.Fatalf("%s --help: err=%v out=%q", args[0], err, out)
		}
	}
	// stop observes no deployment and has no such flags.
	if _, _, err := execute(t, app, "stop", "--logs"); !errors.Is(err, service.ErrInput) {
		t.Fatalf("stop --logs: %v", err)
	}
}
