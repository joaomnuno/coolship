package cmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joaomnuno/coolship/cmd"
	"github.com/joaomnuno/coolship/internal/auth"
	"github.com/joaomnuno/coolship/internal/config"
	"github.com/joaomnuno/coolship/internal/coolify"
	"github.com/joaomnuno/coolship/internal/service"
	"github.com/joaomnuno/coolship/internal/ui"
)

const betaSingleProject = `version = 1

[project]
context = 'home'
project = 'Personal'
environment = 'production'
application = 'fenix-bot'
`

const betaWebProject = `[apps.web]
context = 'home'
project = 'Personal'
environment = 'production'
application = 'fenix-bot'
root = 'apps/web' # keep the web root on relink
dev = 'npm run dev' # local command
`

const betaAPIProject = `# API binding
[apps.api]
context = 'work'
project = 'Personal'
environment = 'production'
application = 'fenix-api'
root = 'apps/api'
dev = 'go run .'
`

func TestBetaSelectorsAndScopedEdits(t *testing.T) {
	home := newServer(t, &server{})
	work := newServer(t, &server{staging: true})
	other := projectDirectory(t)
	single := filepath.Join(other, "coolship.toml")
	writeMatrixFile(t, single, betaSingleProject)
	root := projectDirectory(t)
	webRoot, apiRoot := filepath.Join(root, "apps/web"), filepath.Join(root, "apps/api")
	for _, appRoot := range []string{webRoot, apiRoot} {
		if err := os.MkdirAll(appRoot, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(root, "coolship.toml")
	original := "# shared configuration\nversion = 1\n\n" + betaWebProject + "\n" + betaAPIProject
	writeMatrixFile(t, path, original)
	store := filepath.Join(t.TempDir(), "config.json")
	credentials := fmt.Sprintf(`{"instances":[{"name":"home","fqdn":%q,"token":%q,"default":true},{"name":"work","fqdn":%q,"token":%q}]}`, home.URL, testToken, work.URL, testToken)
	writeMatrixFile(t, store, credentials)
	app := newMatrixApp("", nil)
	for _, tc := range []struct {
		name, cwd, target, instance, environment, uuid string
		flags                                          []string
		ci                                             bool
	}{
		{name: "single binding", cwd: other, target: "default", instance: "home", environment: "production", uuid: "app-1"},
		{name: "repository root needs a target", cwd: root},
		{name: "app root implies target", cwd: apiRoot, target: "api", instance: "work", environment: "production", uuid: "app-2"},
		{name: "explicit target wins over the directory", cwd: apiRoot, flags: []string{"-t", "web"}, target: "web", instance: "home", environment: "production", uuid: "app-1"},
		{name: "target context and environment are independent", cwd: root, flags: []string{"--target", "web", "--context", "work", "--environment", "staging"}, target: "web", instance: "work", environment: "staging", uuid: "app-4"},
		{name: "CI pair overrides the binding context", cwd: root, flags: []string{"--target", "web", "--environment", "staging"}, target: "web", instance: "environment", environment: "staging", uuid: "app-4", ci: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			commandApp := app
			args := []string{"--cwd", tc.cwd, "--no-input"}
			if tc.ci {
				commandApp = newMatrixApp(work.URL, nil)
			} else {
				args = append(args, "--coolify-config", store)
			}
			args = append(args, "status", "--json")
			out, stderr, err := runMatrixCommand(t, context.Background(), commandApp, false, "", "json", append(args, tc.flags...)...)
			if tc.target == "" {
				if ui.ExitCode(err) != 2 || !strings.Contains(out, "target") || !json.Valid([]byte(out)) {
					t.Fatalf("ambiguous target: stdout=%q stderr=%q error=%v", out, stderr, err)
				}
				return
			}
			var status service.StatusResult
			if err != nil || json.Unmarshal([]byte(out), &status) != nil || status.Target.Target != tc.target ||
				status.Target.Instance != tc.instance || status.Target.Environment != tc.environment || status.Target.ApplicationUUID != tc.uuid {
				t.Fatalf("status: stdout=%q stderr=%q error=%v", out, stderr, err)
			}
		})
	}
	read := func(path string) []byte {
		t.Helper()
		value, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	edit := func(args ...string) (string, string, error) {
		return runMatrixCommand(t, context.Background(), app, false, "", "json",
			append([]string{"--cwd", root, "--coolify-config", store, "--no-input", "--json"}, args...)...)
	}
	link := []string{"link", "--target", "web", "--context", "work", "--project", "Personal", "--environment", "staging", "--application", "fenix-bot"}
	out, stderr, err := edit(append(link, "--yes", "--dry-run")...)
	if err != nil || !strings.Contains(out, `"plan":`) || string(read(path)) != original {
		t.Fatalf("relink plan: stdout=%q stderr=%q error=%v", out, stderr, err)
	}
	if _, _, err := edit(link...); ui.ExitCode(err) != 2 || string(read(path)) != original {
		t.Fatalf("relink without approval changed the binding or returned the wrong status: %v", err)
	}
	if out, stderr, err := edit(append(link, "--yes")...); err != nil {
		t.Fatalf("relink with approval: stdout=%q stderr=%q error=%v", out, stderr, err)
	}
	data := read(path)
	parsed, err := config.Parse(data)
	if err != nil || parsed.Apps["web"].Root != "apps/web" || parsed.Apps["web"].Dev != "npm run dev" ||
		parsed.Apps["web"].EnvironmentUUID != "env-2" || parsed.Apps["web"].ApplicationUUID != "app-4" ||
		!bytes.Contains(data, []byte(betaAPIProject)) || !bytes.Contains(data, []byte("# keep the web root on relink")) {
		t.Fatalf("scoped relink: %s (%v)", data, err)
	}
	if out, stderr, err := edit("unlink", "--target", "web", "--yes"); err != nil {
		t.Fatalf("unlink: stdout=%q stderr=%q error=%v", out, stderr, err)
	}
	data = read(path)
	if bytes.Contains(data, []byte("[apps.web]")) || !bytes.Contains(data, []byte(betaAPIProject)) ||
		!bytes.Contains(data, []byte("# shared configuration")) || string(read(store)) != credentials {
		t.Fatalf("unlink altered a sibling, comment, or credential file: %s", data)
	}
}

func TestBetaDeploymentOutputAndExitMatrix(t *testing.T) {
	root := projectDirectory(t)
	writeMatrixFile(t, filepath.Join(root, "coolship.toml"), betaSingleProject)
	const build = "matrix build line"
	for _, tc := range []struct {
		name, format, logFlag, state, code string
		terminal, wantBuild, cancel        bool
		exit                               int
	}{
		{name: "terminal explicit logs", format: "human", logFlag: "--logs", state: "finished", terminal: true, wantBuild: true},
		{name: "terminal hidden logs", format: "human", logFlag: "--no-logs", state: "finished", terminal: true},
		{name: "pipe explicit logs", format: "human", logFlag: "--logs", state: "finished", wantBuild: true},
		{name: "pipe hidden logs", format: "human", logFlag: "--no-logs", state: "finished"},
		{name: "JSON explicit logs on a terminal", format: "json", logFlag: "--logs", state: "finished", terminal: true, wantBuild: true},
		{name: "JSON hidden logs in a pipe", format: "json", logFlag: "--no-logs", state: "finished"},
		{name: "server failure with excerpt", format: "json", logFlag: "--no-logs", state: "failed", terminal: true, wantBuild: true, code: "unclassified", exit: 1},
		{name: "observation timeout", format: "json", logFlag: "--no-logs", state: "in_progress", code: "deployment_timeout", exit: 1},
		{name: "observation cancellation", format: "json", logFlag: "--no-logs", state: "in_progress", code: "interrupted", exit: 130, cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s := &server{
				deployment: []string{tc.state},
				buildLogs:  `[{"output":"` + build + `","type":"stdout","hidden":false}]`,
			}
			args := []string{"--cwd", root, "deploy", "--quiet", tc.logFlag, "--format", tc.format}
			if tc.state == "in_progress" && !tc.cancel {
				args = append(args, "--timeout", "1s")
			}
			if tc.cancel {
				s.beforePoll = func(r *http.Request, count int) {
					if count == 2 {
						cancel()
						<-r.Context().Done()
					}
				}
			}
			instance := newServer(t, s)
			out, stderr, err := runMatrixCommand(t, ctx, newMatrixApp(instance.URL, nil), tc.terminal, "", tc.format, args...)
			counts := s.counts()
			if ui.ExitCode(err) != tc.exit || counts["POST /api/v1/deploy"] != 1 ||
				strings.Contains(out, build) || strings.Contains(stderr, build) != tc.wantBuild ||
				strings.Contains(stderr, "Deployment deploy-1:") {
				t.Fatalf("out=%q stderr=%q error=%v requests=%v", out, stderr, err, counts)
			}
			if tc.cancel && (!errors.Is(err, context.Canceled) || counts["GET /api/v1/deployments/deploy-1"] != 2) {
				t.Fatalf("cancellation lost its cause or submitted twice: error=%v requests=%v", err, counts)
			}
			if tc.code == "deployment_timeout" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("timeout lost its cause: %v", err)
			}
			if tc.code != "" {
				var failure struct {
					Error  struct{ Code, Message string }
					Result service.DeployResult
				}
				if json.Unmarshal([]byte(out), &failure) != nil || failure.Error.Code != tc.code || failure.Error.Message == "" ||
					failure.Result.DeploymentUUID != "deploy-1" || failure.Result.Status != tc.state || failure.Result.URL == "" {
					t.Fatalf("failure envelope: %q", out)
				}
			} else if !strings.Contains(out, "deploy-1") || tc.format == "json" && !json.Valid([]byte(out)) {
				t.Fatalf("result: %q", out)
			}
		})
	}
}

