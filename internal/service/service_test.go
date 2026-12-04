package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joaomnuno/coolship/internal/auth"
	"github.com/joaomnuno/coolship/internal/config"
	"github.com/joaomnuno/coolship/internal/coolify"
	"github.com/joaomnuno/coolship/internal/gitinfo"
	"github.com/joaomnuno/coolship/internal/models"
	"github.com/joaomnuno/coolship/internal/preferences"
	"github.com/joaomnuno/coolship/internal/problem"
	"github.com/joaomnuno/coolship/internal/project"
	"github.com/joaomnuno/coolship/internal/resolver"
	"github.com/joaomnuno/coolship/internal/sshkey"
)

type fakeBackend struct {
	// mu guards the reads status runs concurrently: resolution's and the
	// deployment history.
	mu           sync.Mutex
	projects     []models.Project
	environments []models.Environment
	application  models.Application
	receipts     []models.DeploymentReceipt
	deployments  []models.Deployment
	snapshots    []string
	logServices  []string
	calls        map[string]int
	readError    error
	versionError error
	// version overrides the answer of GET /version; empty answers a release
	// other than the verified baseline.
	version      string
	variables    []models.EnvironmentVariable
	upserts      [][]models.EnvironmentVariableInput
	deleted      []string
	lastDeploy   models.DeployRequest
	more         map[string]models.Application // applications beyond app-1
	processes    []ProcessSpec
	exitCode     int
	domainUpdate models.DomainUpdate
	// dropRedirects makes the server keep a Compose application's domains
	// but not their redirects, as one without per-service redirects would.
	dropRedirects bool
	teamError     error
	servers       []models.Server
	created       []models.ApplicationSpec
	createError   error
	deployError   error
	logsErrors    []error // per Logs call; nil entries answer normally
	// stopAfter is how many Logs calls are answered before the container goes
	// away: later calls refuse, and the application reads exited:unhealthy.
	stopAfter int
	// The fake Git inspector lives here too, so one fixture drives a test.
	repository      gitinfo.Repository
	repositoryError error
	inspected       []string
	// Lifecycle: history rows the list endpoint returns, the statuses the
	// application reports after a stop was requested, and canned answers.
	history      []models.DeploymentRecord
	historyError error
	stopStatuses []string
	stopped      bool
	stopError    error
	receipt      models.ActionReceipt
	actionError  error
	deleteError  error
	// deletedVolumes records the choice delete sent, so a test can pin that
	// --keep-volumes reaches the server as delete_volumes=false.
	deletedVolumes bool
	lastForce      bool
	cancelled      []string
	cancelError    error
	// Private sources: what the anonymous probe answers per remote (absent
	// means unreachable), the GitHub Apps with the branches each can list per
	// repository (absent means the app cannot reach it), and the keys
	// Coolify holds.
	heads       map[string][]string
	probed      []string
	githubApps  []models.GitHubApp
	branches    map[string][]models.GitHubBranch // "id owner/repo"
	branchError error
	sourceError error
	keys        []models.PrivateKey
	createdKeys []string // private keys as received, to prove they are never printed
	keyError    error
}

func newBackend() *fakeBackend {
	application := models.Application{UUID: "app-1", Name: "api", Status: "running:healthy", FQDN: "https://app.example.com"}
	return &fakeBackend{
		projects:     []models.Project{{UUID: "project-1", Name: "Personal"}},
		environments: []models.Environment{{UUID: "env-1", Name: "production", Applications: []models.Application{application}}},
		application:  application,
		receipts:     []models.DeploymentReceipt{{ResourceUUID: "app-1", DeploymentUUID: "deploy-1"}},
		deployments:  []models.Deployment{{UUID: "deploy-1", Status: "finished"}},
		snapshots:    []string{"2026-09-09T10:00:00Z hello\n"}, calls: map[string]int{},
		servers:    []models.Server{{UUID: "server-1", Name: "Master", IP: "10.0.0.1", IsReachable: true, IsUsable: true}},
		repository: gitinfo.Repository{Remote: "https://github.com/owner/new-app", SSH: "git@github.com:owner/new-app.git", Branch: "main"},
		heads:      map[string][]string{"https://github.com/owner/new-app": {"main", "develop"}, "https://github.com/owner/flagged": {"release"}},
		githubApps: []models.GitHubApp{
			{ID: 0, UUID: "gh-public", Name: "Public GitHub", IsPublic: true},
			{ID: 1, UUID: "gh-docs", Name: "docs-app", Organization: "Org"},
		},
		branches: map[string][]models.GitHubBranch{"1 owner/new-app": {{Name: "main"}, {Name: "develop"}}, "1 owner/secret": {{Name: "main"}}},
		keys: []models.PrivateKey{
			{ID: 0, UUID: "key-0", Name: "localhost's key", Fingerprint: "f0"},
			{ID: 1, UUID: "key-app", Name: "github-app-docs", Fingerprint: "f1", IsGitRelated: true},
			{ID: 2, UUID: "key-deploy", Name: "deploy", Fingerprint: "f2"},
		},
		stopStatuses: []string{"running:healthy", "exited:unhealthy"},
		receipt:      models.ActionReceipt{Message: "Deployment request queued.", DeploymentUUID: "deploy-1"},
	}
}

func (f *fakeBackend) ListDeployments(_ context.Context, id string, take int) (models.DeploymentPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["history"]++
	if id != "app-1" {
		return models.DeploymentPage{}, errors.New("wrong application")
	}
	if f.historyError != nil {
		return models.DeploymentPage{}, f.historyError
	}
	return models.DeploymentPage{Total: len(f.history), Deployments: f.history[:min(take, len(f.history))]}, nil
}

func (f *fakeBackend) StopApplication(_ context.Context, id string) (string, error) {
	f.calls["stop"]++
	if id != "app-1" {
		return "", errors.New("wrong application")
	}
	if f.stopError != nil {
		return "", f.stopError
	}
	f.stopped = true
	return "Application stopping request queued.", nil
}

func (f *fakeBackend) StartApplication(_ context.Context, id string, force bool) (models.ActionReceipt, error) {
	f.calls["start"]++
	f.lastForce = force
	if id != "app-1" {
		return models.ActionReceipt{}, errors.New("wrong application")
	}
	if f.actionError != nil {
		return models.ActionReceipt{}, f.actionError
	}
	return f.receipt, nil
}

func (f *fakeBackend) DeleteApplication(_ context.Context, id string, deleteVolumes bool) (string, error) {
	f.calls["delete"]++
	f.deletedVolumes = deleteVolumes
	if id != "app-1" {
		return "", errors.New("wrong application")
	}
	if f.deleteError != nil {
		return "", f.deleteError
	}
	return "Application deletion request queued.", nil
}

func (f *fakeBackend) RestartApplication(_ context.Context, id string) (models.ActionReceipt, error) {
	f.calls["restart"]++
	if id != "app-1" {
		return models.ActionReceipt{}, errors.New("wrong application")
	}
	if f.actionError != nil {
		return models.ActionReceipt{}, f.actionError
	}
	return f.receipt, nil
}

func (f *fakeBackend) CancelDeployment(_ context.Context, id string) (models.CancelReceipt, error) {
	f.calls["cancel"]++
	if f.cancelError != nil {
		return models.CancelReceipt{}, f.cancelError
	}
	f.cancelled = append(f.cancelled, id)
	return models.CancelReceipt{Message: "Deployment cancelled successfully.", DeploymentUUID: id, Status: "cancelled-by-user"}, nil
}

func (f *fakeBackend) ListGitHubApps(context.Context) ([]models.GitHubApp, error) {
	f.calls["github-apps"]++
	if f.sourceError != nil {
		return nil, f.sourceError
	}
	return f.githubApps, nil
}

func (f *fakeBackend) ListGitHubBranches(_ context.Context, appID int, owner, repo string) ([]models.GitHubBranch, error) {
	f.calls["github-branches"]++
	if f.branchError != nil {
		return nil, f.branchError
	}
	branches, ok := f.branches[fmt.Sprintf("%d %s/%s", appID, strings.ToLower(owner), strings.ToLower(repo))]
	if !ok {
		return nil, statusError{code: 404}
	}
	return branches, nil
}

func (f *fakeBackend) ListPrivateKeys(context.Context) ([]models.PrivateKey, error) {
	f.calls["keys"]++
	if f.keyError != nil {
		return nil, f.keyError
	}
	return f.keys, nil
}

func (f *fakeBackend) CreatePrivateKey(_ context.Context, name, description, privateKey string) (models.PrivateKey, error) {
	f.calls["create-key"]++
	if f.keyError != nil {
		return models.PrivateKey{}, f.keyError
	}
	f.createdKeys = append(f.createdKeys, privateKey)
	created := models.PrivateKey{ID: 100 + len(f.createdKeys), UUID: "key-" + name, Name: name, Description: description, PublicKey: "ssh-ed25519 PUBLIC " + name}
	f.keys = append(f.keys, created)
	return models.PrivateKey{UUID: created.UUID, Name: name, Description: description}, nil
}

func (f *fakeBackend) ListServers(context.Context) ([]models.Server, error) {
	f.calls["servers"]++
	return f.servers, nil
}

// CreateProject adds a project whose environments mirror the existing one.
func (f *fakeBackend) CreateProject(_ context.Context, name, _ string) (models.Project, error) {
	f.calls["create-project"]++
	created := models.Project{UUID: "project-" + name, Name: name}
	f.projects = append(f.projects, created)
	return created, nil
}

// CreateApplication records the request and makes the application resolvable
// under env-1, as the server would list it afterwards.
func (f *fakeBackend) CreateApplication(_ context.Context, spec models.ApplicationSpec) (models.CreatedApplication, error) {
	f.calls["create-application"]++
	if f.createError != nil {
		return models.CreatedApplication{}, f.createError
	}
	f.created = append(f.created, spec)
	uuid := "app-" + spec.Name
	application := models.Application{UUID: uuid, Name: spec.Name, Status: "exited", FQDN: "https://" + uuid + ".example.com"}
	f.environments[0].Applications = append(f.environments[0].Applications, application)
	if f.more == nil {
		f.more = map[string]models.Application{}
	}
	f.more[uuid] = application
	return models.CreatedApplication{UUID: uuid, Domains: application.FQDN}, nil
}

func (f *fakeBackend) ListEnvironmentVariables(_ context.Context, id string) ([]models.EnvironmentVariable, error) {
	// ProjectState reads the variables beside the deployment history.
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["envs"]++
	if id != "app-1" {
		return nil, errors.New("wrong application")
	}
	return f.variables, nil
}

func (f *fakeBackend) UpsertEnvironmentVariables(_ context.Context, id string, items []models.EnvironmentVariableInput) error {
	f.calls["upsert"]++
	if id != "app-1" {
		return errors.New("wrong application")
	}
	f.upserts = append(f.upserts, items)
	return nil
}

func (f *fakeBackend) DeleteEnvironmentVariable(_ context.Context, id, variableUUID string) error {
	f.calls["delete"]++
	if id != "app-1" {
		return errors.New("wrong application")
	}
	f.deleted = append(f.deleted, variableUUID)
	return nil
}

func (f *fakeBackend) UpdateApplicationDomains(_ context.Context, id string, update models.DomainUpdate) error {
	f.calls["domains"]++
	if id != "app-1" {
		return errors.New("wrong application")
	}
	f.domainUpdate = update
	// The server keeps a URL's port apart from the domain, as Coolify 4.3.21
	// does; the fake knows port 3000 as the one the tests send.
	if update.Services != nil {
		// The server replaces the map whole and keeps only the services it
		// knows; the fake knows the ones named "unknown" are not in the file.
		f.application.ComposeDomains = nil
		for _, service := range update.Services {
			if service.Name == "unknown" {
				continue
			}
			if f.dropRedirects {
				service.Redirect = ""
			}
			service.Domain = strings.ReplaceAll(service.Domain, ":3000", "")
			f.application.ComposeDomains = append(f.application.ComposeDomains, service)
		}
		return nil
	}
	f.application.FQDN = strings.ReplaceAll(strings.Join(update.Domains, ","), ":3000", "")
	return nil
}

// composeBackend is a fake whose application runs a Compose file: no FQDN,
// and a domain per service as Coolify stores them.
func composeBackend(domains ...models.ComposeDomain) *fakeBackend {
	f := newBackend()
	f.application.FQDN = ""
	f.application.BuildPack = models.BuildPackCompose
	f.application.ComposeDomains = domains
	f.environments[0].Applications[0] = f.application
	return f
}

func (f *fakeBackend) Team(context.Context) (models.Team, error) {
	f.calls["team"]++
	if f.teamError != nil {
		return models.Team{}, f.teamError
	}
	return models.Team{ID: 7, Name: "Platform"}, nil
}

func (f *fakeBackend) Version(context.Context) (string, error) {
	f.calls["version"]++
	if f.versionError != nil {
		return "", f.versionError
	}
	if f.version != "" {
		return f.version, nil
	}
	return "4.3.18", nil
}

func (f *fakeBackend) ListProjects(context.Context) ([]models.Project, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["projects"]++
	return f.projects, nil
}

// GetProject answers like Coolify: the project with its environments, or a
// 404 for a UUID it does not hold.
func (f *fakeBackend) GetProject(_ context.Context, id string) (models.Project, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["project"]++
	for _, project := range f.projects {
		if project.UUID == id {
			project.Environments = f.environments
			return project, nil
		}
	}
	return models.Project{}, statusError{code: 404}
}

// knownProject reports whether the fake lists a project; every listed project
// shares the same environments, so a project init creates is usable at once.
func (f *fakeBackend) knownProject(id string) bool {
	for _, project := range f.projects {
		if project.UUID == id {
			return true
		}
	}
	return false
}

