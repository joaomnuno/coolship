package cmd_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joaomnuno/coolship/cmd"
	"github.com/joaomnuno/coolship/internal/auth"
	"github.com/joaomnuno/coolship/internal/config"
	"github.com/joaomnuno/coolship/internal/coolify"
	"github.com/joaomnuno/coolship/internal/preferences"
	"github.com/joaomnuno/coolship/internal/problem"
	"github.com/joaomnuno/coolship/internal/project"
	"github.com/joaomnuno/coolship/internal/service"
	"github.com/joaomnuno/coolship/internal/ui"
)

// fixRun is one invocation through cmd.Execute, as the executable makes it,
// with an answering stdin and credentials from a Coolify CLI file.
type fixRun struct {
	out, err string
	result   error
	opened   []string
}

func executeWithFix(t *testing.T, configPath, dir, in string, args ...string) fixRun {
	t.Helper()
	var out, diagnostic bytes.Buffer
	app := service.New(service.Dependencies{
		NewBackend: func(credentials auth.Credentials) (service.Backend, error) {
			return coolify.NewClient(credentials.URL, credentials.Token)
		},
		CheckHealth: func(ctx context.Context, url string) error {
			return coolify.CheckHealth(ctx, url)
		},
		PollInterval: time.Millisecond,
	})
	var run fixRun
	streams := ui.Streams{In: strings.NewReader(in), Out: &out, Err: &diagnostic, Interactive: true}
	run.result = cmd.Execute(context.Background(), app, streams, "test-version",
		append([]string{"--cwd", dir, "--coolify-config", configPath}, args...),
		cmd.WithOpener(func(url string) error { run.opened = append(run.opened, url); return nil }),
		cmd.WithEnvironment(func(string) string { return "" }))
	run.out, run.err = out.String(), diagnostic.String()
	return run
}

func saveContext(t *testing.T, path, name, url, token string) {
	t.Helper()
	if _, err := auth.Save(path, auth.Stored{Name: name, URL: url, Token: token}, true); err != nil {
		t.Fatal(err)
	}
}

func TestFixLoginRunsLoginThenTheCommandAgain(t *testing.T) {
	instance := newServer(t, &server{})
	dir := linkedDirectory(t)
	configPath := filepath.Join(t.TempDir(), "config.json")
	// Enter accepts the fix; then login's URL, context name, and token.
	run := executeWithFix(t, configPath, dir, "\n"+instance.URL+"\nhome\n"+testToken+"\n", "status")
	if run.result != nil {
		t.Fatalf("status after login: %v\nstderr: %s", run.result, run.err)
	}
	for _, want := range []string{"Error [no_credentials]:", "Log in now and continue with coolship status? [Y/n]", "Coolify URL ("} {
		if !strings.Contains(run.err, want) {
			t.Errorf("stderr lacks %q: %s", want, run.err)
		}
	}
	if !strings.Contains(run.out, "Logged in to home") || !strings.Contains(run.out, "fenix-bot") {
		t.Fatalf("stdout: %s", run.out)
	}
	// A read runs again at once, without asking.
	if strings.Contains(run.err, "Continue with") {
		t.Fatalf("a read asked before running again: %s", run.err)
	}
}

func TestFixReLoginReplacesTheRejectedToken(t *testing.T) {
	instance := newServer(t, &server{})
	dir := linkedDirectory(t)
	configPath := filepath.Join(t.TempDir(), "config.json")
	saveContext(t, configPath, "home", instance.URL, "revoked-token")
	run := executeWithFix(t, configPath, dir, "y\n"+testToken+"\n", "status")
	if run.result != nil {
		t.Fatalf("status after logging in again: %v\nstderr: %s", run.result, run.err)
	}
	if !strings.Contains(run.err, "Error [unauthorized]:") || !strings.Contains(run.err, "log in to home again") {
		t.Fatalf("stderr: %s", run.err)
	}
	if strings.Contains(run.err, "Coolify URL") || strings.Contains(run.err, "Context name") {
		t.Fatalf("login asked for what the context already says: %s", run.err)
	}
	data, _ := os.ReadFile(configPath)
	if !strings.Contains(string(data), testToken) || strings.Contains(string(data), "revoked-token") {
		t.Fatalf("credentials file: %s", data)
	}
}