func TestBetaStreamAndDevExitContracts(t *testing.T) {
	root := projectDirectory(t)
	writeMatrixFile(t, filepath.Join(root, "coolship.toml"), betaSingleProject)
	instance := newServer(t, &server{logs: []string{"2026-01-01T00:00:00Z first line\n"}, variables: []map[string]any{}})
	var childCalls int
	app := newMatrixApp(instance.URL, func(_ context.Context, spec service.ProcessSpec) (int, error) {
		childCalls++
		if spec.Dir != root || strings.Join(spec.Args, " ") != "child --json --no-input" {
			t.Errorf("unexpected child invocation: %+v", spec)
		}
		return 17, nil
	})
	run := func(format, input string, args ...string) (string, string, error) {
		return runMatrixCommand(t, context.Background(), app, false, input, format, append([]string{"--cwd", root}, args...)...)
	}
	out, stderr, err := run("json", "", "logs", "--json")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if err != nil || len(lines) != 2 || !json.Valid([]byte(lines[0])) || !json.Valid([]byte(lines[1])) ||
		!strings.Contains(lines[0], `"type":"warning"`) || !strings.Contains(lines[1], `"type":"logs"`) || !strings.Contains(lines[1], "first line") {
		t.Fatalf("runtime logs: stdout=%q stderr=%q error=%v", out, stderr, err)
	}
	stopped := newServer(t, &server{notRunning: true})
	out, stderr, err = runMatrixCommand(t, context.Background(), newMatrixApp(stopped.URL, nil), false, "", "json",
		"--cwd", root, "logs", "--follow", "--json")
	lines = strings.Split(strings.TrimSpace(out), "\n")
	if ui.ExitCode(err) != 1 || len(lines) != 2 || !json.Valid([]byte(lines[1])) ||
		!strings.Contains(lines[1], `"type":"error"`) || !strings.Contains(lines[1], `"code":"app_not_running"`) {
		t.Fatalf("runtime log refusal: stdout=%q stderr=%q error=%v", out, stderr, err)
	}
	out, stderr, err = run("json", "ADDED=fixture-value\n", "env", "diff", "--file", "-", "--exit-code", "--json")
	if ui.ExitCode(err) != 1 || !json.Valid([]byte(out)) || !strings.Contains(out, "ADDED") || strings.Contains(out, "fixture-value") ||
		strings.Contains(out, `"error":`) || strings.Contains(stderr, "Error") {
		t.Fatalf("drift: stdout=%q stderr=%q error=%v", out, stderr, err)
	}
	out, stderr, err = run("human", "", "dev", "--no-input", "--", "child", "--json", "--no-input")
	if ui.ExitCode(err) != 17 || out != "" || strings.Contains(stderr, "Error") || childCalls != 1 {
		t.Fatalf("dev passthrough: stdout=%q stderr=%q error=%v calls=%d", out, stderr, err, childCalls)
	}
	out, stderr, err = run("json", "", "--json", "dev", "--", "child")
	if ui.ExitCode(err) != 2 || !json.Valid([]byte(out)) || !strings.Contains(out, `"error":`) || childCalls != 1 {
		t.Fatalf("dev format refusal: stdout=%q stderr=%q error=%v calls=%d", out, stderr, err, childCalls)
	}
}

func newMatrixApp(address string, runner func(context.Context, service.ProcessSpec) (int, error)) *service.App {
	var token string
	if address != "" {
		token = testToken
	}
	return service.New(service.Dependencies{
		NewBackend: func(credentials auth.Credentials) (service.Backend, error) {
			return coolify.NewClient(credentials.URL, credentials.Token)
		},
		CredentialURL: address, CredentialToken: token,
		PollInterval: 5 * time.Millisecond, RunProcess: runner,
	})
}

func runMatrixCommand(t *testing.T, ctx context.Context, app *service.App, terminal bool, input, format string, args ...string) (string, string, error) {
	t.Helper()
	var out, stderr bytes.Buffer
	streams := ui.Streams{In: strings.NewReader(input), Out: &out, Err: &stderr, Interactive: terminal, OutTerminal: terminal, ErrTerminal: terminal}
	err := cmd.Execute(ctx, app, streams, "test-version", args)
	if writeErr := ui.ReportError(streams, format, err); writeErr != nil {
		t.Fatal(writeErr)
	}
	return out.String(), stderr.String(), err
}

func writeMatrixFile(t *testing.T, path, value string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
}