func (f *fakeBackend) ListEnvironments(_ context.Context, id string) ([]models.Environment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["environments"]++
	if !f.knownProject(id) {
		return nil, errors.New("wrong project")
	}
	return f.environments, nil
}
func (f *fakeBackend) GetEnvironment(_ context.Context, projectID, id string) (models.Environment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["environment"]++
	if !f.knownProject(projectID) || id != "env-1" {
		return models.Environment{}, errors.New("wrong environment")
	}
	return f.environments[0], nil
}
func (f *fakeBackend) GetApplication(_ context.Context, id string) (models.Application, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["application"]++
	if id == "app-1" {
		if f.stopped {
			// After a stop was requested the status moves through the sequence
			// one poll at a time, as the queued job would change it.
			index := f.calls["poll"]
			f.calls["poll"]++
			application := f.application
			application.Status = f.stopStatuses[min(index, len(f.stopStatuses)-1)]
			return application, nil
		}
		return f.application, nil
	}
	if application, ok := f.more[id]; ok {
		return application, nil
	}
	return models.Application{}, errors.New("wrong application")
}
func (f *fakeBackend) Deploy(_ context.Context, request models.DeployRequest) ([]models.DeploymentReceipt, error) {
	f.calls["deploy"]++
	f.lastDeploy = request
	if f.deployError != nil {
		return nil, f.deployError
	}
	if _, created := f.more[request.ApplicationUUID]; request.ApplicationUUID != "app-1" && !created {
		return nil, errors.New("wrong deployment target")
	}
	return f.receipts, nil
}
func (f *fakeBackend) GetDeployment(_ context.Context, id string) (models.Deployment, error) {
	index := f.calls["deployment"]
	f.calls["deployment"]++
	switch id {
	case "missing", "deplo":
		// "deplo" is a short ID, which the server does not know.
		return models.Deployment{}, statusError{code: 404}
	case "theirs":
		// A deployment of another application, as the server embeds its owner.
		return models.Deployment{UUID: "theirs", Status: "in_progress", Application: models.DeploymentOwner{UUID: "app-9"}}, nil
	case "old":
		return models.Deployment{UUID: "old", Status: "finished", Commit: "0cd7c4a692347804dbd076a4d7e11c847e085473", Application: models.DeploymentOwner{UUID: "app-1"}}, nil
	}
	if id != "deploy-1" {
		return models.Deployment{}, errors.New("wrong deployment identity")
	}
	if f.readError != nil {
		return models.Deployment{}, f.readError
	}
	deployment := f.deployments[min(index, len(f.deployments)-1)]
	if deployment.Application.UUID == "" {
		deployment.Application.UUID = "app-1"
	}
	return deployment, nil
}
func (f *fakeBackend) Logs(_ context.Context, id string, _ int, service string) (models.LogSnapshot, error) {
	f.logServices = append(f.logServices, service)
	index := f.calls["logs"]
	f.calls["logs"]++
	if id != "app-1" {
		return models.LogSnapshot{}, errors.New("wrong log target")
	}
	if index < len(f.logsErrors) && f.logsErrors[index] != nil {
		return models.LogSnapshot{}, f.logsErrors[index]
	}
	if f.stopAfter > 0 && index >= f.stopAfter {
		f.application.Status = "exited:unhealthy"
		return models.LogSnapshot{}, notRunningRefusal{}
	}
	return models.LogSnapshot{Logs: f.snapshots[min(index, len(f.snapshots)-1)]}, nil
}

func testApp(f *fakeBackend) (*App, *int, *int) {
	credentials, factories := 0, 0
	app := New(Dependencies{
		RunProcess: func(_ context.Context, spec ProcessSpec) (int, error) {
			f.processes = append(f.processes, spec)
			return f.exitCode, nil
		},
		ResolveCredentials: func(auth.Options) (auth.Credentials, error) {
			credentials++
			return auth.Credentials{Name: "home", URL: "https://coolify.example.com", Token: "private-token"}, nil
		},
		InspectCredentials: func(auth.Options) auth.Report {
			return auth.Report{Source: "file", Path: "/home/test/.config/coolify/config.json", Exists: true, Mode: 0o600,
				Instances: []auth.Instance{{Name: "home", URL: "https://coolify.example.com", Default: true}}, Default: "home"}
		},
		ListInstances: func(auth.Options) ([]auth.Instance, error) {
			return []auth.Instance{{Name: "home", URL: "https://coolify.example.com", Default: true}}, nil
		},
		NewBackend:   func(auth.Credentials) (Backend, error) { factories++; return f, nil },
		PollInterval: time.Millisecond,
		InspectRepository: func(_ context.Context, dir string) (gitinfo.Repository, error) {
			f.inspected = append(f.inspected, dir)
			if f.repositoryError != nil {
				return gitinfo.Repository{}, f.repositoryError
			}
			return f.repository, nil
		},
		ProbeRemote: func(_ context.Context, remote string) ([]string, error) {
			f.probed = append(f.probed, remote)
			heads, ok := f.heads[remote]
			if !ok {
				return nil, errors.New("git ls-remote: could not read Username: terminal prompts disabled")
			}
			return heads, nil
		},
		GenerateKey: func(comment string) (sshkey.Pair, error) {
			return sshkey.Pair{Private: "-----BEGIN OPENSSH PRIVATE KEY-----\nSECRET-" + comment + "\n-----END OPENSSH PRIVATE KEY-----\n", Public: "ssh-ed25519 PUBLIC " + comment}, nil
		},
	})
	return app, &credentials, &factories
}

func linkedOptions(t *testing.T) Options {
	t.Helper()
	dir := t.TempDir()
	data, err := config.Marshal(config.Config{Version: 1, Project: config.Binding{Context: "home", Project: "Personal", Environment: "production", Application: "api", Root: "."}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "coolship.toml"), data, 0600); err != nil {
		t.Fatal(err)
	}
	// A Git marker bounds discovery to this directory, whatever contains it.
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	return Options{CWD: dir}
}

func unlinkedDirectory(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestWorkflowsShareOnePreparationPerInvocation(t *testing.T) {
	for _, operation := range []string{"status", "deploy", "logs"} {
		t.Run(operation, func(t *testing.T) {
			f := newBackend()
			app, credentials, factories := testApp(f)
			options := linkedOptions(t)
			var err error
			switch operation {
			case "status":
				var result StatusResult
				result, err = app.Status(context.Background(), options)
				if result.Status != "running:healthy" || result.Target.ApplicationUUID != "app-1" {
					t.Fatalf("unexpected status: %+v", result)
				}
			case "deploy":
				_, err = app.Deploy(context.Background(), DeployOptions{Options: options}, nil)
			case "logs":
				err = app.Logs(context.Background(), LogsOptions{Options: options, Lines: 100}, nil)
			}
			if err != nil {
				t.Fatal(err)
			}
			if *credentials != 1 || *factories != 1 {
				t.Fatalf("credentials=%d clients=%d", *credentials, *factories)
			}
			for _, read := range []string{"projects", "environments", "environment", "application"} {
				if f.calls[read] != 1 {
					t.Errorf("%s resolved %d times", read, f.calls[read])
				}
			}
		})
	}
}

func TestDeploymentObservesExactIdentityAndTerminalState(t *testing.T) {
	f := newBackend()
	f.deployments = []models.Deployment{{UUID: "deploy-1", Status: "queued"}, {UUID: "deploy-1", Status: "in_progress"}, {UUID: "deploy-1", Status: "finished"}}
	app, _, _ := testApp(f)
	var states []string
	result, err := app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t)}, func(e Event) error { states = append(states, e.Status); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "finished" || !reflect.DeepEqual(states, []string{"queued", "in_progress", "finished"}) {
		t.Fatalf("result=%+v states=%v", result, states)
	}
	// A finished deployment of an application with a domain ends at the
	// application, read from the record the session already holds: the one
	// application read is preparation's.
	if result.URL != "https://app.example.com" || result.URLKind != "application" || f.calls["application"] != 1 {
		t.Fatalf("url=%q kind=%q calls=%v", result.URL, result.URLKind, f.calls)
	}
	if f.calls["deploy"] != 1 || f.calls["projects"] != 1 {
		t.Fatalf("unexpected repeated preparation/submission: %v", f.calls)
	}
}

const deploymentPageOfDeploy1 = "https://coolify.example.com/project/project-1/environment/env-1/application/app-1/deployment/deploy-1"

func TestDeploymentURLNamesTheApplicationOrItsPage(t *testing.T) {
	// No domain: the deployment page, even though it finished.
	f := newBackend()
	f.application.FQDN = ""
	f.environments[0].Applications[0].FQDN = ""
	app, _, _ := testApp(f)
	result, err := app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t)}, nil)
	if err != nil || result.URL != deploymentPageOfDeploy1 || result.URLKind != "deployment" {
		t.Fatalf("no domain: result=%+v err=%v", result, err)
	}
	// A domain list with only malformed entries counts as no domain, as open says.
	f = newBackend()
	f.application.FQDN = "not a url, ftp://files.example.com"
	f.environments[0].Applications[0].FQDN = f.application.FQDN
	app, _, _ = testApp(f)
	result, err = app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t)}, nil)
	if err != nil || result.URL != deploymentPageOfDeploy1 || result.URLKind != "deployment" {
		t.Fatalf("malformed domains: result=%+v err=%v", result, err)
	}
	// The first web URL of several is the application's, as open picks it.
	f = newBackend()
	f.application.FQDN = "https://app.example.com,https://www.example.com"
	f.environments[0].Applications[0].FQDN = f.application.FQDN
	app, _, _ = testApp(f)
	result, err = app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t)}, nil)
	if err != nil || result.URL != "https://app.example.com" || result.URLKind != "application" {
		t.Fatalf("several domains: result=%+v err=%v", result, err)
	}
	// A preview's FQDN is the production one, so a finished preview still
	// ends at its deployment page.
	f = newBackend()
	app, _, _ = testApp(f)
	result, err = app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t), PullRequest: 42}, nil)
	if err != nil || result.PullRequest != 42 || result.URL != deploymentPageOfDeploy1 || result.URLKind != "deployment" {
		t.Fatalf("preview: result=%+v err=%v", result, err)
	}
	// --no-wait has nothing to show yet.
	f = newBackend()
	app, _, _ = testApp(f)
	result, err = app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t), NoWait: true}, nil)
	if err != nil || result.Status != "queued" || result.URL != deploymentPageOfDeploy1 || result.URLKind != "deployment" {
		t.Fatalf("no-wait: result=%+v err=%v", result, err)
	}
	// Every segment of the page is escaped, the instance's trailing slash is
	// dropped, and the page hangs off the dashboard URL, so the two cannot drift.
	p := project.Context{InstanceURL: "https://coolify.example.com/", RemoteProject: models.Project{UUID: "p 1"},
		Environment: models.Environment{UUID: "e/1"}, Application: models.Application{UUID: "a?1"}}
	url, kind := resultURL(p, DeployResult{DeploymentUUID: "odd/id?x=1", Status: "finished"})
	if want := applicationPage(p) + "/deployment/odd%2Fid%3Fx=1"; url != want || kind != "deployment" {
		t.Fatalf("escaping: url=%q kind=%q want %q", url, kind, want)
	}
	if applicationPage(p) != "https://coolify.example.com/project/p%201/environment/e%2F1/application/a%3F1" {
		t.Fatalf("application page: %q", applicationPage(p))
	}
}

func TestDeploymentFailureContracts(t *testing.T) {
	for _, test := range []struct {
		name   string
		alter  func(*fakeBackend)
		noWait bool
		want   string
	}{
		{"missing receipt", func(f *fakeBackend) { f.receipts = nil }, false, "did not confirm"},
		{"wrong resource", func(f *fakeBackend) { f.receipts[0].ResourceUUID = "someone-else" }, false, "did not confirm"},
		{"message only", func(f *fakeBackend) { f.receipts[0].DeploymentUUID = "" }, false, "did not confirm"},
		{"multiple receipts", func(f *fakeBackend) { f.receipts = append(f.receipts, f.receipts[0]) }, false, "multiple deployments"},
		{"remote failed", func(f *fakeBackend) { f.deployments[0].Status = "failed" }, false, "deploy-1: ended with status failed"},
		{"remote cancelled", func(f *fakeBackend) { f.deployments[0].Status = "cancelled-by-user" }, false, "cancelled-by-user"},
		{"wrong identity", func(f *fakeBackend) { f.deployments[0].UUID = "another-deploy" }, false, "different deployment identity"},
		{"read failed", func(f *fakeBackend) { f.readError = errors.New("network unavailable") }, false, "deploy-1: observation stopped"},
		{"queued only", func(*fakeBackend) {}, true, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newBackend()
			test.alter(f)
			app, _, _ := testApp(f)
			result, err := app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t), NoWait: test.noWait}, nil)
			if test.want == "" {
				if err != nil || result.Status != "queued" || f.calls["deployment"] != 0 {
					t.Fatalf("result=%+v err=%v calls=%v", result, err, f.calls)
				}
			} else if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("want %q, got %v", test.want, err)
			}
			if f.calls["deploy"] != 1 {
				t.Fatalf("submission repeated: %v", f.calls)
			}
			// Once a deployment has an identity its page is named, whatever
			// stopped the observation; before that there is nothing to point at.
			if result.DeploymentUUID == "" {
				if result.URL != "" || result.URLKind != "" {
					t.Fatalf("url without a deployment: %+v", result)
				}
			} else if result.URL != deploymentPageOfDeploy1 || result.URLKind != "deployment" {
				t.Fatalf("url=%q kind=%q", result.URL, result.URLKind)
			}
		})
	}
}

func TestDeploymentCancellationRetainsRecoveryIdentity(t *testing.T) {
	f := newBackend()
	app, _, _ := testApp(f)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result, err := app.Deploy(ctx, DeployOptions{Options: linkedOptions(t)}, func(Event) error { cancel(); return nil })
	var deploymentError *DeploymentError
	if !errors.Is(err, context.Canceled) || !errors.As(err, &deploymentError) || result.DeploymentUUID != "deploy-1" {
		t.Fatalf("result=%+v error=%v", result, err)
	}
	if f.calls["deployment"] != 0 || f.calls["deploy"] != 1 {
		t.Fatal(f.calls)
	}
}

func TestUnknownDeploymentStateTimesOut(t *testing.T) {
	f := newBackend()
	f.deployments[0].Status = "future-state"
	app, _, _ := testApp(f)
	result, err := app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t), Timeout: 20 * time.Millisecond}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected timeout, got %v", err)
	}
	// The flag is named, the deployment identity is kept for a follow-up,
	// and the context's own words are not repeated.
	var timeout *TimeoutError
	if !errors.As(err, &timeout) || !strings.Contains(err.Error(), "deploy-1: --timeout 20ms elapsed") || strings.Contains(err.Error(), "deadline exceeded") || result.DeploymentUUID != "deploy-1" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

// clientTimeout is net/http's client-timeout error as the adapter reports it:
// it satisfies errors.Is(context.DeadlineExceeded) and Timeout(), while the
// command's own context has no deadline.
type clientTimeout struct{}

func (clientTimeout) Error() string {
	return "Coolify GET /api/v1/deployments/deploy-1: request timed out"
}
func (clientTimeout) Is(target error) bool { return target == context.DeadlineExceeded }
func (clientTimeout) Timeout() bool        { return true }