func TestFixReLoginReplacesTheTokenOfTheContextThatAnswered(t *testing.T) {
	instance := newServer(t, &server{})
	for _, test := range []struct{ name, committed string }{{"default", ""}, {"committed", "home"}} {
		t.Run(test.name, func(t *testing.T) {
			dir := linkedDirectory(t)
			configPath := filepath.Join(t.TempDir(), "config.json")
			// Both share the URL and other is listed first.
			saveContext(t, configPath, "other", instance.URL, "other-token")
			saveContext(t, configPath, "home", instance.URL, "revoked-token")
			if test.committed != "" {
				// other becomes the default; coolship.toml names home.
				saveContext(t, configPath, "other", instance.URL, "other-token")
				data, err := config.Marshal(config.Config{Version: 1, Project: config.Binding{Context: test.committed, Project: "Personal", Environment: "production", Application: "fenix-bot", Root: "."}})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "coolship.toml"), data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			run := executeWithFix(t, configPath, dir, "y\n"+testToken+"\n", "status")
			if run.result != nil {
				t.Fatalf("status after logging in again: %v\nstderr: %s", run.result, run.err)
			}
			if !strings.Contains(run.err, "log in to home again") {
				t.Fatalf("stderr: %s", run.err)
			}
			data, _ := os.ReadFile(configPath)
			if !strings.Contains(string(data), "other-token") || strings.Contains(string(data), "revoked-token") {
				t.Fatalf("credentials file: %s", data)
			}
		})
	}
}

func TestFixAfterInitDeploysAgainWithoutCreatingAgain(t *testing.T) {
	for _, test := range []struct {
		name    string
		flags   []string
		answers string
		want    []string
	}{
		{"deploy now", nil, "y\n1\n\n", []string{"", "home"}},
		{"--deploy", []string{"--deploy"}, "1\n\n", []string{"home"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			inits := 0
			var deployed []string
			app := fakeApplication{
				contexts: func(service.Options) ([]auth.Instance, error) {
					return []auth.Instance{{Name: "home", URL: "https://coolify.example.com"}}, nil
				},
				init: func(_ context.Context, options service.InitOptions, _ service.Selector, _ service.ConfirmInit, _ service.Emitter) (service.InitResult, error) {
					inits++
					result := service.InitResult{Target: service.TargetInfo{Target: "web", ApplicationUUID: "a-1"}}
					if options.Deploy {
						// Created and linked; the first deployment failed.
						return result, contextFailure()
					}
					return result, nil
				},
				state: func(context.Context, service.Options) (service.ProjectState, error) {
					return service.ProjectState{}, nil
				},
				deploy: func(_ context.Context, options service.DeployOptions, _ service.Emitter) (service.DeployResult, error) {
					deployed = append(deployed, options.Context)
					if options.Context != "home" {
						return service.DeployResult{}, contextFailure()
					}
					return service.DeployResult{DeploymentUUID: "d-1", Status: "finished"}, nil
				},
			}
			var out, diagnostic bytes.Buffer
			err := cmd.Execute(context.Background(), app, ui.Streams{In: strings.NewReader(test.answers), Out: &out, Err: &diagnostic, Interactive: true},
				"test", append([]string{"init", "--yes", "--target", "web"}, test.flags...))
			if err != nil || inits != 1 || strings.Join(deployed, ",") != strings.Join(test.want, ",") {
				t.Fatalf("err %v, inits %d, deployed %q\nstderr: %s", err, inits, deployed, diagnostic.String())
			}
			if !strings.Contains(diagnostic.String(), "Continue with coolship deploy? [Y/n]") {
				t.Fatalf("stderr: %s", diagnostic.String())
			}
		})
	}
}