func TestRequestTimeoutWhileObservingIsNotTheFlag(t *testing.T) {
	f := newBackend()
	f.readError = clientTimeout{}
	app, _, _ := testApp(f)
	result, err := app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t), Timeout: 30 * time.Second}, nil)
	var timeout *TimeoutError
	if errors.As(err, &timeout) || strings.Contains(err.Error(), "--timeout") {
		t.Fatalf("a request timeout was reported as the flag: %v", err)
	}
	if !strings.Contains(err.Error(), "deploy-1: observation stopped") || !strings.Contains(err.Error(), "request timed out") || result.DeploymentUUID != "deploy-1" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestDeploymentRefusalsNameTheRemedy(t *testing.T) {
	f := newBackend()
	f.deployError = statusError{code: 429}
	app, _, _ := testApp(f)
	_, err := app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t)}, nil)
	var status interface{ HTTPStatusCode() int }
	if err == nil || !strings.Contains(err.Error(), "server deployment queue is full") || !errors.As(err, &status) || status.HTTPStatusCode() != 429 {
		t.Fatalf("queue full: %v", err)
	}
	f = newBackend()
	f.receipts = []models.DeploymentReceipt{{ResourceUUID: "app-1", Message: "Deployment already queued for this commit."}}
	app, _, _ = testApp(f)
	_, err = app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t)}, nil)
	if err == nil || !strings.Contains(err.Error(), "already queued") || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("already queued: %v", err)
	}
	// The server sends that message with a UUID it generated but never queued;
	// the message decides, and nothing is observed.
	f.receipts[0].DeploymentUUID = "never-queued"
	_, err = app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t)}, nil)
	if err == nil || !strings.Contains(err.Error(), "already queued") || !strings.Contains(err.Error(), "--force") || f.calls["deployment"] != 0 {
		t.Fatalf("already queued with a uuid: err=%v calls=%v", err, f.calls)
	}
	// A deployment the server answered with and then dropped is reported as
	// dropped, with the identity kept, not as "may still be running".
	f = newBackend()
	f.readError = statusError{code: 404}
	app, _, _ = testApp(f)
	result, err := app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t)}, nil)
	var dropped *DeploymentError
	if !errors.As(err, &dropped) || dropped.DeploymentUUID != "deploy-1" || result.DeploymentUUID != "deploy-1" {
		t.Fatalf("dropped: result=%+v err=%v", result, err)
	}
	if !strings.Contains(err.Error(), "no longer holds this deployment (HTTP 404)") || !strings.Contains(err.Error(), "--force") || strings.Contains(err.Error(), "may still be running") || !errors.As(err, &status) {
		t.Fatalf("dropped: %v", err)
	}
	// The server applies the queued check per pull request, so preview gets
	// the same remedy; only another refusal is about the pull request itself.
	f = newBackend()
	f.receipts = []models.DeploymentReceipt{{ResourceUUID: "app-1", DeploymentUUID: "never-queued", Message: "Deployment already queued for this commit."}}
	app, _, _ = testApp(f)
	_, err = app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t), PullRequest: 42}, nil)
	if err == nil || !strings.Contains(err.Error(), "--force") || strings.Contains(err.Error(), "know the pull request") {
		t.Fatalf("already queued preview: %v", err)
	}
	f.receipts = []models.DeploymentReceipt{{ResourceUUID: "app-1", Message: "Pull request 42 not found for this resource."}}
	_, err = app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t), PullRequest: 42}, nil)
	if err == nil || !strings.Contains(err.Error(), "Pull request 42 not found") || !strings.Contains(err.Error(), "know the pull request") || strings.Contains(err.Error(), "--force") {
		t.Fatalf("unknown pull request: %v", err)
	}
	// Any other message-only receipt is reported as the server put it.
	f = newBackend()
	f.receipts = []models.DeploymentReceipt{{ResourceUUID: "app-1", Message: "Something else."}}
	app, _, _ = testApp(f)
	_, err = app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t)}, nil)
	if err == nil || !strings.Contains(err.Error(), "Something else.") || strings.Contains(err.Error(), "--force") {
		t.Fatalf("other refusal: %v", err)
	}
}

type notRunningRefusal struct{}

func (notRunningRefusal) Error() string    { return "application is not running" }
func (notRunningRefusal) NotRunning() bool { return true }

func TestLogsNameTheStatusWhenTheApplicationIsNotRunning(t *testing.T) {
	f := newBackend()
	f.application.Status = "exited:unhealthy"
	f.environments[0].Applications[0].Status = "exited:unhealthy"
	f.logsErrors = []error{notRunningRefusal{}}
	app, _, _ := testApp(f)
	var events []Event
	collect := func(e Event) error { events = append(events, e); return nil }
	err := app.Logs(context.Background(), LogsOptions{Options: linkedOptions(t), Lines: 10}, collect)
	want := "application is not running (status exited:unhealthy)"
	var refusal notRunningRefusal
	if err == nil || !strings.HasPrefix(err.Error(), want) || !errors.As(err, &refusal) || len(events) != 0 {
		t.Fatalf("err=%v events=%v", err, events)
	}
	// Following stops with the same words once the container goes away.
	f.logsErrors = []error{nil, notRunningRefusal{}}
	f.calls["logs"] = 0
	err = app.Logs(context.Background(), LogsOptions{Options: linkedOptions(t), Lines: 10, Follow: true}, collect)
	if err == nil || !strings.HasPrefix(err.Error(), want) || strings.Contains(err.Error(), "log follow stopped") || len(events) != 1 {
		t.Fatalf("follow: err=%v events=%v", err, events)
	}
	// A container that goes away while following is reported with the status
	// read at that moment, not the one seen when the follow started.
	f = newBackend()
	f.stopAfter = 1
	app, _, _ = testApp(f)
	events = nil
	err = app.Logs(context.Background(), LogsOptions{Options: linkedOptions(t), Lines: 10, Follow: true}, collect)
	if err == nil || !strings.HasPrefix(err.Error(), want) || strings.Contains(err.Error(), "running:healthy") || len(events) != 1 || f.calls["application"] != 2 {
		t.Fatalf("follow past a stop: err=%v events=%v calls=%v", err, events, f.calls)
	}
	// Other failures keep their own words.
	f = newBackend()
	app, _, _ = testApp(f)
	f.logsErrors = []error{errors.New("network unavailable")}
	f.calls["logs"] = 0
	if err := app.Logs(context.Background(), LogsOptions{Options: linkedOptions(t), Lines: 10}, collect); err == nil || err.Error() != "network unavailable" {
		t.Fatalf("other failure: %v", err)
	}
}

// TestLogsRetryWhileStatusSaysRunning covers a Coolify status of
// running:healthy alongside a "not running" logs refusal: the two endpoints
// disagree briefly during a Compose recreate, or when a one-shot service has
// exited. The retry either catches the container coming back, or gives up
// with wording that does not contradict itself.
func TestLogsRetryWhileStatusSaysRunning(t *testing.T) {
	// The container shows up partway through the retry window.
	f := newBackend()
	f.logsErrors = []error{notRunningRefusal{}, notRunningRefusal{}, nil}
	app, _, _ := testApp(f)
	var events []Event
	collect := func(e Event) error { events = append(events, e); return nil }
	err := app.Logs(context.Background(), LogsOptions{Options: linkedOptions(t), Lines: 10}, collect)
	if err != nil || len(events) != 1 || events[0].Type != "logs" {
		t.Fatalf("eventual success: err=%v events=%v", err, events)
	}
	if f.calls["logs"] != 3 {
		t.Fatalf("eventual success: logs calls=%d", f.calls["logs"])
	}

	// The container never shows up within the retry window; the refusal
	// names the actual, non-contradictory situation instead of the generic
	// "not running" wording, and does not claim --deploy or start would help.
	f = newBackend()
	f.logsErrors = []error{
		notRunningRefusal{}, notRunningRefusal{}, notRunningRefusal{},
		notRunningRefusal{}, notRunningRefusal{}, notRunningRefusal{},
	}
	app, _, _ = testApp(f)
	events = nil
	err = app.Logs(context.Background(), LogsOptions{Options: linkedOptions(t), Lines: 10}, collect)
	want := "Coolify reports the application as running:healthy but has no running container to read logs from yet; this happens briefly after a deployment, or when a Compose service has exited. Retry in a moment."
	var refusal notRunningRefusal
	if err == nil || err.Error() != want || !errors.As(err, &refusal) || len(events) != 0 {
		t.Fatalf("giving up: err=%v events=%v", err, events)
	}
	if strings.Contains(err.Error(), "deploy it, or start it in Coolify") {
		t.Fatalf("giving up: kept the generic not-running wording: %v", err)
	}
	if f.calls["logs"] != len(f.logsErrors) {
		t.Fatalf("giving up: logs calls=%d", f.calls["logs"])
	}

	// The status itself stops saying running partway through the retry
	// window (the container was stopped, not just slow to appear): the
	// retry stops at once with the existing not-running wording, instead of
	// running out the rest of the window or claiming the application is
	// still running.
	f = newBackend()
	f.logsErrors = []error{notRunningRefusal{}, notRunningRefusal{}, notRunningRefusal{}, notRunningRefusal{}, notRunningRefusal{}, notRunningRefusal{}}
	f.stopped = true
	// The first status is read during resolution, before Logs is even
	// called; the second is retryLogsIfRunning's own fresh read, and the
	// third is the one taken after the first retry.
	f.stopStatuses = []string{"running:healthy", "running:healthy", "exited:unhealthy"}
	app, _, _ = testApp(f)
	events = nil
	err = app.Logs(context.Background(), LogsOptions{Options: linkedOptions(t), Lines: 10}, collect)
	wantExited := "application is not running (status exited:unhealthy); deploy it, or start it in Coolify, before reading its logs"
	if err == nil || err.Error() != wantExited || !errors.As(err, &refusal) || len(events) != 0 {
		t.Fatalf("status stops running mid-window: err=%v events=%v", err, events)
	}
	if f.calls["logs"] != 2 {
		t.Fatalf("status stops running mid-window: logs calls=%d, want the retry to stop at once", f.calls["logs"])
	}

	// Cancelling mid-retry stops the wait instead of exhausting it.
	f = newBackend()
	f.logsErrors = []error{notRunningRefusal{}}
	app, _, _ = testApp(f)
	app.deps.PollInterval = 50 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(5 * time.Millisecond)
		cancel()
	}()
	events = nil
	err = app.Logs(ctx, LogsOptions{Options: linkedOptions(t), Lines: 10}, collect)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel mid-retry: %v", err)
	}
}

func TestLinkSelectionFailuresNameTheFlags(t *testing.T) {
	f := newBackend()
	f.projects = append(f.projects, models.Project{UUID: "project-2", Name: "Personal"})
	app, _, _ := testApp(f)
	options := Options{CWD: unlinkedDirectory(t)}
	_, err := app.Link(context.Background(), LinkOptions{Options: options, Project: "Personal", Application: "api"}, nil, nil)
	var ambiguous *resolver.AmbiguousError
	if !errors.Is(err, ErrInput) || !errors.As(err, &ambiguous) || !strings.HasPrefix(err.Error(), "link: 2 projects match \"Personal\"") || !strings.Contains(err.Error(), "--project-uuid") {
		t.Fatalf("ambiguous: %v", err)
	}
	if strings.Contains(err.Error(), "run coolship link") || strings.Contains(err.Error(), "link an explicit UUID") {
		t.Fatalf("advice for a linked command leaked into link: %v", err)
	}
	_, err = app.Link(context.Background(), LinkOptions{Options: options, Project: "Missing", Application: "api"}, nil, nil)
	var missing *resolver.MissingError
	if !errors.Is(err, ErrInput) || !errors.As(err, &missing) || !strings.HasPrefix(err.Error(), "link: no project named \"Missing\"") || !strings.Contains(err.Error(), "--project") || strings.Contains(err.Error(), "check the binding") {
		t.Fatalf("missing: %v", err)
	}
	// Later commands keep the resolver's advice, which applies to them.
	f = newBackend()
	f.projects = append(f.projects, models.Project{UUID: "project-2", Name: "Personal"})
	app, _, _ = testApp(f)
	if _, err := app.Status(context.Background(), linkedOptions(t)); err == nil || !strings.Contains(err.Error(), "link an explicit UUID") {
		t.Fatalf("status: %v", err)
	}
}

func TestLinkUsesTheSingleDefaultInstanceWithoutAsking(t *testing.T) {
	f := newBackend()
	app, _, _ := testApp(f)
	instances := []auth.Instance{{Name: "work", URL: "https://work.example.com"}, {Name: "home", URL: "https://coolify.example.com", Default: true}}
	app.deps.ListInstances = func(auth.Options) ([]auth.Instance, error) { return instances, nil }
	var resolved []string
	app.deps.ResolveCredentials = func(options auth.Options) (auth.Credentials, error) {
		resolved = append(resolved, options.Context)
		return auth.Credentials{Name: options.Context, URL: "https://" + options.Context + ".example.com", Token: "private-token"}, nil
	}
	asked := 0
	selector := func(_ context.Context, kind string, choices []Choice) (string, error) {
		asked++
		if kind != "context" {
			return "", errors.New("unexpected " + kind + " choice")
		}
		return "work", nil
	}
	link := LinkOptions{Options: Options{CWD: unlinkedDirectory(t)}, Project: "Personal", Application: "api"}
	result, err := app.Link(context.Background(), link, selector, nil)
	if err != nil || asked != 0 || result.Target.Instance != "home" || !reflect.DeepEqual(resolved, []string{"home"}) {
		t.Fatalf("default: result=%+v err=%v asked=%d resolved=%v", result, err, asked, resolved)
	}
	// --context overrides the default without asking either.
	link.Options.Context, link.Replace = "work", true
	result, err = app.Link(context.Background(), link, selector, nil)
	if err != nil || asked != 0 || result.Target.Instance != "work" {
		t.Fatalf("--context: result=%+v err=%v asked=%d", result, err, asked)
	}
	// With no default the choice is asked, and a noninteractive link must be
	// told. A fresh directory: the one above now commits a context.
	instances[1].Default = false
	link.Options = Options{CWD: unlinkedDirectory(t)}
	if _, err := app.Link(context.Background(), link, nil, nil); !errors.Is(err, ErrInput) {
		t.Fatalf("noninteractive without a default: %v", err)
	}
	if _, err := app.Link(context.Background(), link, selector, nil); err != nil || asked != 1 {
		t.Fatalf("no default: err=%v asked=%d", err, asked)
	}
	// Several defaults are nobody's default; the choice is asked as well.
	instances[0].Default, instances[1].Default = true, true
	link.Options = Options{CWD: unlinkedDirectory(t)}
	if _, err := app.Link(context.Background(), link, selector, nil); err != nil || asked != 2 {
		t.Fatalf("two defaults: err=%v asked=%d", err, asked)
	}
}

func TestLinkNoInputRequiresExplicitApplication(t *testing.T) {
	app, credentials, _ := testApp(newBackend())
	opts := LinkOptions{Options: Options{CWD: unlinkedDirectory(t), Environment: "production"}, Project: "Personal", NoInput: true}
	_, err := app.Link(context.Background(), opts, nil, nil)
	if !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "--application or --application-uuid") || *credentials != 0 {
		t.Fatalf("missing application: err=%v, credential reads=%d", err, *credentials)
	}
}

func TestUnlinkPlanListsEveryNamedTarget(t *testing.T) {
	dir := unlinkedDirectory(t)
	data, err := config.Marshal(config.Config{Version: 1, Apps: map[string]config.Binding{
		"web": {Context: "home", Project: "Personal", Environment: "production", Application: "frontend", Root: "apps/web"},
		"api": {Context: "home", Project: "Personal", Environment: "production", Application: "backend", Root: "apps/api"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "coolship.toml"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	app, _, _ := testApp(newBackend())
	var plan UnlinkPlan
	accepted := func(_ context.Context, p UnlinkPlan) (bool, error) { plan = p; return true, nil }
	if _, err := app.Unlink(context.Background(), UnlinkOptions{Options: Options{CWD: dir}, All: true}, accepted); err != nil {
		t.Fatal(err)
	}
	if len(plan.Targets) != 2 || plan.Targets[0].Name != "api" || plan.Targets[0].Binding.Application != "backend" || plan.Targets[1].Name != "web" || plan.Binding.Application != "" {
		t.Fatalf("plan %+v", plan)
	}
	if _, err := os.Stat(filepath.Join(dir, "coolship.toml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("file still exists after unlink")
	}
}

func TestUnlinkSelectsOneTargetByDirectoryOrFlag(t *testing.T) {
	dir := unlinkedDirectory(t)
	apiRoot := filepath.Join(dir, "apps", "api")
	if err := os.MkdirAll(apiRoot, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "coolship.toml")
	original := "version = 1\n[apps.api]\nproject = 'Personal'\nenvironment = 'production'\napplication = 'backend'\nroot = 'apps/api'\n\n# frontend\n[apps.web]\nproject = 'Personal'\nenvironment = 'production'\napplication = 'frontend'\nroot = 'apps/web'\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	app, credentials, _ := testApp(newBackend())
	ctx := context.Background()
	if _, err := app.Unlink(ctx, UnlinkOptions{Options: Options{CWD: dir}, Yes: true}, nil); !errors.Is(err, ErrInput) {
		t.Fatalf("unselected root: %v", err)
	}
	if _, err := app.Unlink(ctx, UnlinkOptions{Options: Options{CWD: dir, Target: "api"}, All: true, Yes: true}, nil); !errors.Is(err, ErrInput) {
		t.Fatalf("conflicting selectors: %v", err)
	}
	result, err := app.Unlink(ctx, UnlinkOptions{Options: Options{CWD: apiRoot}, Yes: true}, nil)
	if err != nil || !reflect.DeepEqual(result.Targets, []string{"api"}) {
		t.Fatalf("targeted unlink: %+v (%v)", result, err)
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "[apps.api]") || !strings.HasSuffix(string(data), original[strings.Index(original, "# frontend"):]) {
		t.Fatalf("unexpected configuration: %s (%v)", data, err)
	}
	if _, err := app.Unlink(ctx, UnlinkOptions{Options: Options{CWD: dir, Target: "web"}, Yes: true}, nil); err != nil || *credentials != 0 {
		t.Fatalf("unlink missing root: %v, credential reads %d", err, *credentials)
	}
}

func TestOutputFailureStopsPolling(t *testing.T) {
	f := newBackend()
	app, _, _ := testApp(f)
	broken := errors.New("broken output")
	_, err := app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t)}, func(Event) error { return broken })
	if !errors.Is(err, broken) || f.calls["deployment"] != 0 {
		t.Fatalf("error=%v calls=%v", err, f.calls)
	}
}

func TestLogFollowOverlapAndCancellation(t *testing.T) {
	f := newBackend()
	f.snapshots = []string{"t1 a\nt2 b\n", "t2 b\nt3 b\n", "t8 restart\n"}
	app, credentials, factories := testApp(f)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var logs []string
	warnings := 0
	err := app.Logs(ctx, LogsOptions{Options: linkedOptions(t), Lines: 2, Follow: true}, func(event Event) error {
		if event.Type == "warning" {
			warnings++
		}
		if event.Type == "logs" {
			logs = append(logs, event.Logs)
			if len(logs) == 3 {
				cancel()
			}
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(logs, []string{"t1 a\nt2 b\n", "t3 b\n", "t8 restart\n"}) || warnings != 1 {
		t.Fatalf("logs=%q warnings=%d error=%v", logs, warnings, err)
	}
	if *credentials != 1 || *factories != 1 {
		t.Fatalf("credentials=%d factories=%d", *credentials, *factories)
	}
}

func TestSnapshotDelta(t *testing.T) {
	for _, test := range []struct {
		before, after, want string
		reset               bool
	}{
		{"", "t1 a\n", "t1 a\n", false},
		{"t1 a\n", "t1 a\n", "", false},
		{"t1 a\nt2 b\n", "t2 b\nt3 b\n", "t3 b\n", false},
		{"t1 a\n", "t1 a\nt1 a\n", "t1 a\n", false},
		{"t1 a\n", "t2 b\n", "t2 b\n", true},
		{"t1 a\n", "", "", true},
		// Coolify 4.3.18 omits the newline after the final line; the same line
		// must still match once a later snapshot moves it earlier.
		{"t1 a\nt2 b", "t2 b\nt3 c", "t3 c\n", false},
		{"t1 a", "t1 a", "", false},
		{"t1 a", "t1 a\nt2 b", "t2 b\n", false},
		{"", "t1 a", "t1 a\n", false},
	} {
		got, reset := snapshotDelta(test.before, test.after)
		if got != test.want || reset != test.reset {
			t.Errorf("delta(%q,%q)=(%q,%t), want (%q,%t)", test.before, test.after, got, reset, test.want, test.reset)
		}
	}
}

func TestLinkPersistsBindingAndRequiresReviewedReplacement(t *testing.T) {
	f := newBackend()
	app, _, _ := testApp(f)
	dir := unlinkedDirectory(t)
	options := LinkOptions{Options: Options{CWD: dir}, Project: "Personal", Application: "api"}
	result, err := app.Link(context.Background(), options, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Target.ApplicationUUID != "app-1" {
		t.Fatal(result)
	}
	data, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "private-token") {
		t.Fatal("credential persisted")
	}
	parsed, err := config.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Project.Context != "home" || parsed.Project.Application != "api" {
		t.Fatal(parsed)
	}
	// Same binding preserves the existing document, including comments.
	original := append([]byte("# preserve this comment\n"), data...)
	if err := os.WriteFile(result.Path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Link(context.Background(), options, nil, nil); err != nil {
		t.Fatal(err)
	}
	unchanged, _ := os.ReadFile(result.Path)
	if string(unchanged) != string(original) {
		t.Fatal("idempotent link rewrote comments")
	}
	if parsed.Project.ProjectUUID != "project-1" || parsed.Project.EnvironmentUUID != "env-1" || parsed.Project.ApplicationUUID != "app-1" {
		t.Fatalf("link did not pin every resource: %+v", parsed.Project)
	}
	// A name-only file, as earlier versions wrote, gains its pins without review.
	namesOnly := parsed
	namesOnly.Project.ProjectUUID, namesOnly.Project.EnvironmentUUID, namesOnly.Project.ApplicationUUID = "", "", ""
	namesData, err := config.Marshal(namesOnly)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(result.Path, namesData, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Link(context.Background(), options, nil, nil); err != nil {
		t.Fatalf("refreshing pins needed review: %v", err)
	}
	if refreshed, _ := os.ReadFile(result.Path); string(refreshed) != string(data) {
		t.Fatalf("refreshed file = %s, want %s", refreshed, data)
	}
	if err := os.MkdirAll(filepath.Join(filepath.Dir(result.Path), "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	options.Root = "sub"
	_, err = app.Link(context.Background(), options, nil, nil)
	if !errors.Is(err, project.ErrReplacementRequired) {
		t.Fatalf("expected replacement guard, got %v", err)
	}
	_, err = app.Link(context.Background(), options, nil, func(context.Context, LinkPlan) (bool, error) { return false, nil })
	if !errors.Is(err, ErrCancelled) {
		t.Fatal(err)
	}
	options.Replace = true
	if _, err = app.Link(context.Background(), options, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestLinkMarksTheCurrentBindingAmongTheChoices(t *testing.T) {
	// Two projects and two environments, where every project lists the same
	// environments, so a bound name also exists under a parent it is not bound to.
	backend := func() *fakeBackend {
		f := newBackend()
		f.projects = append(f.projects, models.Project{UUID: "project-2", Name: "Work"})
		f.environments[0].Applications = append(f.environments[0].Applications, models.Application{UUID: "app-2", Name: "other"})
		f.environments = append(f.environments, models.Environment{UUID: "env-2", Name: "staging"})
		return f
	}
	bound := func(t *testing.T, binding config.Binding) Options {
		t.Helper()
		dir := unlinkedDirectory(t)
		binding.Context, binding.Root = "home", "."
		data, err := config.Marshal(config.Config{Version: 1, Project: binding})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "coolship.toml"), data, 0600); err != nil {
			t.Fatal(err)
		}
		return Options{CWD: dir}
	}
	byName := config.Binding{Project: "Personal", Environment: "production", Application: "api"}
	cases := []struct {
		name    string
		options func(*testing.T) Options
		project string
		// current names the choice marked current at each step, or "" for none.
		current map[string]string
	}{
		{"bound resources by name", func(t *testing.T) Options { return bound(t, byName) }, "project-1",
			map[string]string{"project": "project-1", "environment": "env-1", "application": "app-1"}},
		{"same names under another project", func(t *testing.T) Options { return bound(t, byName) }, "project-2",
			map[string]string{"project": "project-1", "environment": "", "application": ""}},
		{"same application name under another environment", func(t *testing.T) Options {
			return bound(t, config.Binding{Project: "Personal", Environment: "staging", Application: "api"})
		}, "project-1",
			map[string]string{"project": "project-1", "environment": "env-2", "application": ""}},
		{"pinned UUIDs win over names", func(t *testing.T) Options {
			return bound(t, config.Binding{Project: "Personal", ProjectUUID: "project-2", Environment: "staging", EnvironmentUUID: "env-1", Application: "api", ApplicationUUID: "app-2"})
		}, "project-2",
			map[string]string{"project": "project-2", "environment": "env-1", "application": "app-2"}},
		{"unlinked directory", func(t *testing.T) Options { return Options{CWD: unlinkedDirectory(t)} }, "project-1",
			map[string]string{"project": "", "environment": "", "application": ""}},
		// The same names on another instance are other resources.
		{"relinked with another context", func(t *testing.T) Options {
			options := bound(t, byName)
			options.Context = "work"
			return options
		}, "project-1",
			map[string]string{"project": "", "environment": "", "application": ""}},
		{"relinked with the bound context named", func(t *testing.T) Options {
			options := bound(t, byName)
			options.Context = "home"
			return options
		}, "project-1",
			map[string]string{"project": "project-1", "environment": "env-1", "application": "app-1"}},
		{"relinked through COOLSHIP_URL", func(t *testing.T) Options {
			options := bound(t, byName)
			options.Context = "url"
			return options
		}, "project-1",
			map[string]string{"project": "", "environment": "", "application": ""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, _, _ := testApp(backend())
			options := tc.options(t)
			if options.Context == "url" {
				// Credentials from the environment carry no context name
				// that could be compared with the binding's.
				options.Context = ""
				app.deps.CredentialURL, app.deps.CredentialToken = "https://other.example.com", "other-token"
			}
			app.deps.ResolveCredentials = func(o auth.Options) (auth.Credentials, error) {
				name := o.Context
				if o.URL != "" {
					name = ""
				} else if name == "" {
					name = "home"
				}
				return auth.Credentials{Name: name, URL: "https://" + name + ".example.com", Token: "private-token"}, nil
			}
			offered := map[string][]Choice{}
			stop := errors.New("stop before writing")
			selector := func(_ context.Context, kind string, choices []Choice) (string, error) {
				offered[kind] = choices
				switch kind {
				case "project":
					return tc.project, nil
				case "environment":
					return "env-1", nil
				}
				return "", stop
			}
			if _, err := app.Link(context.Background(), LinkOptions{Options: options}, selector, nil); !errors.Is(err, stop) {
				t.Fatalf("link returned %v; want the selector to stop it at the application", err)
			}
			for _, kind := range []string{"project", "environment", "application"} {
				if len(offered[kind]) < 2 {
					t.Fatalf("%s offered %+v; want a choice among several", kind, offered[kind])
				}
				for _, choice := range offered[kind] {
					if want := choice.ID == tc.current[kind]; choice.Current != want {
						t.Errorf("%s %s (%s) current=%t; want %t", kind, choice.Name, choice.ID, choice.Current, want)
					}
				}
			}
		})
	}
}

func TestLinkCancellationDoesNotWrite(t *testing.T) {
	f := newBackend()
	f.environments[0].Applications = append(f.environments[0].Applications, models.Application{UUID: "app-2", Name: "other"})
	app, _, _ := testApp(f)
	dir := unlinkedDirectory(t)
	_, err := app.Link(context.Background(), LinkOptions{Options: Options{CWD: dir}}, func(context.Context, string, []Choice) (string, error) { return "", ErrCancelled }, nil)
	if !errors.Is(err, ErrCancelled) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "coolship.toml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled link wrote config: %v", err)
	}
}

func TestCredentialPairOverridesCommittedContextButNotExplicitFlags(t *testing.T) {
	app, _, _ := testApp(newBackend())
	app.deps.CredentialURL, app.deps.CredentialToken = "https://ci.example.com", "private-token"
	if got := app.authOptions(Options{}, "home"); got.Context != "" || got.URL != "https://ci.example.com" {
		t.Fatal(got.Context)
	}
	if got := app.authOptions(Options{Context: "explicit"}, "home"); got.Context != "explicit" {
		t.Fatal(got.Context)
	}
}

func TestDeploymentStreamsVisibleBuildLogsOnce(t *testing.T) {
	f := newBackend()
	first := `[{"command":null,"output":"Starting deployment.","type":"stdout","hidden":false},{"command":"docker build","output":"internal","type":"stdout","hidden":true}]`
	second := first[:len(first)-1] + `,{"command":null,"output":"Building docker image started.\n","type":"stdout","hidden":false}]`
	f.deployments = []models.Deployment{
		{UUID: "deploy-1", Status: "in_progress", Logs: &first},
		{UUID: "deploy-1", Status: "in_progress", Logs: &second},
		{UUID: "deploy-1", Status: "finished", Logs: &second},
	}
	app, _, _ := testApp(f)
	var builds []string
	warnings := 0
	_, err := app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t)}, func(e Event) error {
		switch e.Type {
		case "build":
			builds = append(builds, e.Logs)
		case "warning":
			warnings++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(builds, []string{"Starting deployment.\n", "Building docker image started.\n"}) || warnings != 0 {
		t.Fatalf("builds=%q warnings=%d", builds, warnings)
	}
}

func TestDeploymentToleratesWithheldAndUnreadableBuildLogs(t *testing.T) {
	broken := `{"not":"an array"}`
	for _, test := range []struct {
		name     string
		logs     *string
		warnings int
	}{
		{"withheld", nil, 0},
		{"unreadable", &broken, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newBackend()
			f.deployments = []models.Deployment{
				{UUID: "deploy-1", Status: "in_progress", Logs: test.logs},
				{UUID: "deploy-1", Status: "in_progress", Logs: test.logs},
				{UUID: "deploy-1", Status: "finished", Logs: test.logs},
			}
			app, _, _ := testApp(f)
			builds, warnings := 0, 0
			result, err := app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t)}, func(e Event) error {
				switch e.Type {
				case "build":
					builds++
				case "warning":
					warnings++
				}
				return nil
			})
			if err != nil || result.Status != "finished" {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			// An unreadable document warns exactly once across all polls and never fails the deployment.
			if builds != 0 || warnings != test.warnings {
				t.Fatalf("builds=%d warnings=%d", builds, warnings)
			}
		})
	}
}

type statusError struct{ code int }

func (e statusError) Error() string       { return fmt.Sprintf("http %d", e.code) }
func (e statusError) HTTPStatusCode() int { return e.code }

func TestOpenResolvesApplicationOrDashboardURL(t *testing.T) {
	f := newBackend()
	f.application.FQDN = "https://app.example.com, https://alias.example.com,javascript:alert(1)"
	f.environments[0].Applications[0] = f.application
	app, _, _ := testApp(f)
	result, err := app.Open(context.Background(), OpenOptions{Options: linkedOptions(t)})
	if err != nil || result.Kind != "application" || result.URL != "https://app.example.com" || len(result.Warnings) != 1 || strings.Contains(result.Warnings[0], "javascript") {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	result, err = app.Open(context.Background(), OpenOptions{Options: linkedOptions(t), Dashboard: true})
	if err != nil || result.Kind != "dashboard" || result.URL != "https://coolify.example.com/project/project-1/environment/env-1/application/app-1" {
		t.Fatalf("dashboard result=%+v err=%v", result, err)
	}
	f.application.FQDN = ""
	f.environments[0].Applications[0] = f.application
	if _, err := app.Open(context.Background(), OpenOptions{Options: linkedOptions(t)}); !errors.Is(err, ErrInput) {
		t.Fatalf("no domain should be an input error, got %v", err)
	}
}

func TestUnlinkRemovesOnlyTheReviewedFile(t *testing.T) {
	f := newBackend()
	app, credentials, _ := testApp(f)
	options := linkedOptions(t)
	path := filepath.Join(options.CWD, "coolship.toml")
	if _, err := app.Unlink(context.Background(), UnlinkOptions{Options: options}, nil); !errors.Is(err, ErrInput) {
		t.Fatalf("nil confirm must be an input error, got %v", err)
	}
	declined := func(context.Context, UnlinkPlan) (bool, error) { return false, nil }
	if _, err := app.Unlink(context.Background(), UnlinkOptions{Options: options}, declined); !errors.Is(err, ErrCancelled) {
		t.Fatalf("declined confirm: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("declined unlink removed the file")
	}
	var plan UnlinkPlan
	accepted := func(_ context.Context, p UnlinkPlan) (bool, error) { plan = p; return true, nil }
	result, err := app.Unlink(context.Background(), UnlinkOptions{Options: options}, accepted)
	if err != nil || result.Path != path || plan.Binding.Application != "api" {
		t.Fatalf("result=%+v plan=%+v err=%v", result, plan, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("file still exists after unlink")
	}
	if *credentials != 0 || f.calls["projects"] != 0 {
		t.Fatal("unlink must not touch credentials or the server")
	}
	if _, err := app.Unlink(context.Background(), UnlinkOptions{Options: options, Yes: true}, nil); !errors.Is(err, ErrInput) {
		t.Fatalf("unlinking an unlinked project: %v", err)
	}
}

func TestConfigIsLocalAndReportsCredentialProblemsAsWarnings(t *testing.T) {
	f := newBackend()
	app, credentials, factories := testApp(f)
	options := linkedOptions(t)
	options.Environment = "staging"
	options.Context = "home"
	result, err := app.Config(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if result.Binding.Environment != "staging" || result.Overrides["environment"] != "staging" || result.Overrides["context"] != "home" {
		t.Fatalf("overrides not applied: %+v", result)
	}
	if result.Instance != "home" || result.CredentialSource != "file" || *factories != 0 || *credentials != 0 || f.calls["projects"] != 0 {
		t.Fatalf("config must resolve credentials locally and never build a backend: %+v factories=%d calls=%v", result, *factories, f.calls)
	}
	unbound, err := app.Config(context.Background(), Options{CWD: unlinkedDirectory(t)})
	if err != nil || unbound.BindingStatus != "unlinked" || unbound.CredentialSource != "file" || unbound.Instance != "home" || unbound.Binding.Application != "" {
		t.Fatalf("unbound config: %+v, %v", unbound, err)
	}
	broken := New(Dependencies{
		InspectCredentials: func(auth.Options) auth.Report { return auth.Report{Source: "file", Path: "/nowhere"} },
		NewBackend:         func(auth.Credentials) (Backend, error) { return f, nil },
	})
	result, err = broken.Config(context.Background(), linkedOptions(t))
	if err != nil || len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "Coolify context not found") {
		t.Fatalf("credential failure should be a warning: result=%+v err=%v", result, err)
	}
}

func TestConfigReportsUnselectedAndRejectsInvalidExplicitSelectors(t *testing.T) {
	dir := unlinkedDirectory(t)
	path := filepath.Join(dir, "coolship.toml")
	if err := os.WriteFile(path, []byte("version = 1\n[apps.api]\nproject = 'Personal'\nenvironment = 'production'\napplication = 'backend'\nroot = 'apps/api'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	app, credentials, factories := testApp(newBackend())
	result, err := app.Config(context.Background(), Options{CWD: dir})
	if err != nil || result.BindingStatus != "target unselected" || result.ConfigPath != path || result.Target != "" || *credentials != 0 || *factories != 0 {
		t.Fatalf("unselected config: %+v (%v)", result, err)
	}
	for _, invalid := range []Options{{CWD: dir, Target: "unknown"}, {CWD: dir, Context: "unknown"}, {CWD: dir, ConfigPath: "missing.toml"}} {
		if _, err := app.Config(context.Background(), invalid); !errors.Is(err, ErrInput) {
			t.Errorf("config %+v: %v", invalid, err)
		}
	}
}

// TestConfigAssemblesPreferencesReport verifies that Config folds the
// preferences report it is given into the result itself, so a command has
// nothing left to add: an absent report leaves the field nil, a present file
// carries its keys, and a broken file keeps the path but reports only the
// cause, not the file-path prefix Error already puts in front of it.
func TestConfigAssemblesPreferencesReport(t *testing.T) {
	f := newBackend()
	options := linkedOptions(t)
	// Config reads Dependencies.Preferences, the report the executable
	// already loaded once before the command tree ran; build one App per
	// report the way main wires a fresh App per process.
	appWith := func(report preferences.Report) *App {
		return New(Dependencies{
			ResolveCredentials: func(auth.Options) (auth.Credentials, error) {
				return auth.Credentials{Name: "home", URL: "https://coolify.example.com", Token: "private-token"}, nil
			},
			InspectCredentials: func(auth.Options) auth.Report {
				return auth.Report{Source: "file", Path: "/home/test/.config/coolify/config.json"}
			},
			NewBackend:  func(auth.Credentials) (Backend, error) { return f, nil },
			Preferences: report,
		})
	}

	result, err := appWith(preferences.Report{}).Config(context.Background(), options)
	if err != nil || result.Preferences != nil {
		t.Fatalf("no report: preferences=%+v err=%v", result.Preferences, err)
	}

	off := false
	present := preferences.Report{
		Path: "/home/u/.config/coolship/preferences.toml", Present: true,
		Preferences: preferences.Preferences{Verbosity: "debug", BuildLogs: &off, Color: "auto"},
	}
	result, err = appWith(present).Config(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if result.Preferences == nil || result.Preferences.Path != present.Path || !result.Preferences.Present ||
		result.Preferences.Verbosity != "debug" || result.Preferences.BuildLogs == nil || *result.Preferences.BuildLogs ||
		result.Preferences.Color != "auto" || result.Preferences.Error != "" {
		t.Fatalf("present file: %+v", result.Preferences)
	}

	broken := preferences.Report{
		Path: present.Path, Present: true,
		Err: &preferences.Error{Path: present.Path, Err: errors.New(`unknown key "verbosty"`)},
	}
	result, err = appWith(broken).Config(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if result.Preferences == nil || result.Preferences.Path != present.Path || !result.Preferences.Present ||
		result.Preferences.Error != `unknown key "verbosty"` {
		t.Fatalf("broken file: %+v", result.Preferences)
	}
}

func TestDoctorReportsEveryStep(t *testing.T) {
	statuses := func(result DoctorResult) map[string]string {
		out := map[string]string{}
		for _, check := range result.Checks {
			if _, seen := out[check.Name]; !seen {
				out[check.Name] = check.Status
			}
		}
		return out
	}
	t.Run("healthy", func(t *testing.T) {
		f := newBackend()
		app, _, _ := testApp(f)
		result, err := app.Doctor(context.Background(), linkedOptions(t))
		if err != nil || result.Failed {
			t.Fatalf("result=%+v err=%v", result, err)
		}
		got := statuses(result)
		for _, name := range []string{"Project configuration", "Binding", "Credentials", "Context", "Server", "Application"} {
			if got[name] != "ok" {
				t.Errorf("%s = %q, want ok (all: %v)", name, got[name], got)
			}
		}
		if got["Git repository"] != "ok" {
			t.Errorf("Git repository = %q", got["Git repository"])
		}
	})
	t.Run("server version is named against the verified baseline", func(t *testing.T) {
		f := newBackend()
		app, _, _ := testApp(f)
		// The fake answers a version other than the verified one, so the
		// detail says which baseline the claim rests on.
		result, err := app.Doctor(context.Background(), linkedOptions(t))
		if err != nil {
			t.Fatal(err)
		}
		detail := ""
		for _, check := range result.Checks {
			if check.Name == "Server" {
				detail = check.Detail
			}
		}
		if detail != "Coolify 4.3.18 (verified against "+VerifiedServerVersion+")" {
			t.Fatalf("server detail = %q", detail)
		}
		// The verified version itself carries no aside.
		f.version = VerifiedServerVersion
		result, err = app.Doctor(context.Background(), linkedOptions(t))
		if err != nil {
			t.Fatal(err)
		}
		for _, check := range result.Checks {
			if check.Name == "Server" && check.Detail != "Coolify "+VerifiedServerVersion {
				t.Fatalf("server detail = %q", check.Detail)
			}
		}
	})
	t.Run("unlinked still checks credentials and server", func(t *testing.T) {
		f := newBackend()
		app, _, _ := testApp(f)
		result, err := app.Doctor(context.Background(), Options{CWD: unlinkedDirectory(t)})
		if err != nil || !result.Failed {
			t.Fatalf("result=%+v err=%v", result, err)
		}
		got := statuses(result)
		if got["Project configuration"] != "failed" || got["Server"] != "ok" || got["Application"] != "skipped" {
			t.Fatalf("unexpected statuses %v", got)
		}
	})
	t.Run("rejected token stops at the server", func(t *testing.T) {
		f := newBackend()
		f.versionError = statusError{code: 401}
		app, _, _ := testApp(f)
		result, _ := app.Doctor(context.Background(), linkedOptions(t))
		got := statuses(result)
		if got["Server"] != "failed" || got["Application"] != "" || !result.Failed {
			t.Fatalf("unexpected statuses %v", got)
		}
		for _, check := range result.Checks {
			if check.Name == "Server" && !strings.Contains(check.Detail, "401") {
				t.Fatalf("server detail should classify the status: %q", check.Detail)
			}
		}
	})
	t.Run("missing credentials file", func(t *testing.T) {
		f := newBackend()
		app := New(Dependencies{
			ResolveCredentials: func(auth.Options) (auth.Credentials, error) {
				return auth.Credentials{}, errors.New("read Coolify CLI configuration: no such file")
			},
			InspectCredentials: func(auth.Options) auth.Report {
				return auth.Report{Source: "file", Path: "/nowhere/config.json", Err: os.ErrNotExist}
			},
			NewBackend: func(auth.Credentials) (Backend, error) { return f, nil },
		})
		result, _ := app.Doctor(context.Background(), linkedOptions(t))
		got := statuses(result)
		if got["Credentials"] != "failed" || got["Context"] != "failed" || got["Server"] != "" {
			t.Fatalf("unexpected statuses %v", got)
		}
		for _, check := range result.Checks {
			if check.Name == "Credentials" && check.Detail != "No Coolify credentials at /nowhere/config.json; run coolship login, or set COOLSHIP_URL and COOLSHIP_TOKEN" {
				t.Fatalf("credentials detail: %q", check.Detail)
			}
		}
	})
	t.Run("rejected token explains itself in the server check", func(t *testing.T) {
		f := newBackend()
		f.versionError = statusError{code: 403}
		app, _, _ := testApp(f)
		result, _ := app.Doctor(context.Background(), linkedOptions(t))
		for _, check := range result.Checks {
			if check.Name == "Server" && (!strings.HasPrefix(check.Detail, "HTTP 403 Forbidden. ") || !strings.Contains(check.Detail, "lacks a required ability")) {
				t.Fatalf("server detail: %q", check.Detail)
			}
		}
	})
}

func str(value string) *string { return &value }

func variable(key, value string, preview bool) models.EnvironmentVariable {
	return models.EnvironmentVariable{UUID: "env-" + key + "-" + scopeName(preview), Key: key, Value: str(value), RealValue: str(value), IsPreview: preview, IsBuildTime: true, IsRuntime: true}
}

func TestEnvDiffClassifiesByScopeAndNeverComparesWithheldValues(t *testing.T) {
	f := newBackend()
	withheld := variable("SECRET", "", false)
	withheld.Value, withheld.RealValue, withheld.IsShownOnce = nil, nil, true
	f.variables = []models.EnvironmentVariable{
		variable("SAME", "1", false), variable("CHANGED", "remote", false), variable("REMOTE_ONLY", "r", false), withheld,
		variable("SAME", "preview-1", true), variable("CHANGED", "preview", true),
	}
	app, _, _ := testApp(f)
	options := linkedOptions(t)
	if err := os.WriteFile(filepath.Join(options.CWD, ".env"), []byte("# local\nSAME=1\nCHANGED=local\nLOCAL_ONLY=l\nSECRET=mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := app.EnvDiff(context.Background(), EnvOptions{Options: options})
	if err != nil {
		t.Fatal(err)
	}
	if result.Scope != "regular" || result.Unchanged != 1 ||
		!reflect.DeepEqual(result.Added, []EnvChange{{Key: "LOCAL_ONLY", Local: "l"}}) ||
		!reflect.DeepEqual(result.Changed, []EnvChange{{Key: "CHANGED", Local: "local", Remote: "remote"}}) ||
		!reflect.DeepEqual(result.Removed, []EnvChange{{Key: "REMOTE_ONLY", Remote: "r"}}) ||
		!reflect.DeepEqual(result.Withheld, []string{"SECRET"}) {
		t.Fatalf("unexpected diff %+v", result)
	}
	preview, err := app.EnvDiff(context.Background(), EnvOptions{Options: options, Preview: true})
	if err != nil || preview.Scope != "preview" || len(preview.Changed) != 2 || len(preview.Removed) != 0 || len(preview.Withheld) != 0 {
		t.Fatalf("preview diff %+v err=%v", preview, err)
	}
}

func TestEnvPullKeepsLocalKeysAndNeverInventsWithheldValues(t *testing.T) {
	f := newBackend()
	withheld := variable("SECRET", "", false)
	withheld.Value, withheld.RealValue, withheld.IsShownOnce = nil, nil, true
	shared := variable("SHARED", "{{team.TOKEN}}", false)
	shared.RealValue, shared.IsShared = str("resolved-secret"), true
	f.variables = []models.EnvironmentVariable{variable("A", "remote a", false), withheld, shared, variable("A", "preview a", true)}
	app, _, _ := testApp(f)
	options := linkedOptions(t)
	path := filepath.Join(options.CWD, ".env")
	if err := os.WriteFile(path, []byte("# keep this comment\nLOCAL=l\nA=old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := app.EnvPull(context.Background(), EnvOptions{Options: options})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	want := "# keep this comment\nLOCAL=l\nA=\"remote a\"\n# SECRET is withheld by Coolify (shown once); set it here yourself\nSHARED={{team.TOKEN}}\n"
	if string(data) != want {
		t.Fatalf("file:\n%s\nwant:\n%s", data, want)
	}
	if !reflect.DeepEqual(result.Written, []string{"A", "SHARED"}) || !reflect.DeepEqual(result.Kept, []string{"LOCAL"}) || !reflect.DeepEqual(result.Withheld, []string{"SECRET"}) {
		t.Fatalf("result %+v", result)
	}
	if strings.Contains(string(data), "resolved-secret") {
		t.Fatal("pull wrote a resolved shared value instead of the reference")
	}
	// Pulling again leaves the note about the withheld key in place, once.
	if _, err := app.EnvPull(context.Background(), EnvOptions{Options: options}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != want {
		t.Fatalf("second pull changed the file:\n%s\nwant:\n%s", data, want)
	}
	// A withheld key the developer already has locally is left alone.
	if err := os.WriteFile(path, []byte("SECRET=mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := app.EnvPull(context.Background(), EnvOptions{Options: options}); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(path)
	if !strings.HasPrefix(string(data), "SECRET=mine\n") || strings.Contains(string(data), "SECRET is withheld") {
		t.Fatalf("existing local secret disturbed: %s", data)
	}
}

func TestEnvPushPlansConfirmsAndAppliesWithinScope(t *testing.T) {
	f := newBackend()
	withheld := variable("SECRET", "", false)
	withheld.Value, withheld.RealValue, withheld.IsShownOnce = nil, nil, true
	f.variables = []models.EnvironmentVariable{variable("SAME", "1", false), variable("CHANGED", "remote", false), variable("REMOTE_ONLY", "r", false), withheld}
	app, _, _ := testApp(f)
	options := linkedOptions(t)
	path := filepath.Join(options.CWD, ".env")
	if _, err := app.EnvPush(context.Background(), EnvPushOptions{EnvOptions: EnvOptions{Options: options}, Yes: true}, nil); !errors.Is(err, ErrInput) {
		t.Fatalf("missing file should be an input error: %v", err)
	}
	if err := os.WriteFile(path, []byte("SAME=1\nCHANGED=local\nNEW=n\nSECRET=mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	push := EnvPushOptions{EnvOptions: EnvOptions{Options: options}}
	if _, err := app.EnvPush(context.Background(), push, nil); !errors.Is(err, ErrInput) || f.calls["upsert"] != 0 {
		t.Fatalf("noninteractive push without --yes: err=%v upserts=%d", err, f.calls["upsert"])
	}
	declined := func(context.Context, EnvPushPlan) (bool, error) { return false, nil }
	if _, err := app.EnvPush(context.Background(), push, declined); !errors.Is(err, ErrCancelled) || f.calls["upsert"] != 0 {
		t.Fatalf("declined push: err=%v upserts=%d", err, f.calls["upsert"])
	}
	var plan EnvPushPlan
	accepted := func(_ context.Context, p EnvPushPlan) (bool, error) { plan = p; return true, nil }
	result, err := app.EnvPush(context.Background(), push, accepted)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plan.Create, []EnvChange{{Key: "NEW", Local: "n"}}) || !reflect.DeepEqual(plan.Update, []EnvChange{{Key: "CHANGED", Local: "local", Remote: "remote"}}) ||
		len(plan.Delete) != 0 || !reflect.DeepEqual(plan.Skipped, []string{"SECRET"}) || !reflect.DeepEqual(plan.Untouched, []string{"REMOTE_ONLY"}) {
		t.Fatalf("plan %+v", plan)
	}
	if encoded, err := json.Marshal(plan); err != nil || strings.Contains(string(encoded), "REMOTE_ONLY") || !strings.Contains(string(encoded), `"skipped":["SECRET"]`) {
		t.Fatalf("plan JSON changed shape: %s (%v)", encoded, err)
	}
	no := false
	if len(f.upserts) != 1 || !reflect.DeepEqual(f.upserts[0], []models.EnvironmentVariableInput{
		{Key: "NEW", Value: "n"},
		{Key: "CHANGED", Value: "local", IsLiteral: &no, IsMultiline: &no, IsShownOnce: &no},
	}) || len(f.deleted) != 0 {
		t.Fatalf("upserts=%+v deleted=%v", f.upserts, f.deleted)
	}
	if len(result.Warnings) < 2 || !strings.Contains(strings.Join(result.Warnings, " "), "--prune") || !strings.Contains(strings.Join(result.Warnings, " "), "--force") {
		t.Fatalf("warnings %v", result.Warnings)
	}
	// --prune deletes by identity; --force overwrites the withheld key; preview scope is carried on every item.
	f.upserts, f.deleted = nil, nil
	push.Prune, push.Force, push.Yes, push.Preview = true, true, true, true
	f.variables = append(f.variables, variable("PREVIEW_ONLY", "p", true))
	if _, err := app.EnvPush(context.Background(), push, nil); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.deleted, []string{"env-PREVIEW_ONLY-preview"}) {
		t.Fatalf("deleted %v", f.deleted)
	}
	for _, item := range f.upserts[0] {
		if !item.IsPreview {
			t.Fatalf("preview scope not carried: %+v", item)
		}
	}
	// Updating a withheld (shown-once) key with --force restates is_shown_once,
	// and a literal flag survives; the server resets both when absent.
	f.upserts = nil
	literal := variable("LITERAL", "$old", false)
	literal.IsLiteral = true
	f.variables = []models.EnvironmentVariable{literal, withheld}
	if err := os.WriteFile(path, []byte("LITERAL=$new\nSECRET=rotated\nMULTI=\"a\nb\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := app.EnvPush(context.Background(), EnvPushOptions{EnvOptions: EnvOptions{Options: options}, Yes: true, Force: true}, nil); err != nil {
		t.Fatal(err)
	}
	flags := map[string][3]bool{}
	for _, item := range f.upserts[0] {
		deref := func(b *bool) bool { return b != nil && *b }
		flags[item.Key] = [3]bool{deref(item.IsLiteral), deref(item.IsMultiline), deref(item.IsShownOnce)}
	}
	if flags["LITERAL"] != [3]bool{true, false, false} || flags["SECRET"] != [3]bool{false, false, true} || flags["MULTI"] != [3]bool{false, true, false} {
		t.Fatalf("flags not preserved: %v", flags)
	}
	// Nothing to do is not an error and makes no write.
	f.upserts = nil
	f.variables = []models.EnvironmentVariable{variable("ONLY", "1", false)}
	if err := os.WriteFile(path, []byte("ONLY=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err = app.EnvPush(context.Background(), EnvPushOptions{EnvOptions: EnvOptions{Options: options}, Yes: true}, nil)
	if err != nil || !result.Plan.Empty() || len(f.upserts) != 0 {
		t.Fatalf("empty plan: result=%+v err=%v upserts=%v", result, err, f.upserts)
	}
}

func TestPreviewDeploymentCarriesPullRequestAndSurfacesRefusal(t *testing.T) {
	f := newBackend()
	app, _, _ := testApp(f)
	result, err := app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t), PullRequest: 42, Force: true}, nil)
	if err != nil || result.PullRequest != 42 || f.lastDeploy != (models.DeployRequest{ApplicationUUID: "app-1", Force: true, PullRequest: 42}) {
		t.Fatalf("result=%+v request=%+v err=%v", result, f.lastDeploy, err)
	}
	// Coolify 4.3.18 answers an unknown pull request with HTTP 200 and a receipt
	// that has a message but no deployment UUID.
	f.receipts = []models.DeploymentReceipt{{ResourceUUID: "app-1", Message: "Pull request 42 not found for this resource."}}
	_, err = app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t), PullRequest: 42}, nil)
	if err == nil || !strings.Contains(err.Error(), "Pull request 42 not found") || !strings.Contains(err.Error(), "enable preview deployments") {
		t.Fatalf("refusal not surfaced: %v", err)
	}
	if _, err := app.Deploy(context.Background(), DeployOptions{Options: linkedOptions(t), PullRequest: -1}, nil); !errors.Is(err, ErrInput) {
		t.Fatalf("negative pull request: %v", err)
	}
}

func TestLinkWritesNamedTargetsWithDirectoryRoots(t *testing.T) {
	f := newBackend()
	backend := models.Application{UUID: "app-2", Name: "backend", Status: "running:healthy"}
	f.environments[0].Applications = append(f.environments[0].Applications, backend)
	f.more = map[string]models.Application{"app-2": backend}
	app, _, _ := testApp(f)
	root := unlinkedDirectory(t)
	for _, dir := range []string{"apps/web", "apps/api"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Linking a target from its directory records that directory as the root.
	first := LinkOptions{Options: Options{CWD: filepath.Join(root, "apps/web"), Target: "web"}, Project: "Personal", Application: "api"}
	result, err := app.Link(context.Background(), first, nil, nil)
	if err != nil || result.Target.Target != "web" || result.Path != filepath.Join(root, "coolship.toml") {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	// A second target is added without review, and the first survives.
	second := LinkOptions{Options: Options{CWD: filepath.Join(root, "apps/api"), Target: "api"}, Project: "Personal", ApplicationUUID: "app-2"}
	if _, err := app.Link(context.Background(), second, nil, nil); err != nil {
		t.Fatalf("second target: %v", err)
	}
	data, _ := os.ReadFile(result.Path)
	parsed, err := config.Parse(data)
	if err != nil || len(parsed.Apps) != 2 || parsed.Apps["web"].Root != "apps/web" || parsed.Apps["api"].Root != "apps/api" || parsed.Project.IsSet() {
		t.Fatalf("configuration %s: %v", data, err)
	}
	// Selection follows the working directory, and TargetInfo names the target.
	status, err := app.Status(context.Background(), Options{CWD: filepath.Join(root, "apps/api")})
	if err != nil || status.Target.Target != "api" || status.Target.ApplicationUUID != "app-2" {
		t.Fatalf("status from apps/api: %+v err=%v", status, err)
	}
	if _, err := app.Status(context.Background(), Options{CWD: root}); !errors.Is(err, ErrInput) {
		t.Fatalf("repository root without a target must ask: %v", err)
	}
	// Converting to the single form requires review, and the plan says so.
	var plan LinkPlan
	convert := LinkOptions{Options: Options{CWD: root}, Project: "Personal", ApplicationUUID: "app-2"}
	_, err = app.Link(context.Background(), convert, nil, func(_ context.Context, p LinkPlan) (bool, error) { plan = p; return false, nil })
	if !errors.Is(err, ErrCancelled) || !plan.Replacing || !plan.Converting {
		t.Fatalf("conversion plan=%+v err=%v", plan, err)
	}
}

func TestDevInjectsResolvedRuntimeVariablesAndPropagatesStatus(t *testing.T) {
	f := newBackend()
	shared := variable("SHARED", "{{team.TOKEN}}", false)
	shared.RealValue, shared.IsShared = str("resolved"), true
	buildOnly := variable("BUILD_ONLY", "b", false)
	buildOnly.IsRuntime = false
	withheld := variable("SECRET", "", false)
	withheld.Value, withheld.RealValue, withheld.IsShownOnce = nil, nil, true
	f.variables = []models.EnvironmentVariable{variable("PLAIN", "p", false), shared, buildOnly, withheld, variable("PLAIN", "preview-p", true)}
	app, _, _ := testApp(f)
	options := linkedOptions(t)
	var messages []string
	emit := func(e Event) error { messages = append(messages, e.Type+": "+e.Message); return nil }
	if err := app.Dev(context.Background(), DevOptions{Options: options, Command: []string{"printenv"}}, emit); err != nil {
		t.Fatal(err)
	}
	spec := f.processes[0]
	if !reflect.DeepEqual(spec.Args, []string{"printenv"}) || spec.Shell != "" || spec.Dir != options.CWD ||
		!reflect.DeepEqual(spec.Env, []string{"PLAIN=p", "SHARED=resolved"}) {
		t.Fatalf("spec %+v", spec)
	}
	if len(messages) != 2 || !strings.Contains(messages[0], "SECRET") || !strings.Contains(messages[1], "2 regular variable(s)") {
		t.Fatalf("messages %v", messages)
	}
	// Preview scope, configured shell command, and exit status.
	data, _ := config.Marshal(config.Config{Version: 1, Project: config.Binding{Context: "home", Project: "Personal", Environment: "production", Application: "api", Dev: "npm run dev"}})
	if err := os.WriteFile(filepath.Join(options.CWD, "coolship.toml"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	f.exitCode = 5
	err := app.Dev(context.Background(), DevOptions{Options: options, Preview: true}, nil)
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != 5 {
		t.Fatalf("exit status: %v", err)
	}
	spec = f.processes[1]
	if spec.Shell != "npm run dev" || len(spec.Args) != 0 || !reflect.DeepEqual(spec.Env, []string{"PLAIN=preview-p"}) {
		t.Fatalf("configured spec %+v", spec)
	}
	// No command anywhere is an input error before any process runs.
	data, _ = config.Marshal(config.Config{Version: 1, Project: config.Binding{Context: "home", Project: "Personal", Environment: "production", Application: "api"}})
	if err := os.WriteFile(filepath.Join(options.CWD, "coolship.toml"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := app.Dev(context.Background(), DevOptions{Options: options}, nil); !errors.Is(err, ErrInput) || len(f.processes) != 2 {
		t.Fatalf("no command: err=%v processes=%d", err, len(f.processes))
	}
}

func TestDomainShowsGeneratedAndSetsWithConfirmation(t *testing.T) {
	f := newBackend()
	f.application.FQDN = "https://app-1.coolify.example.com"
	app, _, _ := testApp(f)
	options := linkedOptions(t)
	result, err := app.Domain(context.Background(), options)
	if err != nil || !result.Generated || !reflect.DeepEqual(result.Domains, []string{"https://app-1.coolify.example.com"}) {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	set := DomainSetOptions{Options: options, Domains: []string{"App.Example.com", "https://www.example.com/"}}
	if _, err := app.DomainSet(context.Background(), set, nil); !errors.Is(err, ErrInput) || f.calls["domains"] != 0 {
		t.Fatalf("noninteractive without --yes: err=%v calls=%d", err, f.calls["domains"])
	}
	declined := func(context.Context, DomainPlan) (bool, error) { return false, nil }
	if _, err := app.DomainSet(context.Background(), set, declined); !errors.Is(err, ErrCancelled) || f.calls["domains"] != 0 {
		t.Fatalf("declined: err=%v", err)
	}
	var plan DomainPlan
	accepted := func(_ context.Context, p DomainPlan) (bool, error) { plan = p; return true, nil }
	changed, err := app.DomainSet(context.Background(), set, accepted)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"https://app.example.com", "https://www.example.com"}
	if !reflect.DeepEqual(plan.Current, []string{"https://app-1.coolify.example.com"}) || !reflect.DeepEqual(plan.Domains, want) ||
		!reflect.DeepEqual(f.domainUpdate.Domains, want) || f.domainUpdate.Force || len(changed.Warnings) == 0 {
		t.Fatalf("plan=%+v update=%+v warnings=%v", plan, f.domainUpdate, changed.Warnings)
	}
	after, _ := app.Domain(context.Background(), options)
	if after.Generated || !reflect.DeepEqual(after.Domains, want) {
		t.Fatalf("after=%+v", after)
	}
	// Same domains again is a no-op, not a request.
	if _, err := app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: want, Yes: true}, nil); err != nil || f.calls["domains"] != 1 {
		t.Fatalf("no-op: err=%v calls=%d", err, f.calls["domains"])
	}
	for _, bad := range [][]string{{}, {"ftp://x.example.com"}, {"https://"}, {"https://a.example.com?x=1"}, {"javascript:alert(1)"}} {
		if _, err := app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: bad, Yes: true}, nil); !errors.Is(err, ErrInput) {
			t.Errorf("%v accepted: %v", bad, err)
		}
	}
	if _, err := app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: want, Redirect: "sideways", Yes: true}, nil); !errors.Is(err, ErrInput) {
		t.Fatal("bad redirect accepted")
	}
	// Force and redirect are passed through.
	if _, err := app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: []string{"other.example.com"}, Redirect: "non-www", Force: true, Yes: true}, nil); err != nil || !f.domainUpdate.Force || f.domainUpdate.Redirect != "non-www" {
		t.Fatalf("update=%+v err=%v", f.domainUpdate, err)
	}
	// A URL with a port is sent as typed, and the read back accepts the
	// domain kept without it, since the server keeps the port apart. Sent
	// again it is not a no-op: the port kept is not read.
	sent := f.calls["domains"]
	changed, err = app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: []string{"https://app.example.com:3000/"}, Yes: true}, nil)
	if err != nil || !reflect.DeepEqual(f.domainUpdate.Domains, []string{"https://app.example.com:3000"}) || f.application.FQDN != "https://app.example.com" ||
		!reflect.DeepEqual(changed.Plan.Domains, []string{"https://app.example.com:3000"}) || len(changed.Warnings) != 1 || !strings.Contains(changed.Warnings[0], "next deployment") {
		t.Fatalf("port: update=%+v fqdn=%q result=%+v err=%v", f.domainUpdate, f.application.FQDN, changed, err)
	}
	if _, err := app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: []string{"app.example.com:3000"}, Yes: true}, nil); err != nil || f.calls["domains"] != sent+2 {
		t.Fatalf("port again: err=%v calls=%d", err, f.calls["domains"]-sent)
	}
	// A host no proxy could route is refused before any request rather than
	// sent for the server to refuse: symbols, a port out of range, a
	// non-ASCII host, and a wildcard, which Coolify refuses for an
	// application (its only wildcard is the server setting that generates
	// <uuid>.<wildcard>). An IP address and an underscore in a label pass.
	sent = f.calls["domains"]
	for _, bad := range [][]string{{"="}, {"https://a.example.com=b"}, {"https://a.example.com:70000"}, {"https://a.example.com:0"}, {"https://bücher.example"}, {"https://a.example.com:8080:1"}, {"https://*.example.com"}} {
		if _, err := app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: bad, Yes: true}, nil); !errors.Is(err, ErrInput) || f.calls["domains"] != sent {
			t.Errorf("%v accepted: %v", bad, err)
		}
	}
	for _, good := range []string{"https://[::1]:8080", "http://10.0.0.1", "my_app.example.com."} {
		if _, err := app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: []string{good}, Yes: true}, nil); err != nil {
			t.Errorf("%q refused: %v", good, err)
		}
	}
}

func TestComposeDomainsAreListedAndSetPerService(t *testing.T) {
	bot := models.ComposeDomain{Name: "bot", Domain: "https://bot.example.com", Redirect: "non-www"}
	api := models.ComposeDomain{Name: "api", Domain: "https://api.example.com, ftp://files.example.com,https://www.api.example.com"}
	f := composeBackend(bot, api)
	app, _, _ := testApp(f)
	options := linkedOptions(t)

	// domain lists every web URL in service order and names the services.
	result, err := app.Domain(context.Background(), options)
	wantServices := []ServiceDomain{{Service: "bot", URL: "https://bot.example.com", Redirect: "non-www"}, {Service: "api", URL: "https://api.example.com"}, {Service: "api", URL: "https://www.api.example.com"}}
	wantURLs := []string{"https://bot.example.com", "https://api.example.com", "https://www.api.example.com"}
	if err != nil || result.Generated || !reflect.DeepEqual(result.Domains, wantURLs) || !reflect.DeepEqual(result.Services, wantServices) {
		t.Fatalf("domain: result=%+v err=%v", result, err)
	}
	// status, open, and a finished deployment use the first web URL.
	status, err := app.Status(context.Background(), options)
	if err != nil || status.URL != "https://bot.example.com" {
		t.Fatalf("status: url=%q err=%v", status.URL, err)
	}
	opened, err := app.Open(context.Background(), OpenOptions{Options: options})
	if err != nil || opened.Kind != "application" || opened.URL != "https://bot.example.com" || len(opened.Warnings) != 1 {
		t.Fatalf("open: result=%+v err=%v", opened, err)
	}
	deployed, err := app.Deploy(context.Background(), DeployOptions{Options: options}, nil)
	if err != nil || deployed.URL != "https://bot.example.com" || deployed.URLKind != "application" {
		t.Fatalf("deploy: result=%+v err=%v", deployed, err)
	}
	state, err := app.ProjectState(context.Background(), options)
	if err != nil || !state.Compose || !reflect.DeepEqual(state.Domains, wantURLs) {
		t.Fatalf("state: %+v err=%v", state, err)
	}

	// A bare URL is refused with the syntax and the services, once the
	// application is read and before any update is sent.
	_, err = app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: []string{"bot.example.com"}, Yes: true}, nil)
	if !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "SERVICE=URL") || !strings.Contains(err.Error(), "bot, api") || f.calls["domains"] != 0 {
		t.Fatalf("bare URL: err=%v calls=%d", err, f.calls["domains"])
	}
	// Mixed forms and a bad URL in a pair are refused before the application is read.
	for _, bad := range [][]string{{"bot=bot.example.com", "api.example.com"}, {"bot=ftp://x.example.com"}, {"bot="}, {}} {
		if _, err := app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: bad, Yes: true}, nil); !errors.Is(err, ErrInput) {
			t.Errorf("%v accepted: %v", bad, err)
		}
	}
	// The same map again is a no-op.
	same := []string{"bot=https://bot.example.com", "api=https://api.example.com", "api=https://www.api.example.com"}
	changed, err := app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: same, Yes: true}, nil)
	if err != nil || f.calls["domains"] != 0 || len(changed.Warnings) != 1 {
		t.Fatalf("no-op: err=%v calls=%d warnings=%v", err, f.calls["domains"], changed.Warnings)
	}
	// A replacement is confirmed with the services on both sides, sent as
	// the per-service map, and read back.
	var plan DomainPlan
	accepted := func(_ context.Context, p DomainPlan) (bool, error) { plan = p; return true, nil }
	changed, err = app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: []string{"Bot=New.Example.com", "bot=https://www.new.example.com/"}, Redirect: "www"}, accepted)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plan.CurrentServices, wantServices) || !reflect.DeepEqual(plan.Current, wantURLs) ||
		!reflect.DeepEqual(plan.Services, []ServiceDomain{{Service: "Bot", URL: "https://new.example.com", Redirect: "www"}, {Service: "bot", URL: "https://www.new.example.com", Redirect: "www"}}) ||
		!reflect.DeepEqual(plan.Domains, []string{"https://new.example.com", "https://www.new.example.com"}) {
		t.Fatalf("plan = %+v", plan)
	}
	if want := []models.ComposeDomain{{Name: "Bot", Domain: "https://new.example.com", Redirect: "www"}, {Name: "bot", Domain: "https://www.new.example.com", Redirect: "www"}}; !reflect.DeepEqual(f.domainUpdate.Services, want) || f.domainUpdate.Domains != nil || f.domainUpdate.Redirect != "" {
		t.Fatalf("update = %+v", f.domainUpdate)
	}
	if len(changed.Warnings) != 1 || !strings.Contains(changed.Warnings[0], "next deployment") {
		t.Fatalf("warnings = %v", changed.Warnings)
	}
	after, _ := app.Domain(context.Background(), options)
	if !reflect.DeepEqual(after.Domains, []string{"https://new.example.com", "https://www.new.example.com"}) || after.Services[1].Service != "bot" {
		t.Fatalf("after = %+v", after)
	}
	// The same map with the same redirect again is a no-op too, since a
	// Compose application reports its redirects.
	sent := f.calls["domains"]
	changed, err = app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: []string{"Bot=new.example.com", "bot=www.new.example.com"}, Redirect: "www", Yes: true}, nil)
	if err != nil || f.calls["domains"] != sent || len(changed.Warnings) != 1 || !strings.Contains(changed.Warnings[0], "nothing changed") {
		t.Fatalf("redirect no-op: err=%v calls=%d warnings=%v", err, f.calls["domains"]-sent, changed.Warnings)
	}
	// A service named twice gets both URLs in one entry. Without --redirect,
	// a service keeps the redirect it has, sent again since the server
	// stores the map as sent; a service without one is sent none.
	_, err = app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: []string{"bot=a.example.com", "bot=b.example.com", "bot=a.example.com", "api=api.example.com"}}, accepted)
	if want := []models.ComposeDomain{{Name: "bot", Domain: "https://a.example.com,https://b.example.com", Redirect: "www"}, {Name: "api", Domain: "https://api.example.com"}}; err != nil || !reflect.DeepEqual(f.domainUpdate.Services, want) {
		t.Fatalf("twice: update=%+v err=%v", f.domainUpdate, err)
	}
	if want := []ServiceDomain{{Service: "bot", URL: "https://a.example.com", Redirect: "www"}, {Service: "bot", URL: "https://b.example.com", Redirect: "www"}, {Service: "api", URL: "https://api.example.com"}}; !reflect.DeepEqual(plan.Services, want) {
		t.Fatalf("plan = %+v", plan.Services)
	}
	// A service the server does not know is dropped by it, which the read back reports.
	_, err = app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: []string{"unknown=x.example.com"}, Yes: true}, nil)
	if err == nil || !strings.Contains(err.Error(), "server kept no domain instead of unknown=https://x.example.com") || !strings.Contains(err.Error(), "compose file") {
		t.Fatalf("unknown service: %v", err)
	}
	// A server that keeps the domains but not the redirect is reported too,
	// with both sides, since the read back compares the redirects.
	f.dropRedirects = true
	_, err = app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: []string{"bot=a.example.com"}, Redirect: "non-www", Yes: true}, nil)
	if err == nil || !strings.Contains(err.Error(), "server kept bot=https://a.example.com instead of bot=https://a.example.com (redirect non-www)") {
		t.Fatalf("dropped redirect: %v", err)
	}
	f.dropRedirects = false
	// A service URL with a port is sent as typed and read back as the
	// domain kept without it: the server keeps the port apart, as the
	// container port the domain routes to. Sent again it is not a no-op,
	// since the port kept is not read.
	sent = f.calls["domains"]
	changed, err = app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: []string{"bot=https://bot.example.com:3000", "api=api.example.com"}, Yes: true}, nil)
	if err != nil || f.calls["domains"] != sent+1 || f.application.ComposeDomains[0].Domain != "https://bot.example.com" ||
		!reflect.DeepEqual(changed.Plan.Services, []ServiceDomain{{Service: "bot", URL: "https://bot.example.com:3000"}, {Service: "api", URL: "https://api.example.com"}}) ||
		len(changed.Warnings) != 1 || !strings.Contains(changed.Warnings[0], "next deployment") {
		t.Fatalf("port: err=%v calls=%d stored=%+v result=%+v", err, f.calls["domains"]-sent, f.application.ComposeDomains, changed)
	}
	if _, err := app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: []string{"bot=https://bot.example.com:3000", "api=api.example.com"}, Yes: true}, nil); err != nil || f.calls["domains"] != sent+2 {
		t.Fatalf("port again: err=%v calls=%d", err, f.calls["domains"]-sent)
	}
	// A stray = in a pair is refused as input, not sent as part of a URL.
	if _, err := app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: []string{"bot=a.example.com=b"}, Yes: true}, nil); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "service bot") || f.calls["domains"] != sent+2 {
		t.Fatalf("stray =: err=%v calls=%d", err, f.calls["domains"]-sent)
	}
	// Pairs on an application that is not Compose are refused.
	plain := newBackend()
	app, _, _ = testApp(plain)
	if _, err := app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: []string{"web=app.example.com"}, Yes: true}, nil); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "Compose") || plain.calls["domains"] != 0 {
		t.Fatalf("pairs on a plain application: %v", err)
	}
	// A URL with a query is a bad domain, not a pair.
	if _, err := app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: []string{"https://app.example.com/?a=b"}, Yes: true}, nil); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "plain http or https URL") {
		t.Fatalf("query: %v", err)
	}

	// A Compose application with no domain yet says so in every place.
	f = composeBackend()
	app, _, _ = testApp(f)
	result, err = app.Domain(context.Background(), options)
	if err != nil || result.Domains != nil || result.Services != nil {
		t.Fatalf("none: result=%+v err=%v", result, err)
	}
	status, err = app.Status(context.Background(), options)
	if err != nil || status.URL != "" {
		t.Fatalf("none status: url=%q err=%v", status.URL, err)
	}
	if _, err := app.Open(context.Background(), OpenOptions{Options: options}); !errors.Is(err, ErrInput) {
		t.Fatalf("none open: %v", err)
	}
	_, err = app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: []string{"bot.example.com"}, Yes: true}, nil)
	if !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "web=https://app.example.com") {
		t.Fatalf("none bare URL: %v", err)
	}
	if _, err := app.DomainSet(context.Background(), DomainSetOptions{Options: options, Domains: []string{"bot=bot.example.com"}, Yes: true}, nil); err != nil || len(f.application.ComposeDomains) != 1 {
		t.Fatalf("none set: err=%v domains=%+v", err, f.application.ComposeDomains)
	}
}