func TestFixLinkOffersLinkThenRunsTheCommandAgain(t *testing.T) {
	instance := newServer(t, &server{})
	dir := projectDirectory(t)
	configPath := filepath.Join(t.TempDir(), "config.json")
	saveContext(t, configPath, "home", instance.URL, testToken)
	// 1 picks link; link then asks only for the application, fenix-bot first.
	run := executeWithFix(t, configPath, dir, "1\n1\n", "status")
	if run.result != nil {
		t.Fatalf("status after link: %v\nstderr: %s", run.result, run.err)
	}
	if !strings.Contains(run.err, "Error [not_linked]:") || !strings.Contains(run.err, "Select how to link this directory:") {
		t.Fatalf("stderr: %s", run.err)
	}
	if _, err := os.Stat(filepath.Join(dir, "coolship.toml")); err != nil {
		t.Fatalf("link wrote no binding: %v", err)
	}
	if !strings.Contains(run.out, "Linked project") || !strings.Contains(run.out, "running") {
		t.Fatalf("stdout: %s", run.out)
	}
}

func TestDeployOffersSetupBeforeAnyError(t *testing.T) {
	for _, test := range []struct {
		name, answers string
		flags         []string
		deploys       int
	}{
		{name: "link and deploy", answers: "y\n1\n1\n", deploys: 1},
		{name: "decline", answers: "n\n"},
		{name: "no input", flags: []string{"--no-input"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := &server{}
			instance := newServer(t, s)
			dir := projectDirectory(t)
			configPath := filepath.Join(t.TempDir(), "config.json")
			saveContext(t, configPath, "home", instance.URL, testToken)
			run := executeWithFix(t, configPath, dir, test.answers, append([]string{"deploy", "--no-wait"}, test.flags...)...)
			if count := s.counts()["POST /api/v1/deploy"]; count != test.deploys {
				t.Fatalf("got %d deploy requests, want %d\nstderr: %s", count, test.deploys, run.err)
			}
			if len(test.flags) != 0 {
				var stderr bytes.Buffer
				_ = ui.ReportError(ui.Streams{Err: &stderr}, "human", run.result)
				if ui.ExitCode(run.result) != 2 || run.err != "" || !strings.Contains(stderr.String(), "Error [not_linked]:") {
					t.Fatalf("noninteractive error %v, output %q, diagnostic %q", run.result, run.err, stderr.String())
				}
				return
			}
			if run.result != nil || !strings.HasPrefix(run.err, "This project isn’t linked to a Coolify application yet.\nLink this project now?") {
				t.Fatalf("error %v, stderr %q", run.result, run.err)
			}
			for _, unwanted := range []string{"Error [not_linked]", "Hint:", "Docs:", "Continue with coolship deploy?"} {
				if strings.Contains(run.err, unwanted) {
					t.Errorf("unexpected %q in %q", unwanted, run.err)
				}
			}
			if test.deploys == 0 && (run.out != "" || strings.Contains(run.err, "Select how to link")) {
				t.Fatalf("declining should end at the question: stdout %q, stderr %q", run.out, run.err)
			}
		})
	}
}

// Init run as setup for deploy leaves deploying to the original command.
func TestFixLinkWithInitLeavesDeployingToTheRerun(t *testing.T) {
	linked := false
	deploys := 0
	app := fakeApplication{
		contexts: func(service.Options) ([]auth.Instance, error) { return []auth.Instance{{Name: "home"}}, nil },
		init: func(context.Context, service.InitOptions, service.Selector, service.ConfirmInit, service.Emitter) (service.InitResult, error) {
			linked = true
			return service.InitResult{Target: service.TargetInfo{Application: "web", ApplicationUUID: "a-1"}}, nil
		},
		state: func(context.Context, service.Options) (service.ProjectState, error) {
			return service.ProjectState{}, nil
		},
		deploy: func(context.Context, service.DeployOptions, service.Emitter) (service.DeployResult, error) {
			deploys++
			if !linked {
				return service.DeployResult{}, &service.InputError{Err: project.ErrNotLinked}
			}
			return service.DeployResult{DeploymentUUID: "d-1", Status: "finished"}, nil
		},
	}
	// Yes opens setup, then 2 picks init.
	var out, diagnostic bytes.Buffer
	err := cmd.Execute(context.Background(), app, ui.Streams{In: strings.NewReader("y\n2\n"), Out: &out, Err: &diagnostic, Interactive: true},
		"test", []string{"deploy"})
	if err != nil || deploys != 2 {
		t.Fatalf("err %v, deploys %d\nstderr: %s", err, deploys, diagnostic.String())
	}
	if strings.Contains(diagnostic.String(), "Deploy now?") || strings.Contains(diagnostic.String(), "coolship deploy ") ||
		strings.Contains(diagnostic.String(), "Continue with coolship deploy?") {
		t.Fatalf("stderr: %s", diagnostic.String())
	}
}