func TestLoginVerifiesBeforeSavingAndLogoutWarnsAboutDefault(t *testing.T) {
	f := newBackend()
	var saved []auth.Stored
	var savedDefault bool
	path := "/tmp/test-config.json"
	instances := []auth.Instance{}
	app := New(Dependencies{
		NewBackend: func(credentials auth.Credentials) (Backend, error) {
			if credentials.Token != "secret-token" || credentials.URL != "https://coolify.example.com" {
				return nil, errors.New("backend built with unexpected credentials")
			}
			return f, nil
		},
		CheckHealth: func(_ context.Context, url string) error {
			if url != "https://coolify.example.com" {
				return errors.New("health checked with an unnormalized URL")
			}
			return nil
		},
		FindLogin: func(string, string, string) (auth.Match, error) { return auth.Match{}, nil },
		InspectCredentials: func(auth.Options) auth.Report {
			report := auth.Report{Source: "file", Path: path, Exists: true, Instances: instances}
			for _, instance := range instances {
				if instance.Default {
					report.Default = instance.Name
				}
			}
			return report
		},
		SaveCredentials: func(p string, instance auth.Stored, makeDefault bool) (string, error) {
			saved = append(saved, instance)
			savedDefault = makeDefault
			entry := auth.Instance{Name: instance.Name, URL: instance.URL, Default: len(instances) == 0 || makeDefault}
			replaced := false
			for i := range instances {
				if instances[i].Name == instance.Name {
					instances[i] = entry
					replaced = true
				}
			}
			if !replaced {
				instances = append(instances, entry)
			}
			return path, nil
		},
		RemoveCredentials: func(p, name string) (string, bool, error) {
			for i, instance := range instances {
				if instance.Name == name {
					instances = append(instances[:i], instances[i+1:]...)
					return path, instance.Default, nil
				}
			}
			return path, false, auth.ErrContextNotFound
		},
	})
	for _, bad := range []LoginOptions{{URL: "ftp://x", Name: "a", Token: "t"}, {URL: "https://coolify.example.com", Name: "bad name", Token: "t"}, {URL: "https://coolify.example.com", Name: "a", Token: " "}} {
		if _, err := app.Login(context.Background(), bad); !errors.Is(err, ErrInput) || len(saved) != 0 {
			t.Fatalf("%+v: err=%v saved=%d", bad, err, len(saved))
		}
	}
	// A rejected token is never written.
	f.teamError = statusError{code: 401}
	if _, err := app.Login(context.Background(), LoginOptions{URL: "https://Coolify.Example.com/", Name: "home", Token: "secret-token"}); err == nil || len(saved) != 0 || !strings.Contains(err.Error(), "401") {
		t.Fatalf("rejected token: err=%v saved=%d", err, len(saved))
	}
	// A known server failure keeps its typed cause for the error catalog, and
	// its text is not followed by a hint the catalog will print anyway.
	f.teamError = &coolify.HTTPError{StatusCode: 403, Method: "GET", Endpoint: "/team", Message: "API is disabled.", Denial: coolify.DenialAPIDisabled}
	_, err := app.Login(context.Background(), LoginOptions{URL: "https://coolify.example.com", Name: "home", Token: "secret-token"})
	var httpErr *coolify.HTTPError
	if found, ok := problem.Classify(err); !errors.As(err, &httpErr) || !ok || found.Code != problem.CodeAPIDisabled ||
		strings.Contains(err.Error(), found.Hint) || !strings.HasPrefix(err.Error(), "token was not accepted by https://coolify.example.com: ") || len(saved) != 0 {
		t.Fatalf("login server failure: err=%v problem=%+v saved=%d", err, found, len(saved))
	}
	f.teamError = nil
	result, err := app.Login(context.Background(), LoginOptions{URL: "https://Coolify.Example.com/", Name: "home", Token: "secret-token"})
	if err != nil || result.URL != "https://coolify.example.com" || result.Team != "Platform" || result.Server != "4.3.18" || !result.Default || result.Replaced || result.Path != path {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if len(saved) != 1 || saved[0].Token != "secret-token" || savedDefault {
		t.Fatalf("saved=%+v default=%t", saved, savedDefault)
	}
	// Logging in again with the same name reports a replacement.
	result, err = app.Login(context.Background(), LoginOptions{URL: "https://coolify.example.com", Name: "home", Token: "secret-token", Default: true, Replace: true})
	if err != nil || !result.Replaced || !savedDefault {
		t.Fatalf("replace: result=%+v err=%v", result, err)
	}
	out, err := app.Logout(context.Background(), LogoutOptions{Name: "home"})
	if err != nil || out.Path != path {
		t.Fatalf("logout: %+v %v", out, err)
	}
	if _, err := app.Logout(context.Background(), LogoutOptions{Name: "home"}); !errors.Is(err, ErrInput) {
		t.Fatalf("logout unknown: %v", err)
	}
}

func TestLoginChecksTheInstanceFirstAndRefusesADuplicate(t *testing.T) {
	f := newBackend()
	built, saves := 0, 0
	healthErr := error(&coolify.NotCoolifyError{Endpoint: "/api/health", StatusCode: 404})
	match := auth.Match{}
	savedDefault, madeDefault := "", false
	app := New(Dependencies{
		NewBackend:         func(auth.Credentials) (Backend, error) { built++; return f, nil },
		CheckHealth:        func(context.Context, string) error { return healthErr },
		FindLogin:          func(string, string, string) (auth.Match, error) { return match, nil },
		InspectCredentials: func(auth.Options) auth.Report { return auth.Report{Default: savedDefault} },
		SaveCredentials: func(p string, _ auth.Stored, makeDefault bool) (string, error) {
			saves++
			madeDefault = makeDefault
			return p, nil
		},
	})
	options := LoginOptions{URL: "https://coolify.example.com", Name: "home", Token: "secret-token"}
	_, err := app.Login(context.Background(), options)
	if found, ok := problem.Classify(err); !ok || found.Code != problem.CodeNotCoolify || built != 0 || saves != 0 ||
		!strings.HasPrefix(err.Error(), "no Coolify answered at https://coolify.example.com: ") {
		t.Fatalf("health failure: err=%v problem=%+v built=%d saves=%d", err, found, built, saves)
	}
	if _, err := app.CheckInstance(context.Background(), "coolify.example.com"); !errors.Is(err, ErrInput) {
		t.Fatalf("bare host: %v", err)
	}
	healthErr = nil
	if address, err := app.CheckInstance(context.Background(), " https://Coolify.example.com/ "); err != nil || address != "https://coolify.example.com" {
		t.Fatalf("check instance: %q %v", address, err)
	}
	// The same URL with the same token is refused before the server is asked.
	match = auth.Match{Names: []string{"lab"}, Duplicate: "lab"}
	_, err = app.Login(context.Background(), options)
	if found, ok := problem.Classify(err); !ok || found.Code != problem.CodeAlreadySaved || found.Context != "lab" || !errors.Is(err, ErrInput) || built != 0 || saves != 0 {
		t.Fatalf("duplicate: err=%v problem=%+v built=%d", err, found, built)
	}
	// The same URL with another token is saved.
	match = auth.Match{Names: []string{"lab"}}
	if result, err := app.Login(context.Background(), options); err != nil || result.Name != "home" || built != 1 || saves != 1 {
		t.Fatalf("new token: %+v %v", result, err)
	}
	// --default for the context that already holds the token still changes
	// something while another context is the default, so it is saved.
	match = auth.Match{Names: []string{"home"}, Duplicate: "home"}
	savedDefault = "lab"
	options.Default = true
	if _, err := app.Login(context.Background(), options); err != nil || built != 2 || saves != 2 || !madeDefault {
		t.Fatalf("--default on a saved login: err=%v built=%d saves=%d default=%t", err, built, saves, madeDefault)
	}
	// Once it is the default, or when --default names another context, there
	// is nothing to change.
	savedDefault = "home"
	if result, err := app.Login(context.Background(), options); err != nil || !result.Unchanged || saves != 2 || built != 3 {
		t.Fatalf("--default on the default: %+v err=%v saves=%d", result, err, saves)
	}
	savedDefault, options.Name = "lab", "work"
	if _, err := app.Login(context.Background(), options); !errors.Is(err, ErrInput) || saves != 2 {
		t.Fatalf("--default under another name: err=%v saves=%d", err, saves)
	}
}

func TestServiceLogsKeepSelectionDuringRetryAndFollow(t *testing.T) {
	f := composeBackend()
	f.version = "4.4.0"
	f.logsErrors = []error{notRunningRefusal{}, nil, nil}
	f.snapshots = []string{"", "t1 worker", "t1 worker\nt2 worker"}
	app, _, _ := testApp(f)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var chunks []string
	err := app.Logs(ctx, LogsOptions{Options: linkedOptions(t), Lines: 10, Service: "worker", Follow: true}, func(event Event) error {
		if event.Type == "logs" {
			chunks = append(chunks, event.Logs)
			if len(chunks) == 2 {
				cancel()
			}
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(chunks, []string{"t1 worker\n", "t2 worker\n"}) {
		t.Fatalf("chunks=%q error=%v", chunks, err)
	}
	if !reflect.DeepEqual(f.logServices, []string{"worker", "worker", "worker"}) || f.calls["version"] != 1 {
		t.Fatalf("selectors=%q version calls=%d", f.logServices, f.calls["version"])
	}
}

func TestServiceLogsRequireSupportedServer(t *testing.T) {
	for _, version := range []string{"4.3.23", "4.3.99", "4.4.0-rc.1", "4.4", "unknown", "4.4.0", "4.4.1", "4.5.0", "5.0.0"} {
		t.Run(version, func(t *testing.T) {
			f := composeBackend()
			f.version = version
			app, _, _ := testApp(f)
			err := app.Logs(context.Background(), LogsOptions{Options: linkedOptions(t), Lines: 10, Service: "worker"}, nil)
			supported := version == "4.4.0" || version == "4.4.1" || version == "4.5.0" || version == "5.0.0"
			if supported {
				if err != nil || f.calls["logs"] != 1 {
					t.Fatalf("logs=%d err=%v", f.calls["logs"], err)
				}
			} else if !errors.Is(err, ErrInput) || f.calls["logs"] != 0 {
				t.Fatalf("logs=%d err=%v", f.calls["logs"], err)
			}
		})
	}
	f := composeBackend()
	f.versionError = errors.New("version unavailable")
	app, _, _ := testApp(f)
	err := app.Logs(context.Background(), LogsOptions{Options: linkedOptions(t), Lines: 10, Service: "worker"}, nil)
	if !errors.Is(err, f.versionError) || f.calls["logs"] != 0 {
		t.Fatalf("err=%v calls=%v", err, f.calls)
	}
	f = newBackend()
	app, _, _ = testApp(f)
	err = app.Logs(context.Background(), LogsOptions{Options: linkedOptions(t), Lines: 10, Service: "worker"}, nil)
	if !errors.Is(err, ErrInput) || f.calls["logs"] != 0 || f.calls["version"] != 0 {
		t.Fatalf("err=%v calls=%v", err, f.calls)
	}
}

func TestServiceLogsReportMissingServiceWithoutFallback(t *testing.T) {
	f := composeBackend()
	f.version = "4.4.0"
	f.logsErrors = []error{statusError{code: 404}}
	app, _, _ := testApp(f)
	events := 0
	err := app.Logs(context.Background(), LogsOptions{Options: linkedOptions(t), Lines: 10, Service: "worker"}, func(Event) error { events++; return nil })
	var status statusError
	if err == nil || !strings.Contains(err.Error(), `Compose service "worker"`) || !errors.As(err, &status) || events != 0 || f.calls["logs"] != 1 {
		t.Fatalf("err=%v events=%d calls=%v", err, events, f.calls)
	}
}