func TestFixLinkLeaveKeepsTheOriginalFailure(t *testing.T) {
	dir := projectDirectory(t)
	run := executeWithFix(t, filepath.Join(t.TempDir(), "config.json"), dir, "3\n", "status")
	if !errors.Is(run.result, service.ErrInput) || ui.ExitCode(run.result) != 2 {
		t.Fatalf("result = %v (exit %d)", run.result, ui.ExitCode(run.result))
	}
	if found, ok := problem.Classify(run.result); !ok || found.Code != problem.CodeNotLinked {
		t.Fatalf("the original failure was replaced: %v", run.result)
	}
	// The failure is already above the question; the boundary prints nothing more.
	var stderr bytes.Buffer
	if err := ui.ReportError(ui.Streams{Err: &stderr}, "human", run.result); err != nil || stderr.Len() != 0 {
		t.Fatalf("printed again: %q", stderr.String())
	}
}

func TestFixPickContextRunsAgainWithTheChosenContext(t *testing.T) {
	instance := newServer(t, &server{})
	dir := projectDirectory(t)
	data, err := config.Marshal(config.Config{Version: 1, Project: config.Binding{Context: "gone", Project: "Personal", Environment: "production", Application: "fenix-bot", Root: "."}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "coolship.toml"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(t.TempDir(), "config.json")
	saveContext(t, configPath, "home", instance.URL, testToken)
	run := executeWithFix(t, configPath, dir, "1\n", "status")
	if run.result != nil {
		t.Fatalf("status with the chosen context: %v\nstderr: %s", run.result, run.err)
	}
	for _, want := range []string{"Error [unknown_context]:", "Select context:", "Log in and save it as gone", "Using context home for this run"} {
		if !strings.Contains(run.err, want) {
			t.Errorf("stderr lacks %q: %s", want, run.err)
		}
	}
}

func TestFixOpenURLOpensThePageAndOffersOneRetry(t *testing.T) {
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"API is disabled."}`))
	}))
	t.Cleanup(refusing.Close)
	dir := linkedDirectory(t)
	configPath := filepath.Join(t.TempDir(), "config.json")
	saveContext(t, configPath, "home", refusing.URL, testToken)
	run := executeWithFix(t, configPath, dir, "\n\n", "status")
	if len(run.opened) != 1 || run.opened[0] != refusing.URL+"/settings/advanced" {
		t.Fatalf("opened = %q", run.opened)
	}
	if !strings.Contains(run.err, "Continue with coolship status? [Y/n]") {
		t.Fatalf("no question before the retry: %s", run.err)
	}
	// The retry failed the same way and is returned for the boundary to
	// print: no second offer.
	if strings.Count(run.err, "Set it up now?") != 1 {
		t.Fatalf("offered more than once: %s", run.err)
	}
	found, ok := problem.Classify(run.result)
	if !ok || found.Code != problem.CodeAPIDisabled {
		t.Fatalf("result = %v", run.result)
	}
	var stderr bytes.Buffer
	if err := ui.ReportError(ui.Streams{Err: &stderr}, "human", run.result); err != nil || !strings.Contains(stderr.String(), "Error [api_disabled]") {
		t.Fatalf("the retry's failure would not be printed: %q", stderr.String())
	}
}

// contextFailure is how the service reports a --context or committed context
// that is not saved.
func contextFailure() error {
	return &service.InputError{Err: &auth.ContextNotFoundError{Name: "gone", Saved: []string{"home"}}}
}

func TestFixBeforeAMutatingCommandAsksToContinue(t *testing.T) {
	for _, test := range []struct {
		answer string
		calls  int
	}{{"n\n", 1}, {"\n", 2}} {
		var contexts []string
		app := fakeApplication{
			contexts: func(service.Options) ([]auth.Instance, error) {
				return []auth.Instance{{Name: "home", URL: "https://coolify.example.com"}}, nil
			},
			deploy: func(_ context.Context, options service.DeployOptions, _ service.Emitter) (service.DeployResult, error) {
				contexts = append(contexts, options.Context)
				if options.Context != "home" {
					return service.DeployResult{}, contextFailure()
				}
				return service.DeployResult{DeploymentUUID: "d-1", Status: "finished"}, nil
			},
		}
		var out, diagnostic bytes.Buffer
		err := cmd.Execute(context.Background(), app, ui.Streams{In: strings.NewReader("1\n" + test.answer), Out: &out, Err: &diagnostic, Interactive: true},
			"test", []string{"deploy", "--context", "gone"})
		if len(contexts) != test.calls {
			t.Fatalf("answer %q: deploy ran with contexts %q\nstderr: %s", test.answer, contexts, diagnostic.String())
		}
		if !strings.Contains(diagnostic.String(), "Continue with coolship deploy? [Y/n]") {
			t.Fatalf("answer %q: stderr %s", test.answer, diagnostic.String())
		}
		switch test.calls {
		case 1:
			if ui.ExitCode(err) != 2 || !errors.Is(err, auth.ErrContextNotFound) {
				t.Fatalf("declined: err %v, exit %d", err, ui.ExitCode(err))
			}
		case 2:
			if err != nil || contexts[1] != "home" {
				t.Fatalf("accepted: err %v, contexts %q", err, contexts)
			}
		}
	}
}

func TestFixIsOfferedOnlyToAPersonWithHintsOn(t *testing.T) {
	off := false
	failure := &service.InputError{Err: auth.MissingCredentials("/nowhere/config.json")}
	for _, test := range []struct {
		name        string
		interactive bool
		args        []string
		opts        []cmd.Option
	}{
		{"noninteractive", false, []string{"status"}, nil},
		{"json", true, []string{"status", "--format", "json"}, nil},
		{"hints off", true, []string{"status"}, []cmd.Option{cmd.WithPreferences(preferences.Report{Preferences: preferences.Preferences{Hints: &off}})}},
		{"environment credentials", true, []string{"status"}, []cmd.Option{cmd.WithEnvironment(func(name string) string {
			if name == "COOLSHIP_TOKEN" {
				return "t"
			}
			return ""
		})}},
		{"login itself", true, []string{"logout", "home"}, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			app := fakeApplication{
				status: func(context.Context, service.Options) (service.StatusResult, error) {
					return service.StatusResult{}, failure
				},
				logout: func(context.Context, service.LogoutOptions) (service.LogoutResult, error) {
					return service.LogoutResult{}, failure
				},
			}
			var out, diagnostic bytes.Buffer
			err := cmd.Execute(context.Background(), app, ui.Streams{In: strings.NewReader("\n"), Out: &out, Err: &diagnostic, Interactive: test.interactive},
				"test", test.args, test.opts...)
			if !errors.Is(err, failure) || diagnostic.Len() != 0 {
				t.Fatalf("err %v, stderr %q", err, diagnostic.String())
			}
			var stderr bytes.Buffer
			if _ = ui.ReportError(ui.Streams{Err: &stderr}, "human", err); stderr.Len() == 0 {
				t.Fatal("an unoffered failure is not printed by the boundary")
			}
		})
	}
}

func TestInitAsksToDeployAndDeploysTheSameTarget(t *testing.T) {
	var deployed []string
	app := fakeApplication{
		init: func(context.Context, service.InitOptions, service.Selector, service.ConfirmInit, service.Emitter) (service.InitResult, error) {
			return service.InitResult{Target: service.TargetInfo{Target: "web", ApplicationUUID: "a-1"}}, nil
		},
		state: func(context.Context, service.Options) (service.ProjectState, error) {
			return service.ProjectState{EnvFile: ".env", LocalVariables: 2}, nil
		},
		deploy: func(_ context.Context, options service.DeployOptions, _ service.Emitter) (service.DeployResult, error) {
			deployed = append(deployed, options.Target)
			return service.DeployResult{DeploymentUUID: "d-1", Status: "finished"}, nil
		},
	}
	for _, test := range []struct {
		answer string
		want   []string
	}{{"\n", nil}, {"y\n", []string{"web"}}} {
		deployed = nil
		out, diagnostic, err := executeInteractive(t, app, test.answer, "init", "--yes", "--target", "web")
		if err != nil || len(deployed) != len(test.want) || (len(deployed) == 1 && deployed[0] != "web") {
			t.Fatalf("answer %q: deployed %q, err %v, out %s", test.answer, deployed, err, out)
		}
		want := "Next:\n  coolship env push --target web        send the 2 variables in .env to Coolify\n  coolship domain set URL --target web  give the application a domain\nDeploy now? [y/N] "
		if !strings.HasPrefix(diagnostic, want) {
			t.Fatalf("answer %q: stderr %q, want prefix %q", test.answer, diagnostic, want)
		}
	}
}

func TestLinkHintsComeFromTheApplicationState(t *testing.T) {
	app := fakeApplication{
		link: func(context.Context, service.LinkOptions, service.Selector, service.Confirm) (service.LinkResult, error) {
			return service.LinkResult{Path: "coolship.toml", Target: service.TargetInfo{Application: "web"}}, nil
		},
		state: func(context.Context, service.Options) (service.ProjectState, error) {
			return service.ProjectState{Domains: []string{"https://web.example.com"}, Deployed: true}, nil
		},
	}
	_, diagnostic, err := executeInteractive(t, app, "", "link")
	if err != nil || diagnostic != "Next:\n  coolship logs  read its logs\n  coolship open  open it in a browser\n" {
		t.Fatalf("stderr %q, err %v", diagnostic, err)
	}
}

func TestFirstDeployCanLogInAndLinkOnce(t *testing.T) {
	for _, accept := range []bool{false, true} {
		t.Run(map[bool]string{true: "login", false: "decline"}[accept], func(t *testing.T) {
			s := &server{}
			instance := newServer(t, s)
			dir := projectDirectory(t)
			path := filepath.Join(t.TempDir(), "config.json")
			answers := "y\n1\nn\n"
			if accept {
				answers = "y\n1\ny\n" + instance.URL + "\nhome\n" + testToken + "\n1\n"
			}
			run := executeWithFix(t, path, dir, answers, "deploy", "--no-wait", "--target", "site")
			if run.result != nil || !strings.Contains(run.err, "Log in to Coolify to continue?") || strings.Contains(run.err, "no_credentials") {
				t.Fatalf("first deploy: %v\n%s", run.result, run.err)
			}
			if !accept {
				for _, f := range []string{path, filepath.Join(dir, "coolship.toml")} {
					if _, err := os.Stat(f); !os.IsNotExist(err) {
						t.Fatalf("unexpected setup file %s: %v", f, err)
					}
				}
				if len(s.counts()) != 0 {
					t.Fatal(s.counts())
				}
			} else if data, err := os.ReadFile(filepath.Join(dir, "coolship.toml")); err != nil || !strings.Contains(string(data), "[apps.site]") {
				t.Fatalf("target lost after login: %s %v", data, err)
			} else if s.counts()["POST /api/v1/deploy"] != 1 {
				t.Fatalf("requests %v\n%s", s.counts(), run.err)
			}
		})
	}
}
