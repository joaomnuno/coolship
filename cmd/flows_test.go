package cmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joaomnuno/coolship/cmd"
	"github.com/joaomnuno/coolship/internal/auth"
	"github.com/joaomnuno/coolship/internal/config"
	"github.com/joaomnuno/coolship/internal/coolify"
	"github.com/joaomnuno/coolship/internal/gitinfo"
	"github.com/joaomnuno/coolship/internal/problem"
	"github.com/joaomnuno/coolship/internal/service"
	"github.com/joaomnuno/coolship/internal/ui"
)

// These tests exercise the wiring the executable performs: the real command
// tree, the real workflows, and the real HTTP client against a controlled
// Coolify server. Only the server is a substitute.

const testToken = "integration-token"

// server records the requests a flow makes so duplicated resolution or repeated
// deployment submission fails the test rather than passing silently.
type server struct {
	mu         sync.Mutex
	requests   []string
	deployment []string
	buildLogs  string
	beforePoll func(*http.Request, int)
	staging    bool
	logs       []string
	variables  []map[string]any
	creations  []map[string]any
	// status replaces the application's running:healthy when set, and
	// notRunning makes the logs endpoint refuse as Coolify 4.3.18 does for
	// an application without a container.
	status     string
	notRunning bool
	// stopAfter is how many logs snapshots are served before the container
	// goes away: later logs calls refuse as notRunning does, and the
	// application reads exited:unhealthy from then on.
	stopAfter int
	history   []map[string]any // deployment rows, newest first, as the list endpoint returns them
	keys      []map[string]any // private keys Coolify holds, as GET /security/keys lists them
	keyBodies []map[string]any // what POST /security/keys received
}

func (s *server) record(entry string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, entry)
	count := 0
	for _, seen := range s.requests {
		if seen == entry {
			count++
		}
	}
	return count
}

func (s *server) counts() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := map[string]int{}
	for _, entry := range s.requests {
		result[entry]++
	}
	return result
}

func newServer(t *testing.T, s *server) *httptest.Server {
	t.Helper()
	application := map[string]any{
		"uuid": "app-1", "name": "fenix-bot", "status": "running:healthy", "fqdn": "https://fenix.example.com",
	}
	if s.status != "" {
		application["status"] = s.status
	}
	second := map[string]any{"uuid": "app-2", "name": "fenix-api", "status": "running:healthy", "fqdn": "https://api.example.com"}
	// A Compose application as Coolify 4.3.x sends it: fqdn null and the
	// per-service map json_encoded inside a string, slashes escaped.
	compose := map[string]any{"uuid": "app-3", "name": "fenix-compose", "status": "running:healthy", "fqdn": nil, "build_pack": "dockercompose",
		"docker_compose_domains": `{"bot":{"domain":"https:\/\/bot.example.com","redirect":"non-www"},"api":{"domain":"https:\/\/api-c.example.com"}}`}
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, value any) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(value); err != nil {
			t.Errorf("encode response: %v", err)
		}
	}
	handle := func(pattern string, fn func(http.ResponseWriter, *http.Request, int)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if authorization := r.Header.Get("Authorization"); authorization != "Bearer "+testToken {
				// A wrong token is a legitimate 401 (login must handle it); a
				// missing header is a wiring bug.
				if authorization == "" {
					t.Errorf("%s %s: missing bearer credentials", r.Method, r.URL.Path)
				}
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fn(w, r, s.record(r.Method+" "+r.URL.Path))
		})
	}
	// Coolify's health check is public: no token is sent or needed.
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("health check sent credentials")
		}
		_, _ = w.Write([]byte("OK"))
	})
	handle("GET /api/v1/teams/current", func(w http.ResponseWriter, _ *http.Request, _ int) {
		write(w, map[string]any{"id": 0, "name": "PelicanOS"})
	})
	handle("GET /api/v1/version", func(w http.ResponseWriter, _ *http.Request, _ int) {
		// Coolify 4.3.18 answers in plain text with an HTML content type.
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("4.3.18"))
	})
	handle("GET /api/v1/projects", func(w http.ResponseWriter, _ *http.Request, _ int) {
		write(w, []map[string]any{{"uuid": "project-1", "name": "Personal"}})
	})
	environments := []map[string]any{{"uuid": "env-1", "name": "production"}}
	if s.staging {
		environments = append(environments, map[string]any{"uuid": "env-2", "name": "staging"})
		staged := map[string]any{"uuid": "app-4", "name": "fenix-bot", "status": "running:healthy", "fqdn": "https://staging.example.com"}
		handle("GET /api/v1/projects/project-1/env-2", func(w http.ResponseWriter, _ *http.Request, _ int) {
			write(w, map[string]any{"uuid": "env-2", "name": "staging", "applications": []map[string]any{staged}})
		})
		handle("GET /api/v1/applications/app-4", func(w http.ResponseWriter, _ *http.Request, _ int) {
			write(w, staged)
		})
	}
	handle("GET /api/v1/projects/project-1", func(w http.ResponseWriter, _ *http.Request, _ int) {
		write(w, map[string]any{"uuid": "project-1", "name": "Personal", "environments": environments})
	})
	handle("GET /api/v1/projects/project-1/environments", func(w http.ResponseWriter, _ *http.Request, _ int) {
		write(w, environments)
	})
	environment := map[string]any{"uuid": "env-1", "name": "production", "applications": []map[string]any{application, second, compose}}
	handle("GET /api/v1/projects/project-1/env-1", func(w http.ResponseWriter, _ *http.Request, _ int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		write(w, environment)
	})
	handle("GET /api/v1/applications/app-1", func(w http.ResponseWriter, _ *http.Request, _ int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		write(w, application)
	})
	handle("PATCH /api/v1/applications/app-1", func(w http.ResponseWriter, r *http.Request, _ int) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("patch body: %v", err)
		}
		if domains, ok := body["domains"].(string); ok {
			// The server keeps a URL's port apart from the domain; the
			// fake knows port 3000 as the one the tests send.
			application["fqdn"] = strings.ReplaceAll(domains, ":3000", "")
		}
		write(w, map[string]any{"uuid": "app-1"})
	})
	handle("GET /api/v1/applications/app-2", func(w http.ResponseWriter, _ *http.Request, _ int) {
		write(w, second)
	})
	handle("GET /api/v1/applications/app-3", func(w http.ResponseWriter, _ *http.Request, _ int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		write(w, compose)
	})
	// The server refuses domains for a Compose application and takes the
	// map as an array under docker_compose_domains, which replaces the
	// stored map whole; it is stored json_encoded, as read back.
	handle("PATCH /api/v1/applications/app-3", func(w http.ResponseWriter, r *http.Request, _ int) {
		var body struct {
			Domains  *string `json:"domains"`
			Services []struct {
				Name     string  `json:"name"`
				Domain   string  `json:"domain"`
				Redirect *string `json:"redirect"`
			} `json:"docker_compose_domains"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("patch body: %v", err)
		}
		if body.Domains != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			write(w, map[string]any{"message": "Validation failed.", "errors": map[string]any{"domains": "The domains field cannot be used for dockercompose applications. Use docker_compose_domains instead to set domains for individual services."}})
			return
		}
		var stored []string
		for _, service := range body.Services {
			domain := strings.ReplaceAll(service.Domain, ":3000", "") // the port is kept apart from the domain
			entry := `"` + service.Name + `":{"domain":"` + strings.ReplaceAll(domain, "/", `\/`) + `"`
			if service.Redirect != nil {
				entry += `,"redirect":"` + *service.Redirect + `"`
			}
			stored = append(stored, entry+"}")
		}
		s.mu.Lock()
		compose["docker_compose_domains"] = "{" + strings.Join(stored, ",") + "}"
		s.mu.Unlock()
		write(w, map[string]any{"uuid": "app-3"})
	})
	handle("GET /api/v1/servers", func(w http.ResponseWriter, _ *http.Request, _ int) {
		write(w, []map[string]any{
			{"uuid": "server-1", "name": "Master Ubuntu", "ip": "10.0.0.1", "is_reachable": true, "is_usable": true, "settings": map[string]any{"is_usable": true}},
			{"uuid": "server-2", "name": "Build box", "ip": "10.0.0.2", "is_reachable": false, "is_usable": false},
		})
	})
	// Creation answers as Coolify 4.3.18 does: 201 with the uuid and the
	// generated domain, or 422 with a message and field errors. The new
	// application then appears in the environment like any other. The three
	// creation endpoints share the shape and differ in the source they take.
	create := func(source string) func(http.ResponseWriter, *http.Request, int) {
		return func(w http.ResponseWriter, r *http.Request, _ int) {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("creation body: %v", err)
			}
			s.mu.Lock()
			s.creations = append(s.creations, body)
			s.mu.Unlock()
			if body["git_repository"] == "https://github.com/joaomnuno/private" {
				w.WriteHeader(http.StatusUnprocessableEntity)
				write(w, map[string]any{"message": "Validation failed.", "errors": map[string]any{"git_repository": []string{"Repository is not accessible."}}})
				return
			}
			if body["project_uuid"] != "project-1" || body["environment_name"] != "production" || body["server_uuid"] != "server-1" || body["instant_deploy"] != false {
				t.Errorf("unexpected creation body %v", body)
			}
			switch source {
			case "public":
				if body["github_app_uuid"] != nil || body["private_key_uuid"] != nil {
					t.Errorf("public creation names a private source: %v", body)
				}
			case "private-github-app":
				if body["github_app_uuid"] != "gh-seven" || body["private_key_uuid"] != nil {
					t.Errorf("github app creation body %v", body)
				}
			case "private-deploy-key":
				if body["github_app_uuid"] != nil || body["private_key_uuid"] != "key-ci-key" || !strings.HasPrefix(body["git_repository"].(string), "git@") {
					t.Errorf("deploy key creation body %v", body)
				}
			}
			name, _ := body["name"].(string)
			created := map[string]any{"uuid": "app-" + name, "name": name, "status": "exited:unhealthy", "fqdn": "https://app-" + name + ".coolify.example.com"}
			environment["applications"] = append(environment["applications"].([]map[string]any), created)
			mux.HandleFunc("GET /api/v1/applications/app-"+name, func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+testToken {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				s.record(r.Method + " " + r.URL.Path)
				write(w, created)
			})
			// A run that is asked reads the new application's state for its
			// next steps; it has no variables yet.
			mux.HandleFunc("GET /api/v1/applications/app-"+name+"/envs", func(w http.ResponseWriter, r *http.Request) {
				s.record(r.Method + " " + r.URL.Path)
				write(w, []map[string]any{})
			})
			w.WriteHeader(http.StatusCreated)
			write(w, map[string]any{"uuid": created["uuid"], "domains": created["fqdn"]})
		}
	}
	handle("POST /api/v1/applications/public", create("public"))
	handle("POST /api/v1/applications/private-github-app", create("private-github-app"))
	handle("POST /api/v1/applications/private-deploy-key", create("private-deploy-key"))
	// GitHub Apps as 4.3.18 lists them: the built-in public source first,
	// then installations; branches are keyed by row id, and a repository the
	// app cannot see relays GitHub's 404.
	handle("GET /api/v1/github-apps", func(w http.ResponseWriter, _ *http.Request, _ int) {
		write(w, []map[string]any{
			{"id": 0, "uuid": "gh-public", "name": "Public GitHub", "html_url": "https://github.com", "is_public": true, "is_system_wide": false, "team_id": 0, "organization": nil},
			{"id": 7, "uuid": "gh-seven", "name": "homelab-app", "html_url": "https://github.com", "is_public": false, "is_system_wide": false, "team_id": 0, "organization": nil, "installation_id": 42},
		})
	})
	handle("GET /api/v1/github-apps/7/repositories/joaomnuno/private-app/branches", func(w http.ResponseWriter, _ *http.Request, _ int) {
		write(w, map[string]any{"branches": []map[string]any{{"name": "main", "protected": false}}})
	})
	handle("GET /api/v1/github-apps/7/repositories/joaomnuno/other-private/branches", func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.WriteHeader(http.StatusNotFound)
		write(w, map[string]any{"message": "Error loading branches from GitHub.", "error": "Not Found"})
	})
	handle("GET /api/v1/security/keys", func(w http.ResponseWriter, _ *http.Request, _ int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		write(w, s.keys)
	})
	// Key creation as 4.3.18 does it: the private key is supplied, the
	// public half is derived, and only the uuid comes back.
	handle("POST /api/v1/security/keys", func(w http.ResponseWriter, r *http.Request, _ int) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("key body: %v", err)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.keyBodies = append(s.keyBodies, body)
		name, _ := body["name"].(string)
		private, _ := body["private_key"].(string)
		if !strings.HasPrefix(private, "-----BEGIN OPENSSH PRIVATE KEY-----\n") || name == "" {
			t.Errorf("key creation body %v", body)
		}
		s.keys = append(s.keys, map[string]any{"id": len(s.keys) + 10, "uuid": "key-" + name, "name": name, "description": body["description"],
			"public_key": "ssh-ed25519 DERIVED " + name, "fingerprint": "fp-" + name, "is_git_related": false})
		w.WriteHeader(http.StatusCreated)
		write(w, map[string]any{"uuid": "key-" + name})
	})
	handle("POST /api/v1/deploy", func(w http.ResponseWriter, r *http.Request, calls int) {
		var body struct {
			UUID        string `json:"uuid"`
			Force       bool   `json:"force"`
			PullRequest int    `json:"pr"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.UUID != "app-1" {
			t.Errorf("unexpected deployment body %+v (%v)", body, err)
		}
		// Coolify 4.3.18 answers an unknown pull request with 200 and no UUID.
		if body.PullRequest == 9 {
			write(w, map[string]any{"deployments": []map[string]any{
				{"resource_uuid": "app-1", "message": "Pull request 9 not found for this resource."},
			}})
			return
		}
		write(w, map[string]any{"deployments": []map[string]any{
			{"resource_uuid": "app-1", "deployment_uuid": "deploy-1", "message": "queued"},
		}})
	})
	handle("GET /api/v1/deployments/deploy-1", func(w http.ResponseWriter, r *http.Request, calls int) {
		if s.beforePoll != nil {
			s.beforePoll(r, calls)
			if r.Context().Err() != nil {
				return
			}
		}
		status := s.deployment[min(calls-1, len(s.deployment)-1)]
		result := map[string]any{"deployment_uuid": "deploy-1", "status": status, "application": map[string]any{"uuid": "app-1"}}
		if s.buildLogs != "" {
			result["logs"] = s.buildLogs
		}
		write(w, result)
	})
	// History answers as Coolify 4.3.18 does: a count and the newest rows,
	// build logs included for a token that may read them. Only app-1 has
	// rows; every other application has an empty history.
	handle("GET /api/v1/deployments/applications/{uuid}", func(w http.ResponseWriter, r *http.Request, _ int) {
		take := 10
		if value := r.URL.Query().Get("take"); value != "" {
			fmt.Sscanf(value, "%d", &take)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		rows, total := []map[string]any{}, 0
		if r.PathValue("uuid") == "app-1" {
			rows = append(rows, s.history[:min(take, len(s.history))]...)
			total = len(s.history)
		}
		write(w, map[string]any{"count": total, "deployments": rows})
	})
	handle("GET /api/v1/deployments/d-old", func(w http.ResponseWriter, _ *http.Request, _ int) {
		write(w, map[string]any{"deployment_uuid": "d-old", "status": "finished", "commit": "0cd7c4a692347804dbd076a4d7e11c847e085473", "application": map[string]any{"uuid": "app-1"}})
	})
	handle("POST /api/v1/applications/app-1/stop", func(w http.ResponseWriter, _ *http.Request, _ int) {
		// The real job runs later; the controlled server flips the status at once.
		application["status"] = "exited:unhealthy"
		write(w, map[string]any{"message": "Application stopping request queued."})
	})
	handle("POST /api/v1/applications/app-1/start", func(w http.ResponseWriter, r *http.Request, _ int) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["force"] != false {
			t.Errorf("start body %v (%v)", body, err)
		}
		application["status"] = "running:healthy"
		write(w, map[string]any{"message": "Deployment request queued.", "deployment_uuid": "deploy-1"})
	})
	handle("POST /api/v1/applications/app-1/restart", func(w http.ResponseWriter, _ *http.Request, _ int) {
		write(w, map[string]any{"message": "Restart request queued.", "deployment_uuid": "deploy-1"})
	})
	handle("POST /api/v1/deployments/d-run/cancel", func(w http.ResponseWriter, _ *http.Request, _ int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, row := range s.history {
			if row["deployment_uuid"] != "d-run" {
				continue
			}
			if row["status"] != "queued" && row["status"] != "in_progress" {
				w.WriteHeader(http.StatusBadRequest)
				write(w, map[string]any{"message": fmt.Sprintf("Deployment cannot be cancelled. Current status: %s", row["status"])})
				return
			}
			row["status"] = "cancelled-by-user"
			write(w, map[string]any{"message": "Deployment cancelled successfully.", "deployment_uuid": "d-run", "status": "cancelled-by-user"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
		write(w, map[string]any{"message": "Deployment not found."})
	})
	handle("GET /api/v1/applications/app-1/logs", func(w http.ResponseWriter, r *http.Request, calls int) {
		if r.URL.Query().Get("show_timestamps") != "true" {
			t.Errorf("logs requested without timestamps: %s", r.URL.RawQuery)
		}
		stopped := s.stopAfter > 0 && calls > s.stopAfter
		if stopped {
			s.mu.Lock()
			application["status"] = "exited:unhealthy"
			s.mu.Unlock()
		}
		if s.notRunning || stopped {
			w.WriteHeader(http.StatusBadRequest)
			write(w, map[string]any{"message": "Application is not running."})
			return
		}
		write(w, map[string]any{"logs": s.logs[min(calls-1, len(s.logs)-1)]})
	})
	handle("GET /api/v1/applications/app-1/envs", func(w http.ResponseWriter, _ *http.Request, _ int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		write(w, s.variables)
	})
	handle("PATCH /api/v1/applications/app-1/envs/bulk", func(w http.ResponseWriter, r *http.Request, _ int) {
		var body struct {
			Data []map[string]any `json:"data"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("bulk body: %v", err)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, item := range body.Data {
			preview, _ := item["is_preview"].(bool)
			updated := false
			for i, existing := range s.variables {
				if existing["key"] == item["key"] && existing["is_preview"] == preview {
					s.variables[i]["value"] = item["value"]
					updated = true
				}
			}
			if !updated {
				s.variables = append(s.variables, map[string]any{"uuid": "env-" + item["key"].(string), "key": item["key"], "value": item["value"], "real_value": item["value"], "is_preview": preview, "is_buildtime": true, "is_runtime": true})
			}
		}
		write(w, []map[string]any{})
	})
	handle("DELETE /api/v1/applications/app-1/envs/env-OLD", func(w http.ResponseWriter, _ *http.Request, _ int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		kept := s.variables[:0]
		for _, existing := range s.variables {
			if existing["uuid"] != "env-OLD" {
				kept = append(kept, existing)
			}
		}
		s.variables = kept
		write(w, map[string]any{"message": "Environment variable deleted."})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	})
	instance := httptest.NewServer(mux)
	t.Cleanup(instance.Close)
	return instance
}

// run executes one command exactly as the executable would, with credentials
// supplied the way CI supplies them.
func run(t *testing.T, url, dir string, in string, args ...string) (string, string, error) {
	t.Helper()
	var out, diagnostic bytes.Buffer
	app := service.New(service.Dependencies{
		NewBackend: func(credentials auth.Credentials) (service.Backend, error) {
			return coolify.NewClient(credentials.URL, credentials.Token)
		},
		CredentialURL:   url,
		CredentialToken: testToken,
		PollInterval:    time.Millisecond,
		RunProcess: func(_ context.Context, spec service.ProcessSpec) (int, error) {
			// Record what a real runner would receive; flows do not spawn processes.
			fmt.Fprintf(&out, "spec dir=%s args=%v shell=%q env=%v\n", filepath.Base(spec.Dir), spec.Args, spec.Shell, spec.Env)
			return 0, nil
		},
		// Test directories carry a .git marker, not a repository; the answer
		// git would give is supplied here.
		InspectRepository: func(_ context.Context, dir string) (gitinfo.Repository, error) {
			return gitinfo.Repository{Remote: "https://github.com/joaomnuno/" + filepath.Base(dir), Branch: "main"}, nil
		},
		// The anonymous probe: anything named private is not.
		ProbeRemote: func(_ context.Context, remote string) ([]string, error) {
			if strings.Contains(remote, "private") {
				return nil, errors.New("git ls-remote: could not read Username for 'https://github.com': terminal prompts disabled")
			}
			return []string{"main"}, nil
		},
	})
	streams := ui.Streams{In: strings.NewReader(in), Out: &out, Err: &diagnostic, Interactive: in != ""}
	root := cmd.NewRootCommand(app, streams, "test-version")
	root.SetArgs(append([]string{"--cwd", dir}, args...))
	err := root.ExecuteContext(context.Background())
	return out.String(), diagnostic.String(), err
}

// projectDirectory returns a repository root that bounds discovery, so a test
// never walks up into the checkout it runs from.
func projectDirectory(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLinkedProjectDrivesEveryWorkflow(t *testing.T) {
	s := &server{
		deployment: []string{"in_progress", "finished"},
		logs:       []string{"2026-09-09T10:00:00Z booted\n"},
	}
	instance := newServer(t, s)
	dir := projectDirectory(t)

	// link discovers the project, selects the only project and environment, and writes the binding.
	out, _, err := run(t, instance.URL, dir, "", "link", "--application", "fenix-bot", "--format", "json")
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	var link service.LinkResult
	if err := json.Unmarshal([]byte(out), &link); err != nil {
		t.Fatalf("link output %q: %v", out, err)
	}
	if link.Target.ApplicationUUID != "app-1" || link.Path != filepath.Join(dir, "coolship.toml") {
		t.Fatalf("unexpected link result %+v", link)
	}
	written, err := os.ReadFile(link.Path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(written), testToken) || strings.Contains(string(written), instance.URL) {
		t.Fatalf("configuration retains credentials or instance address: %s", written)
	}
	binding, err := config.Parse(written)
	if err != nil {
		t.Fatalf("written configuration is unreadable: %v", err)
	}
	if binding.Project.Application != "fenix-bot" || binding.Project.Environment != "production" || binding.Project.Project != "Personal" ||
		binding.Project.ProjectUUID != "project-1" || binding.Project.EnvironmentUUID != "env-1" || binding.Project.ApplicationUUID != "app-1" {
		t.Fatalf("unexpected binding %+v", binding.Project)
	}

	// Every later command resolves from that binding alone, with no extra flags.
	out, _, err = run(t, instance.URL, dir, "", "status", "--format", "json")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	var status service.StatusResult
	if err := json.Unmarshal([]byte(out), &status); err != nil {
		t.Fatalf("status output %q: %v", out, err)
	}
	if status.Status != "running:healthy" || status.URL != "https://fenix.example.com" || status.Target.ApplicationUUID != "app-1" {
		t.Fatalf("unexpected status %+v", status)
	}

	out, diagnostic, err := run(t, instance.URL, dir, "", "deploy", "--format", "json")
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	var deploy service.DeployResult
	if err := json.Unmarshal([]byte(out), &deploy); err != nil {
		t.Fatalf("deploy output %q: %v", out, err)
	}
	if deploy.DeploymentUUID != "deploy-1" || deploy.Status != "finished" || deploy.URL != "https://fenix.example.com" || deploy.URLKind != "application" {
		t.Fatalf("unexpected deploy result %+v", deploy)
	}
	if !strings.Contains(diagnostic, "in_progress") || !strings.Contains(diagnostic, "finished") {
		t.Errorf("progress was not reported on stderr: %q", diagnostic)
	}
	// The credential-pair warning is emitted once as an event; the final result
	// must not repeat it.
	if count := strings.Count(diagnostic, "Warning:"); count != 1 {
		t.Errorf("deploy reported %d warnings, want 1: %q", count, diagnostic)
	}

	out, _, err = run(t, instance.URL, dir, "", "logs")
	if err != nil {
		t.Fatalf("logs: %v", err)
	}
	if !strings.Contains(out, "booted") {
		t.Errorf("logs output %q", out)
	}

	// One preparation per invocation. link lists while selecting, then
	// verifies its own write through the pins it wrote; status, deploy, and
	// logs each read the pins directly, with no list at all.
	want := map[string]int{
		"GET /api/v1/projects":                        1,
		"GET /api/v1/projects/project-1":              4,
		"GET /api/v1/projects/project-1/environments": 1,
		"GET /api/v1/projects/project-1/env-1":        5,
		"GET /api/v1/applications/app-1":              4,
		"POST /api/v1/deploy":                         1,
	}
	counts := s.counts()
	for endpoint, expected := range want {
		if counts[endpoint] != expected {
			t.Errorf("%s requested %d times, want %d", endpoint, counts[endpoint], expected)
		}
	}
}

func TestDryRunPlansWithoutRemoteOrLocalWrites(t *testing.T) {
	s := &server{keys: []map[string]any{}, variables: []map[string]any{{"uuid": "v1", "key": "EXISTING", "value": "remote-secret", "real_value": "remote-secret"}}}
	instance := newServer(t, s)
	dir := projectDirectory(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"init", "--project", "Personal", "--deploy", "--source", "public"}, `"deploy":true`},
		{[]string{"init", "--project", "Fresh", "--create-project", "--source", "public"}, `"new_project":true`},
		{[]string{"init", "--project", "Personal", "--source", "deploy-key", "--create-deploy-key", "proposed"}, `"new_deploy_key":true`},
		{[]string{"link", "--project", "Personal", "--environment", "production", "--application", "fenix-bot"}, `"application":"fenix-bot"`},
	} {
		out, diagnostic, err := run(t, instance.URL, dir, "", append(tc.args, "--dry-run", "--yes", "--no-input", "--json")...)
		if err != nil || !json.Valid([]byte(out)) || !strings.Contains(out, tc.want) {
			t.Fatalf("%v: out=%q stderr=%q err=%v", tc.args, out, diagnostic, err)
		}
		if paths, err := os.ReadDir(dir); err != nil || len(paths) != 1 || paths[0].Name() != ".git" {
			t.Fatalf("unexpected local files: %v, error %v", paths, err)
		}
	}
	if _, _, err := run(t, instance.URL, dir, "", "link", "--dry-run", "--no-input", "--project", "Personal", "--environment", "production"); !errors.Is(err, service.ErrInput) || !strings.Contains(err.Error(), "--application") {
		t.Fatalf("missing explicit application: %v", err)
	}
	const binding = "project = 'Personal'\nenvironment = 'production'\napplication = 'fenix-bot'\n"
	original := []byte("version = 1\n[apps.api]\n" + binding + "\n[apps.web]\n" + binding)
	path := filepath.Join(dir, "coolship.toml")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		in   string
		want string
	}{
		{[]string{"unlink", "--all", "--yes"}, "", `"name":"web"`},
		{[]string{"domain", "set", "new.example.com", "-t", "api", "--yes"}, "", `"domains":["https://new.example.com"]`},
		{[]string{"env", "push", "--file", "-", "-t", "api"}, "EXISTING=local-secret\n", `"update":[{"key":"EXISTING"}]`},
	} {
		out, diagnostic, err := run(t, instance.URL, dir, tc.in, append(tc.args, "--dry-run", "--no-input", "--json")...)
		if err != nil || !json.Valid([]byte(out)) || !strings.Contains(out, tc.want) || strings.Contains(out+diagnostic, "local-secret") || strings.Contains(out+diagnostic, "remote-secret") {
			t.Fatalf("%v: out=%q stderr=%q err=%v", tc.args, out, diagnostic, err)
		}
	}
	out, _, err := run(t, instance.URL, dir, "", "unlink", "--all", "--dry-run")
	if err != nil || !strings.Contains(out, "  api  Personal") || !strings.Contains(out, "  web  Personal") {
		t.Fatalf("human unlink plan: %q, %v", out, err)
	}
	actual, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(actual, original) {
		t.Fatalf("binding changed during dry run: %s (%v)", actual, err)
	}
	for request, count := range s.counts() {
		if !strings.HasPrefix(request, "GET ") && count != 0 {
			t.Errorf("unexpected dry-run request %s (%d calls)", request, count)
		}
	}
	if _, _, err := run(t, instance.URL, dir, "", "delete", "--dry-run"); !errors.Is(err, service.ErrInput) {
		t.Fatalf("unsupported dry run: %v", err)
	}
}

func TestInitCreatesThenEveryCommandResolvesIt(t *testing.T) {
	s := &server{deployment: []string{"finished"}}
	instance := newServer(t, s)
	dir := projectDirectory(t)
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM nginx\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(dir)

	// Noninteractive without --yes stops at the plan: no request creates anything.
	_, _, err := run(t, instance.URL, dir, "", "init", "--project", "Personal")
	if !errors.Is(err, service.ErrInput) || !strings.Contains(err.Error(), "--yes") || len(s.creations) != 0 {
		t.Fatalf("without --yes: err=%v creations=%d", err, len(s.creations))
	}
	// Declining creation revisits the server picker. Cancel from the revised plan.
	_, diagnostic, err := run(t, instance.URL, dir, "n\n1\nq\n", "init", "--project", "Personal")
	if !errors.Is(err, service.ErrCancelled) || strings.Count(diagnostic, "Review application "+name) != 2 || !strings.Contains(diagnostic, "Select server:") || !strings.Contains(diagnostic, "Master Ubuntu") || len(s.creations) != 0 {
		t.Fatalf("declined: err=%v stderr=%q", err, diagnostic)
	}
	if _, err := os.Stat(filepath.Join(dir, "coolship.toml")); !os.IsNotExist(err) {
		t.Fatalf("declined init wrote configuration: %v", err)
	}
	// The server's refusal reaches the user with its explanation, and nothing
	// is written; --source public sends a remote the probe could not read.
	_, _, err = run(t, instance.URL, dir, "", "init", "--project", "Personal", "--repo", "https://github.com/joaomnuno/private", "--source", "public", "--yes")
	if err == nil || !strings.Contains(err.Error(), "Repository is not accessible") || ui.ExitCode(err) != 1 {
		t.Fatalf("refusal: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "coolship.toml")); !os.IsNotExist(err) {
		t.Fatalf("refused init wrote configuration: %v", err)
	}

	// Accepted: the only usable server is chosen, the Dockerfile sets the
	// build pack, the repository comes from Git, and the binding is written.
	out, _, err := run(t, instance.URL, dir, "", "init", "--project", "Personal", "--yes", "--format", "json")
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	var result service.InitResult
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("init output %q: %v", out, err)
	}
	if result.Target.ApplicationUUID != "app-"+name || result.Plan.Server != "Master Ubuntu" || result.Plan.BuildPack != "dockerfile" || result.Plan.Port != 80 ||
		result.Plan.Repository != "https://github.com/joaomnuno/"+name || result.URL != "https://app-"+name+".coolify.example.com" {
		t.Fatalf("unexpected init result %+v", result)
	}
	if len(s.creations) != 2 || s.creations[1]["ports_exposes"] != "80" || s.creations[1]["build_pack"] != "dockerfile" || s.creations[1]["git_branch"] != "main" ||
		s.creations[1]["health_check_enabled"] != false || s.creations[1]["dockerfile_location"] != nil {
		t.Fatalf("creations %v", s.creations)
	}
	written, err := os.ReadFile(filepath.Join(dir, "coolship.toml"))
	if err != nil {
		t.Fatal(err)
	}
	binding, err := config.Parse(written)
	if err != nil || binding.Project.Application != name || binding.Project.Project != "Personal" || binding.Project.Environment != "production" || binding.Project.ApplicationUUID != "app-"+name {
		t.Fatalf("written binding %+v: %v", binding.Project, err)
	}
	// status resolves the new application from the same directory with no flags.
	out, _, err = run(t, instance.URL, dir, "", "status", "--format", "json")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	var status service.StatusResult
	if err := json.Unmarshal([]byte(out), &status); err != nil || status.Target.ApplicationUUID != "app-"+name || status.URL != result.URL {
		t.Fatalf("status %s: %v", out, err)
	}
	// A second init in the linked directory is refused before any request.
	if _, _, err := run(t, instance.URL, dir, "", "init", "--project", "Personal", "--name", "again", "--yes"); !errors.Is(err, service.ErrInput) || len(s.creations) != 2 {
		t.Fatalf("already linked: err=%v creations=%d", err, len(s.creations))
	}
	// Nothing was deployed, and no request went to the unusable server.
	if counts := s.counts(); counts["POST /api/v1/deploy"] != 0 || counts["POST /api/v1/applications/public"] != 2 {
		t.Fatalf("requests %v", counts)
	}
}

func TestInitCreatesComposeApplications(t *testing.T) {
	s := &server{}
	instance := newServer(t, s)
	dir := projectDirectory(t)
	for _, name := range []string{"compose.yml", "Dockerfile"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The compose file wins over the Dockerfile, is named in the plan, and
	// the services' domains travel with the request; the port is Coolify's.
	_, diagnostic, err := run(t, instance.URL, dir, "q\n", "init", "--project", "Personal", "--compose-domain", "web=https://web.example.com")
	if !errors.Is(err, service.ErrCancelled) || !strings.Contains(diagnostic, "Build pack:  dockercompose\n") || !strings.Contains(diagnostic, "Compose file: /compose.yml") || !strings.Contains(diagnostic, "Service web: https://web.example.com") || strings.Contains(diagnostic, "port") {
		t.Fatalf("declined: err=%v stderr=%q", err, diagnostic)
	}
	out, diagnostic, err := run(t, instance.URL, dir, "", "init", "--project", "Personal", "--compose-domain", "web=https://web.example.com", "--yes")
	if err != nil || strings.Contains(diagnostic, "No service has a domain") || !strings.Contains(out, "Build pack: dockercompose\n") || !strings.Contains(out, "Compose file: /compose.yml") || !strings.Contains(out, "Service web: https://web.example.com") {
		t.Fatalf("compose init: err=%v stdout=%q stderr=%q", err, out, diagnostic)
	}
	domains, _ := json.Marshal(s.creations[0]["docker_compose_domains"])
	if len(s.creations) != 1 || s.creations[0]["build_pack"] != "dockercompose" || s.creations[0]["docker_compose_location"] != "/compose.yml" || s.creations[0]["ports_exposes"] != "80" ||
		string(domains) != `[{"domain":"https://web.example.com","name":"web"}]` || s.creations[0]["health_check_enabled"] != nil {
		t.Fatalf("creation %v", s.creations[0])
	}
	// Without a domain, the result warns that the services have none.
	dir = projectDirectory(t)
	if err := os.WriteFile(filepath.Join(dir, "docker-compose.yaml"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, diagnostic, err := run(t, instance.URL, dir, "", "init", "--project", "Personal", "--name", "stack", "--yes"); err != nil || !strings.Contains(diagnostic, "No service has a domain") {
		t.Fatalf("compose without domains: err=%v stderr=%q", err, diagnostic)
	}
	// --port has no meaning for a compose application and is refused before any request.
	if _, _, err := run(t, instance.URL, projectDirectory(t), "", "init", "--project", "Personal", "--build-pack", "dockercompose", "--port", "80", "--yes"); !errors.Is(err, service.ErrInput) || len(s.creations) != 2 {
		t.Fatalf("compose with --port: err=%v creations=%d", err, len(s.creations))
	}
}

// TestInitPrintsAConfirmedWarningOnce checks a run that is asked: the
// confirmation shows the plan's warning, so the result does not print it a
// second time, and off a terminal the result is still the full text.
func TestInitPrintsAConfirmedWarningOnce(t *testing.T) {
	instance := newServer(t, &server{})
	dir := projectDirectory(t)
	if err := os.WriteFile(filepath.Join(dir, "compose.yml"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, diagnostic, err := run(t, instance.URL, dir, "y\n", "init", "--project", "Personal", "--name", "stack")
	if err != nil || strings.Count(diagnostic, "No service has a domain") != 1 || strings.Index(diagnostic, "No service has a domain") > strings.Index(diagnostic, "Review application stack") {
		t.Fatalf("err=%v stderr=%q", err, diagnostic)
	}
	if !strings.HasPrefix(out, "Created application stack (app-stack) from ") || !strings.Contains(out, "\nLinked project in ") || !strings.Contains(out, "\nApplication: stack (app-stack)\n") || strings.Contains(out+diagnostic, "┃") {
		t.Fatalf("stdout=%q stderr=%q", out, diagnostic)
	}
}

func TestInitPrivateSourcesAgainstTheServer(t *testing.T) {
	s := &server{deployment: []string{"finished"}, keys: []map[string]any{
		{"id": 0, "uuid": "key-0", "name": "localhost's key", "description": "The private key for the Coolify host machine (localhost).", "public_key": "ssh-ed25519 HOST", "fingerprint": "fp-0", "is_git_related": false, "private_key": "-----BEGIN SECRET-----"},
	}}
	instance := newServer(t, s)
	private := "https://github.com/joaomnuno/private-app"

	// A private remote with nobody to ask is refused before any request that creates.
	dir := projectDirectory(t)
	_, _, err := run(t, instance.URL, dir, "", "init", "--project", "Personal", "--repo", private, "--yes")
	if !errors.Is(err, service.ErrInput) || !strings.Contains(err.Error(), "not reachable anonymously") || !strings.Contains(err.Error(), "--source github-app or --source deploy-key") || len(s.creations) != 0 {
		t.Fatalf("auto without a prompt: %v", err)
	}
	// A GitHub App that cannot see the repository, or a typo, fails before creation.
	if _, _, err := run(t, instance.URL, dir, "", "init", "--project", "Personal", "--repo", private, "--github-app", "nope", "--yes"); !errors.Is(err, service.ErrInput) || !strings.Contains(err.Error(), "homelab-app") {
		t.Fatalf("unknown app: %v", err)
	}
	if _, _, err := run(t, instance.URL, dir, "", "init", "--project", "Personal", "--repo", "https://github.com/joaomnuno/other-private", "--github-app", "homelab-app", "--yes"); !errors.Is(err, service.ErrInput) || !strings.Contains(err.Error(), "cannot access joaomnuno/other-private") {
		t.Fatalf("inaccessible repository: %v", err)
	}
	if _, _, err := run(t, instance.URL, dir, "", "init", "--project", "Personal", "--repo", private, "--branch", "gone", "--github-app", "homelab-app", "--yes"); !errors.Is(err, service.ErrInput) || !strings.Contains(err.Error(), `branch "gone"`) {
		t.Fatalf("missing branch: %v", err)
	}
	if counts := s.counts(); counts["POST /api/v1/applications/private-github-app"] != 0 || counts["GET /api/v1/github-apps/7/repositories/joaomnuno/other-private/branches"] != 1 || counts["GET /api/v1/github-apps/7/repositories/joaomnuno/private-app/branches"] != 1 {
		t.Fatalf("requests before any creation %v", counts)
	}

	// Interactively, the source is asked for, then the only app is checked and the plan shown.
	_, diagnostic, err := run(t, instance.URL, dir, "1\nn\n", "init", "--project", "Personal", "--repo", private)
	if !errors.Is(err, service.ErrCancelled) || !strings.Contains(diagnostic, "Select source:") || !strings.Contains(diagnostic, "GitHub App") || !strings.Contains(diagnostic, "Source:      GitHub App homelab-app") || len(s.creations) != 0 {
		t.Fatalf("declined: err=%v stderr=%q", err, diagnostic)
	}
	// Accepted through the GitHub App: the private endpoint is used and the binding written.
	out, _, err := run(t, instance.URL, dir, "", "init", "--project", "Personal", "--repo", private, "--github-app", "homelab-app", "--name", "gh-app", "--yes", "--format", "json")
	if err != nil {
		t.Fatalf("github app init: %v", err)
	}
	var result service.InitResult
	if err := json.Unmarshal([]byte(out), &result); err != nil || result.Plan.Source != "github-app" || result.Plan.GitHubApp != "homelab-app" || result.Plan.Repository != private || result.Target.ApplicationUUID != "app-gh-app" {
		t.Fatalf("github app result %s: %v", out, err)
	}
	if len(s.creations) != 1 || s.creations[0]["github_app_uuid"] != "gh-seven" || s.creations[0]["git_repository"] != private {
		t.Fatalf("creations %v", s.creations)
	}
	if out, _, err := run(t, instance.URL, dir, "", "status", "--format", "json"); err != nil || !strings.Contains(out, `"application_uuid":"app-gh-app"`) {
		t.Fatalf("status after github app init: %q %v", out, err)
	}

	// A new deploy key: the key is created and printed, the application is not.
	dir = projectDirectory(t)
	sshRemote := "git@github.com:joaomnuno/private-app.git"
	out, _, err = run(t, instance.URL, dir, "", "init", "--project", "Personal", "--repo", sshRemote, "--create-deploy-key", "ci-key", "--yes")
	if err != nil {
		t.Fatalf("create key: %v", err)
	}
	for _, want := range []string{"Created deploy key ci-key (key-ci-key)", "Public key:", "ssh-ed25519 ", sshRemote + " as a read-only deploy key", "coolship init --source deploy-key --deploy-key ci-key"} {
		if !strings.Contains(out, want) {
			t.Errorf("key output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "PRIVATE KEY") || strings.Contains(out, "Created application") {
		t.Fatalf("key output leaks or overstates:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "coolship.toml")); !os.IsNotExist(err) {
		t.Fatalf("key creation wrote configuration: %v", err)
	}
	if len(s.keyBodies) != 1 || s.keyBodies[0]["name"] != "ci-key" || !strings.Contains(s.keyBodies[0]["description"].(string), "joaomnuno/private-app") || len(s.creations) != 1 {
		t.Fatalf("key bodies %v creations %d", s.keyBodies, len(s.creations))
	}
	if _, _, err := run(t, instance.URL, dir, "", "init", "--project", "Personal", "--repo", sshRemote, "--create-deploy-key", "ci-key", "--yes"); !errors.Is(err, service.ErrInput) || !strings.Contains(err.Error(), "already holds") || len(s.keyBodies) != 1 {
		t.Fatalf("duplicate key: %v", err)
	}
	// The key is then used: the SSH form is stored and the deploy key endpoint taken.
	out, _, err = run(t, instance.URL, dir, "", "init", "--project", "Personal", "--repo", sshRemote, "--deploy-key", "ci-key", "--name", "key-app", "--yes", "--format", "json")
	if err != nil {
		t.Fatalf("deploy key init: %v", err)
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil || result.Plan.Source != "deploy-key" || result.Plan.DeployKey != "ci-key" || result.Plan.Repository != sshRemote || result.Target.ApplicationUUID != "app-key-app" || result.DeployKey != nil {
		t.Fatalf("deploy key result %s: %v", out, err)
	}
	if len(s.creations) != 2 || s.creations[1]["private_key_uuid"] != "key-ci-key" || s.creations[1]["git_repository"] != sshRemote || s.creations[1]["github_app_uuid"] != nil {
		t.Fatalf("creations %v", s.creations)
	}
	written, err := os.ReadFile(filepath.Join(dir, "coolship.toml"))
	if err != nil || !strings.Contains(string(written), `application = 'key-app'`) {
		t.Fatalf("binding %s: %v", written, err)
	}
	// Interactively, even the only usable key is asked for, then shown in the
	// plan; the localhost key is never offered. Without a prompt, the source
	// and the key must both be named, so nothing private is decided implicitly.
	dir = projectDirectory(t)
	_, diagnostic, err = run(t, instance.URL, dir, "1\nn\n", "init", "--project", "Personal", "--repo", "https://github.com/joaomnuno/private-two", "--source", "deploy-key")
	if !errors.Is(err, service.ErrCancelled) || !strings.Contains(diagnostic, "Select deploy key:") || !strings.Contains(diagnostic, "1. ci-key") || strings.Contains(diagnostic, "localhost") || !strings.Contains(diagnostic, "Source:      deploy key ci-key") || !strings.Contains(diagnostic, "git@github.com:joaomnuno/private-two.git (branch main)") {
		t.Fatalf("interactive deploy key: err=%v stderr=%q", err, diagnostic)
	}
	if _, _, err := run(t, instance.URL, dir, "", "init", "--project", "Personal", "--repo", "https://gitlab.com/joaomnuno/private-two", "--yes"); !errors.Is(err, service.ErrInput) || !strings.Contains(err.Error(), "--source deploy-key") || strings.Contains(err.Error(), "github-app") {
		t.Fatalf("gitlab without a prompt: %v", err)
	}
	if _, _, err := run(t, instance.URL, dir, "", "init", "--project", "Personal", "--repo", "https://github.com/joaomnuno/private-two", "--source", "deploy-key", "--yes"); !errors.Is(err, service.ErrInput) || !strings.Contains(err.Error(), "--deploy-key") {
		t.Fatalf("single key without a prompt: %v", err)
	}
	if counts := s.counts(); counts["POST /api/v1/applications/public"] != 0 || counts["POST /api/v1/applications/private-github-app"] != 1 || counts["POST /api/v1/applications/private-deploy-key"] != 1 || counts["POST /api/v1/security/keys"] != 1 || counts["POST /api/v1/deploy"] != 0 {
		t.Fatalf("requests %v", counts)
	}
}

func TestNoninteractiveLinkRequiresExplicitSelection(t *testing.T) {
	// Two projects make the choice ambiguous, so a prompt would be required.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/projects", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"uuid": "project-1", "name": "Personal"}, {"uuid": "project-2", "name": "Work"},
		})
	})
	ambiguous := httptest.NewServer(mux)
	defer ambiguous.Close()

	dir := projectDirectory(t)
	_, _, err := run(t, ambiguous.URL, dir, "", "link")
	if err == nil || !strings.Contains(err.Error(), "--project") {
		t.Fatalf("expected a noninteractive selection error, got %v", err)
	}
	if ui.ExitCode(err) != 2 {
		t.Errorf("input failure exit code = %d, want 2", ui.ExitCode(err))
	}
	if _, err := os.Stat(filepath.Join(dir, "coolship.toml")); !os.IsNotExist(err) {
		t.Errorf("failed link wrote configuration: %v", err)
	}
}

func TestServerFailureIsReportedWithoutWriting(t *testing.T) {
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer failing.Close()
	dir := projectDirectory(t)
	_, _, err := run(t, failing.URL, dir, "", "link", "--project", "Personal", "--application", "fenix-bot")
	if err == nil {
		t.Fatal("expected the server failure to surface")
	}
	if ui.ExitCode(err) != 1 {
		t.Errorf("operational failure exit code = %d, want 1", ui.ExitCode(err))
	}
	if strings.Contains(err.Error(), testToken) {
		t.Error("diagnostic leaked the token")
	}
	if _, err := os.Stat(filepath.Join(dir, "coolship.toml")); !os.IsNotExist(err) {
		t.Errorf("failed link wrote configuration: %v", err)
	}
}

func TestDiagnosticCommandsAgainstTheServer(t *testing.T) {
	s := &server{logs: []string{"2026-01-01T00:00:00Z ok\n"}}
	instance := newServer(t, s)
	dir := projectDirectory(t)
	if _, _, err := run(t, instance.URL, dir, "", "link", "--project", "Personal", "--application", "fenix-bot"); err != nil {
		t.Fatalf("link: %v", err)
	}

	out, _, err := run(t, instance.URL, dir, "", "doctor", "--format", "json")
	if err != nil {
		t.Fatalf("doctor: %v (%s)", err, out)
	}
	var doctor service.DoctorResult
	if err := json.Unmarshal([]byte(out), &doctor); err != nil || doctor.Failed {
		t.Fatalf("doctor result %s: %v", out, err)
	}
	found := map[string]string{}
	for _, check := range doctor.Checks {
		found[check.Name] = check.Detail
	}
	if !strings.Contains(found["Server"], "Coolify 4.3.18") || !strings.Contains(found["Application"], "fenix-bot") {
		t.Fatalf("doctor checks %v", found)
	}

	out, _, err = run(t, instance.URL, dir, "", "open", "--print")
	if err != nil || strings.TrimSpace(out) != "https://fenix.example.com" {
		t.Fatalf("open: out=%q err=%v", out, err)
	}
	out, _, err = run(t, instance.URL, dir, "", "open", "--dashboard")
	if err != nil || !strings.HasPrefix(out, instance.URL+"/project/project-1/environment/env-1/application/app-1") {
		t.Fatalf("open --dashboard: out=%q err=%v", out, err)
	}

	out, _, err = run(t, instance.URL, dir, "", "config", "--format", "json")
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	var config service.ConfigResult
	if err := json.Unmarshal([]byte(out), &config); err != nil || config.CredentialSource != "environment" || config.Binding.Application != "fenix-bot" {
		t.Fatalf("config result %s: %v", out, err)
	}
	// config never contacts the server.
	if s.counts()["GET /api/v1/version"] != 1 {
		t.Fatalf("unexpected server traffic from config: %v", s.counts())
	}

	if _, _, err := run(t, instance.URL, dir, "", "unlink"); !errors.Is(err, service.ErrInput) {
		t.Fatalf("noninteractive unlink without --yes: %v", err)
	}
	if _, _, err := run(t, instance.URL, dir, "", "unlink", "--yes"); err != nil {
		t.Fatalf("unlink --yes: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "coolship.toml")); !os.IsNotExist(err) {
		t.Fatal("unlink left the configuration in place")
	}
	if _, _, err := run(t, instance.URL, dir, "", "status"); !errors.Is(err, service.ErrInput) {
		t.Fatalf("status after unlink should report not linked: %v", err)
	}
}

func TestEnvRoundTripAgainstTheServer(t *testing.T) {
	s := &server{variables: []map[string]any{
		{"uuid": "env-KEEP", "key": "KEEP", "value": "k", "real_value": "k", "is_preview": false},
		{"uuid": "env-OLD", "key": "OLD", "value": "o", "real_value": "o", "is_preview": false},
		{"uuid": "env-KEEP-preview", "key": "KEEP", "value": "preview-k", "real_value": "preview-k", "is_preview": true},
	}}
	instance := newServer(t, s)
	dir := projectDirectory(t)
	if _, _, err := run(t, instance.URL, dir, "", "link", "--project", "Personal", "--application", "fenix-bot"); err != nil {
		t.Fatalf("link: %v", err)
	}
	if _, _, err := run(t, instance.URL, dir, "", "env", "pull"); err != nil {
		t.Fatalf("pull: %v", err)
	}
	path := filepath.Join(dir, ".env")
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "KEEP=k\nOLD=o\n" {
		t.Fatalf("pulled file %q err=%v", data, err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("pulled file mode %o", info.Mode().Perm())
	}
	if err := os.WriteFile(path, []byte("KEEP=changed\nNEW=n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, instance.URL, dir, "", "env", "diff", "--format", "json")
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	var diff service.EnvDiffResult
	if err := json.Unmarshal([]byte(out), &diff); err != nil || len(diff.Added) != 1 || len(diff.Changed) != 1 || len(diff.Removed) != 1 || diff.Changed[0].Local != "" {
		t.Fatalf("diff %s: %v", out, err)
	}
	if _, _, err := run(t, instance.URL, dir, "", "env", "push", "--yes", "--prune"); err != nil {
		t.Fatalf("push: %v", err)
	}
	out, _, err = run(t, instance.URL, dir, "", "env", "diff", "--exit-code")
	if err != nil || !strings.Contains(out, "No differences") {
		t.Fatalf("after push: out=%q err=%v", out, err)
	}
	// The preview scope was never touched.
	out, _, err = run(t, instance.URL, dir, "", "env", "diff", "--preview", "--show-values")
	if err != nil || !strings.Contains(out, "~ KEEP: local changed, remote preview-k") {
		t.Fatalf("preview scope: out=%q err=%v", out, err)
	}
}

func TestEnvStdioAgainstTheServer(t *testing.T) {
	s := &server{variables: []map[string]any{
		{"uuid": "regular", "key": "MODE", "value": "regular-value", "real_value": "regular-value"},
		{"uuid": "preview", "key": "MODE", "value": "preview-value", "real_value": "preview-value", "is_preview": true},
		{"uuid": "withheld", "key": "WITHHELD", "is_preview": true, "is_shown_once": true},
		{"uuid": "shared", "key": "SHARED", "value": "{{team.X}}", "real_value": "resolved-secret", "is_preview": true, "is_shared": true},
	}}
	instance := newServer(t, s)
	dir := projectDirectory(t)
	if _, _, err := run(t, instance.URL, dir, "", "link", "--project", "Personal", "--application", "fenix-bot"); err != nil {
		t.Fatal(err)
	}
	out, diagnostic, err := run(t, instance.URL, dir, "", "env", "pull", "--file", "-", "--preview")
	if err != nil || !strings.Contains(out, "MODE=preview-value\n") || !strings.Contains(out, "SHARED={{team.X}}\n") ||
		strings.Contains(out, "resolved-secret") || strings.Contains(out, "regular-value") || strings.Contains(out, "Wrote") ||
		strings.Contains(out, "WITHHELD=") || !strings.Contains(diagnostic, "WITHHELD") {
		t.Fatalf("pull: stdout=%q stderr=%q err=%v", out, diagnostic, err)
	}
	for _, args := range [][]string{{"pull", "--json"}, {"push"}, {"push", "--yes", "--prune"}} {
		args = append(append([]string{"env"}, args...), "--file", "-")
		if out, _, err := run(t, instance.URL, dir, "bad key=secret", args...); out != "" || !errors.Is(err, service.ErrInput) || strings.Contains(err.Error(), "secret") {
			t.Fatalf("invalid %v: out=%q err=%v", args, out, err)
		}
	}
	for _, invalid := range []string{"private malformed=value\n", "A='valid' trailing-private-value\n", "A=\"secret-multiline\n"} {
		_, _, err := run(t, instance.URL, dir, invalid, "env", "diff", "--file", "-")
		if err == nil || !strings.Contains(err.Error(), "stdin") || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "secret") {
			t.Fatalf("unsafe or missing parse diagnostic: %v", err)
		}
	}
	const multiline = "MULTI=\"line one\nline two\"\n"
	out, _, err = run(t, instance.URL, dir, multiline, "env", "push", "--file", "-", "--yes", "--preview", "--json")
	if err != nil || !json.Valid([]byte(out)) || !strings.Contains(out, "MULTI") || strings.Contains(out, "line two") {
		t.Fatalf("stdin push: out=%q err=%v", out, err)
	}
	out, _, err = run(t, instance.URL, dir, "", "env", "diff", "--file", "-", "--preview", "--json")
	if err != nil || !strings.Contains(out, `"file":"-"`) || !strings.Contains(out, `"key":"MULTI"`) || strings.Contains(out, "line two") {
		t.Fatalf("empty stdin diff: out=%q err=%v", out, err)
	}
	out, _, err = run(t, instance.URL, dir, "", "env", "pull", "--file", "-", "--preview")
	if err != nil || !strings.Contains(out, `MULTI="line one\nline two"`) {
		t.Fatalf("multiline round trip: out=%q err=%v", out, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != ".git" && entry.Name() != "coolship.toml" {
			t.Errorf("unexpected local file after env stdio: %s", entry.Name())
		}
	}
}

func TestPreviewDeploymentAgainstTheServer(t *testing.T) {
	s := &server{deployment: []string{"finished"}}
	instance := newServer(t, s)
	dir := projectDirectory(t)
	if _, _, err := run(t, instance.URL, dir, "", "link", "--project", "Personal", "--application", "fenix-bot"); err != nil {
		t.Fatalf("link: %v", err)
	}
	out, _, err := run(t, instance.URL, dir, "", "preview", "--pr", "7", "--format", "json")
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	var result service.DeployResult
	if err := json.Unmarshal([]byte(out), &result); err != nil || result.PullRequest != 7 || result.Status != "finished" {
		t.Fatalf("preview result %s: %v", out, err)
	}
	// The application's FQDN is the production one, so a preview ends with
	// its deployment page even when it finished.
	page := instance.URL + "/project/project-1/environment/env-1/application/app-1/deployment/deploy-1"
	if result.URL != page || result.URLKind != "deployment" {
		t.Fatalf("preview url=%q kind=%q", result.URL, result.URLKind)
	}
	out, _, err = run(t, instance.URL, dir, "", "preview", "--pr", "7")
	if err != nil || !strings.HasSuffix(out, "Status: finished\n"+page+"\n") {
		t.Fatalf("preview: out=%q err=%v", out, err)
	}
	_, _, err = run(t, instance.URL, dir, "", "preview", "--pr", "9")
	if err == nil || !strings.Contains(err.Error(), "Pull request 9 not found") || ui.ExitCode(err) != 1 {
		t.Fatalf("unknown pull request: %v", err)
	}
}

// TestDeploymentEndsWithTheURLAgainstTheServer reads the URL line from a
// real response: the application's domain when the deployment finished, its
// Coolify page when it was only queued or failed.
func TestDeploymentEndsWithTheURLAgainstTheServer(t *testing.T) {
	s := &server{deployment: []string{"in_progress", "finished"}}
	instance := newServer(t, s)
	dir := projectDirectory(t)
	if _, _, err := run(t, instance.URL, dir, "", "link", "--project", "Personal", "--application", "fenix-bot"); err != nil {
		t.Fatalf("link: %v", err)
	}
	page := instance.URL + "/project/project-1/environment/env-1/application/app-1/deployment/deploy-1"
	out, _, err := run(t, instance.URL, dir, "", "deploy")
	if err != nil || out != "Deployment: deploy-1\nApplication: fenix-bot (app-1)\nStatus: finished\nhttps://fenix.example.com\n" {
		t.Fatalf("deploy: out=%q err=%v", out, err)
	}
	out, _, err = run(t, instance.URL, dir, "", "start", "--no-wait")
	if err != nil || out != "Deployment: deploy-1\nApplication: fenix-bot (app-1)\nStatus: queued\n"+page+"\n" {
		t.Fatalf("start --no-wait: out=%q err=%v", out, err)
	}
	if requests := s.counts()["GET /api/v1/applications/app-1"]; requests != 3 {
		t.Fatalf("the application was read %d times for link, deploy, and start; the URL must not add a request", requests)
	}

	s.deployment = []string{"failed"}
	out, diagnostic, err := run(t, instance.URL, dir, "", "deploy")
	var failure *service.DeploymentError
	if !errors.As(err, &failure) || out != "" || !strings.HasSuffix(diagnostic, "Deployment deploy-1: failed\nDeployment page: "+page+"\n") {
		t.Fatalf("failed deploy: out=%q stderr=%q err=%v", out, diagnostic, err)
	}
	out, diagnostic, err = run(t, instance.URL, dir, "", "restart", "--yes")
	if !errors.As(err, &failure) || out != "" || !strings.HasSuffix(diagnostic, "Deployment page: "+page+"\n") {
		t.Fatalf("failed restart: out=%q stderr=%q err=%v", out, diagnostic, err)
	}
}

func TestMonorepoTargetsAgainstTheServer(t *testing.T) {
	s := &server{deployment: []string{"finished"}}
	instance := newServer(t, s)
	root := projectDirectory(t)
	for _, dir := range []string{"apps/web", "apps/api"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := run(t, instance.URL, filepath.Join(root, "apps/web"), "", "link", "--target", "web", "--project", "Personal", "--application", "fenix-bot"); err != nil {
		t.Fatalf("link web: %v", err)
	}
	if _, _, err := run(t, instance.URL, filepath.Join(root, "apps/api"), "", "link", "--target", "api", "--project", "Personal", "--application", "fenix-api"); err != nil {
		t.Fatalf("link api: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "coolship.toml"))
	if !strings.Contains(string(data), "[apps.web]") || !strings.Contains(string(data), "[apps.api]") || !strings.Contains(string(data), `root = 'apps/api'`) {
		t.Fatalf("configuration:\n%s", data)
	}
	// From apps/api the api target is implied; from the root a target is required.
	out, _, err := run(t, instance.URL, filepath.Join(root, "apps/api"), "", "status", "--format", "json")
	if err != nil {
		t.Fatalf("status from apps/api: %v", err)
	}
	var status service.StatusResult
	if err := json.Unmarshal([]byte(out), &status); err != nil || status.Target.Target != "api" || status.Target.ApplicationUUID != "app-2" {
		t.Fatalf("status %s: %v", out, err)
	}
	if _, _, err := run(t, instance.URL, root, "", "status"); !errors.Is(err, service.ErrInput) {
		t.Fatalf("root without target: %v", err)
	}
	out, _, err = run(t, instance.URL, root, "", "deploy", "web", "--format", "json")
	if err != nil {
		t.Fatalf("deploy web: %v", err)
	}
	var deploy service.DeployResult
	if err := json.Unmarshal([]byte(out), &deploy); err != nil || deploy.Target.Target != "web" || deploy.Target.ApplicationUUID != "app-1" {
		t.Fatalf("deploy %s: %v", out, err)
	}
	if s.counts()["POST /api/v1/deploy"] != 1 {
		t.Fatalf("deploy calls: %v", s.counts())
	}
}

func TestDevReceivesServerVariables(t *testing.T) {
	s := &server{variables: []map[string]any{
		{"uuid": "e1", "key": "SHARED", "value": "{{team.X}}", "real_value": "resolved", "is_preview": false, "is_runtime": true, "is_shared": true},
		{"uuid": "e2", "key": "PLAIN", "value": "p", "real_value": "p", "is_preview": false, "is_runtime": true},
		{"uuid": "e3", "key": "PLAIN", "value": "pp", "real_value": "pp", "is_preview": true, "is_runtime": true},
	}}
	instance := newServer(t, s)
	dir := projectDirectory(t)
	if _, _, err := run(t, instance.URL, dir, "", "link", "--project", "Personal", "--application", "fenix-bot"); err != nil {
		t.Fatalf("link: %v", err)
	}
	out, _, err := run(t, instance.URL, dir, "", "dev", "--", "printenv", "PLAIN")
	if err != nil || !strings.Contains(out, "args=[printenv PLAIN]") || !strings.Contains(out, "env=[PLAIN=p SHARED=resolved]") {
		t.Fatalf("dev: out=%q err=%v", out, err)
	}
}

func TestDomainRoundTripAgainstTheServer(t *testing.T) {
	s := &server{}
	instance := newServer(t, s)
	dir := projectDirectory(t)
	if _, _, err := run(t, instance.URL, dir, "", "link", "--project", "Personal", "--application", "fenix-bot"); err != nil {
		t.Fatalf("link: %v", err)
	}
	out, _, err := run(t, instance.URL, dir, "", "domain")
	if err != nil || strings.TrimSpace(out) != "https://fenix.example.com" {
		t.Fatalf("domain: out=%q err=%v", out, err)
	}
	if _, _, err := run(t, instance.URL, dir, "", "domain", "set", "new.example.com", "--yes"); err != nil {
		t.Fatalf("set: %v", err)
	}
	out, _, err = run(t, instance.URL, dir, "", "status", "--format", "json")
	if err != nil || !strings.Contains(out, `"url":"https://new.example.com"`) {
		t.Fatalf("status after set: out=%q err=%v", out, err)
	}
	// Pairs are for a Compose application; this one takes URLs.
	if _, _, err := run(t, instance.URL, dir, "", "domain", "set", "web=other.example.com", "--yes"); !errors.Is(err, service.ErrInput) || !strings.Contains(err.Error(), "Compose") {
		t.Fatalf("pairs on a plain application: %v", err)
	}
	// A URL with a port is applied; the server keeps the port apart from
	// the domain, which is read back without it.
	out, _, err = run(t, instance.URL, dir, "", "domain", "set", "https://ported.example.com:3000", "--yes")
	if err != nil || !strings.Contains(out, "Domains of fenix-bot: https://ported.example.com:3000\n") {
		t.Fatalf("set with port: out=%q err=%v", out, err)
	}
	out, _, err = run(t, instance.URL, dir, "", "domain")
	if err != nil || strings.TrimSpace(out) != "https://ported.example.com" {
		t.Fatalf("domain after port: out=%q err=%v", out, err)
	}
	// A host of symbols is invalid input, not a request for the server to refuse.
	if _, _, err := run(t, instance.URL, dir, "", "domain", "set", "=", "--yes"); !errors.Is(err, service.ErrInput) || s.counts()["PATCH /api/v1/applications/app-1"] != 2 {
		t.Fatalf("= as a domain: err=%v counts=%v", err, s.counts())
	}
}

func TestComposeDomainsRoundTripAgainstTheServer(t *testing.T) {
	s := &server{}
	instance := newServer(t, s)
	dir := projectDirectory(t)
	if _, _, err := run(t, instance.URL, dir, "", "link", "--project", "Personal", "--application", "fenix-compose"); err != nil {
		t.Fatalf("link: %v", err)
	}
	// One line per service URL, the services in one column.
	out, _, err := run(t, instance.URL, dir, "", "domain")
	if err != nil || out != "bot  https://bot.example.com\napi  https://api-c.example.com\n" {
		t.Fatalf("domain: out=%q err=%v", out, err)
	}
	out, _, err = run(t, instance.URL, dir, "", "domain", "--format", "json")
	if err != nil || !strings.Contains(out, `"domains":["https://bot.example.com","https://api-c.example.com"],"generated":false,"services":[{"service":"bot","url":"https://bot.example.com","redirect":"non-www"},{"service":"api","url":"https://api-c.example.com"}]`) {
		t.Fatalf("domain json: out=%q err=%v", out, err)
	}
	// status and open name the first service's URL.
	out, _, err = run(t, instance.URL, dir, "", "status")
	if err != nil || !strings.Contains(out, "Status: running:healthy\nURL: https://bot.example.com\n") {
		t.Fatalf("status: out=%q err=%v", out, err)
	}
	out, _, err = run(t, instance.URL, dir, "", "status", "--format", "json")
	if err != nil || !strings.Contains(out, `"status":"running:healthy","url":"https://bot.example.com"`) {
		t.Fatalf("status json: out=%q err=%v", out, err)
	}
	out, diagnostic, err := run(t, instance.URL, dir, "", "open", "--print")
	if err != nil || out != "https://bot.example.com\n" || !strings.Contains(diagnostic, "Others: https://api-c.example.com") {
		t.Fatalf("open: out=%q stderr=%q err=%v", out, diagnostic, err)
	}
	// A bare URL is refused with the services and the syntax; nothing is sent.
	_, _, err = run(t, instance.URL, dir, "", "domain", "set", "bot.example.com", "--yes")
	if !errors.Is(err, service.ErrInput) || !strings.Contains(err.Error(), "bot=https://bot.example.com api=https://api.example.com") || s.counts()["PATCH /api/v1/applications/app-3"] != 0 {
		t.Fatalf("bare URL: err=%v counts=%v", err, s.counts())
	}
	// The confirmation names the services on both sides, and the result too.
	out, diagnostic, err = run(t, instance.URL, dir, "y\n", "domain", "set", "bot=new.example.com", "api=https://api-c.example.com", "--redirect", "www")
	if err != nil || !strings.Contains(diagnostic, "from: bot=https://bot.example.com, api=https://api-c.example.com\n  to:   bot=https://new.example.com, api=https://api-c.example.com\n") ||
		!strings.Contains(out, "Domains of fenix-compose: bot=https://new.example.com, api=https://api-c.example.com\n") {
		t.Fatalf("set: out=%q stderr=%q err=%v", out, diagnostic, err)
	}
	if compose := s.counts()["PATCH /api/v1/applications/app-3"]; compose != 1 {
		t.Fatalf("patches = %d", compose)
	}
	out, _, err = run(t, instance.URL, dir, "", "domain", "--format", "json")
	if err != nil || !strings.Contains(out, `"services":[{"service":"bot","url":"https://new.example.com","redirect":"www"},{"service":"api","url":"https://api-c.example.com","redirect":"www"}]`) {
		t.Fatalf("domain after set: out=%q err=%v", out, err)
	}
	out, _, err = run(t, instance.URL, dir, "", "status", "--format", "json")
	if err != nil || !strings.Contains(out, `"url":"https://new.example.com"`) {
		t.Fatalf("status after set: out=%q err=%v", out, err)
	}
	// Without --redirect, each service keeps the redirect it has: the server
	// stores the map as sent, so Coolship sends the current one again.
	out, _, err = run(t, instance.URL, dir, "", "domain", "set", "bot=third.example.com", "api=https://api-c.example.com", "--yes")
	if err != nil || !strings.Contains(out, "Domains of fenix-compose: bot=https://third.example.com, api=https://api-c.example.com\n") {
		t.Fatalf("set without redirect: out=%q err=%v", out, err)
	}
	out, _, err = run(t, instance.URL, dir, "", "domain", "--format", "json")
	if err != nil || !strings.Contains(out, `"services":[{"service":"bot","url":"https://third.example.com","redirect":"www"},{"service":"api","url":"https://api-c.example.com","redirect":"www"}]`) {
		t.Fatalf("domain after set without redirect: out=%q err=%v", out, err)
	}
	if compose := s.counts()["PATCH /api/v1/applications/app-3"]; compose != 2 {
		t.Fatalf("patches = %d", compose)
	}
	// A service URL with a port is applied and read back as the domain
	// without it, which the server keeps apart.
	out, _, err = run(t, instance.URL, dir, "", "domain", "set", "bot=https://third.example.com:3000", "api=https://api-c.example.com", "--yes")
	if err != nil || !strings.Contains(out, "Domains of fenix-compose: bot=https://third.example.com:3000, api=https://api-c.example.com\n") {
		t.Fatalf("set with port: out=%q err=%v", out, err)
	}
	out, _, err = run(t, instance.URL, dir, "", "domain")
	if err != nil || out != "bot  https://third.example.com\napi  https://api-c.example.com\n" {
		t.Fatalf("domain after port: out=%q err=%v", out, err)
	}
	if compose := s.counts()["PATCH /api/v1/applications/app-3"]; compose != 3 {
		t.Fatalf("patches = %d", compose)
	}
}

func TestLifecycleAgainstTheServer(t *testing.T) {
	row := func(uuid, status string) map[string]any {
		return map[string]any{"id": 1, "deployment_uuid": uuid, "pull_request_id": 0, "force_rebuild": false, "commit": "0cd7c4a692347804dbd076a4d7e11c847e085473",
			"status": status, "is_webhook": false, "is_api": true, "restart_only": false, "rollback": false, "server_name": "Master Ubuntu",
			"commit_message": "cool container", "logs": `[{"output":"secret build output","hidden":false}]`,
			"created_at": "2026-09-10T11:37:12.000000Z", "updated_at": "2026-09-10T11:37:37.000000Z", "finished_at": "2026-09-10T11:37:36.000000Z"}
	}
	running := row("d-run", "in_progress")
	running["finished_at"] = nil
	s := &server{deployment: []string{"in_progress", "finished"}, history: []map[string]any{running, row("d-old", "finished")}}
	instance := newServer(t, s)
	dir := projectDirectory(t)
	if _, _, err := run(t, instance.URL, dir, "", "link", "--project", "Personal", "--application", "fenix-bot"); err != nil {
		t.Fatalf("link: %v", err)
	}

	// History is typed and never carries the build log the server sent.
	out, _, err := run(t, instance.URL, dir, "", "deployments", "--format", "json")
	if err != nil {
		t.Fatalf("deployments: %v", err)
	}
	var history service.DeploymentsResult
	if err := json.Unmarshal([]byte(out), &history); err != nil || history.Total != 2 || len(history.Deployments) != 2 || history.Deployments[0].Status != "in_progress" || history.Deployments[1].FinishedAt == "" {
		t.Fatalf("deployments %s: %v", out, err)
	}
	if strings.Contains(out, "secret build output") || strings.Contains(out, "logs") {
		t.Fatalf("history output carries build logs: %s", out)
	}
	out, _, err = run(t, instance.URL, dir, "", "deployments", "-n", "1")
	if err != nil || !strings.Contains(out, "(1 of 2)") || !strings.Contains(out, "d-run") || strings.Contains(out, "d-old") {
		t.Fatalf("deployments -n 1: out=%q err=%v", out, err)
	}
	// status gains the last deployment from the same history.
	out, _, err = run(t, instance.URL, dir, "", "status")
	if err != nil || !strings.Contains(out, "Status: running:healthy\nURL: https://fenix.example.com\nLast deployment: d-run in_progress (0cd7c4a) ") {
		t.Fatalf("status: out=%q err=%v", out, err)
	}

	// stop asks, or needs --yes; then the status is polled until it leaves running.
	if _, _, err := run(t, instance.URL, dir, "", "stop"); !errors.Is(err, service.ErrInput) || s.counts()["POST /api/v1/applications/app-1/stop"] != 0 {
		t.Fatalf("noninteractive stop without --yes: %v", err)
	}
	out, diagnostic, err := run(t, instance.URL, dir, "", "stop", "--yes")
	if err != nil || !strings.Contains(out, "Status: exited:unhealthy") || !strings.Contains(diagnostic, "Application stopping request queued.") || !strings.Contains(diagnostic, "Application status: exited:unhealthy") {
		t.Fatalf("stop: out=%q stderr=%q err=%v", out, diagnostic, err)
	}
	out, _, err = run(t, instance.URL, dir, "", "status", "--format", "json")
	if err != nil || !strings.Contains(out, `"status":"exited:unhealthy"`) {
		t.Fatalf("status after stop: out=%q err=%v", out, err)
	}
	// A second stop finds the application already exited and sends nothing.
	if _, diagnostic, err := run(t, instance.URL, dir, "", "stop", "--yes"); err != nil || !strings.Contains(diagnostic, "already stopped (exited:unhealthy)") || s.counts()["POST /api/v1/applications/app-1/stop"] != 1 {
		t.Fatalf("stop when stopped: stderr=%q err=%v counts=%v", diagnostic, err, s.counts())
	}

	// start queues a deployment through the action and observes it like deploy.
	out, diagnostic, err = run(t, instance.URL, dir, "", "start", "--format", "json")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	var started service.DeployResult
	if err := json.Unmarshal([]byte(out), &started); err != nil || started.Action != "start" || started.DeploymentUUID != "deploy-1" || started.Status != "finished" {
		t.Fatalf("start result %s: %v", out, err)
	}
	if !strings.Contains(diagnostic, "Deployment deploy-1: in_progress") || !strings.Contains(diagnostic, "Deployment deploy-1: finished") {
		t.Fatalf("start progress: %q", diagnostic)
	}
	out, _, err = run(t, instance.URL, dir, "", "status")
	if err != nil || !strings.Contains(out, "Status: running:healthy") {
		t.Fatalf("status after start: out=%q err=%v", out, err)
	}
	// restart needs --yes noninteractively and returns the queued identity with --no-wait.
	if _, _, err := run(t, instance.URL, dir, "", "restart", "--no-wait"); !errors.Is(err, service.ErrInput) {
		t.Fatalf("noninteractive restart without --yes: %v", err)
	}
	out, _, err = run(t, instance.URL, dir, "", "restart", "--yes", "--no-wait", "--format", "json")
	if err != nil || !strings.Contains(out, `"action":"restart"`) || !strings.Contains(out, `"status":"queued"`) || !strings.Contains(out, `"url":"`+instance.URL+`/project/project-1/environment/env-1/application/app-1/deployment/deploy-1","url_kind":"deployment"`) {
		t.Fatalf("restart: out=%q err=%v", out, err)
	}

	// cancel finds the one running deployment, then refuses when none is left.
	if _, _, err := run(t, instance.URL, dir, "", "cancel"); !errors.Is(err, service.ErrInput) || s.counts()["POST /api/v1/deployments/d-run/cancel"] != 0 {
		t.Fatalf("noninteractive cancel without --yes: %v", err)
	}
	out, _, err = run(t, instance.URL, dir, "", "cancel", "--yes")
	if err != nil || !strings.Contains(out, "Deployment: d-run\n") || !strings.Contains(out, "Status: cancelled-by-user") {
		t.Fatalf("cancel: out=%q err=%v", out, err)
	}
	if _, _, err := run(t, instance.URL, dir, "", "cancel", "--yes"); !errors.Is(err, service.ErrInput) || !strings.Contains(err.Error(), "no deployment") {
		t.Fatalf("cancel with none running: %v", err)
	}
	// A named deployment that already ended is refused before any request.
	if _, _, err := run(t, instance.URL, dir, "", "cancel", "d-old", "--yes"); !errors.Is(err, service.ErrInput) || !strings.Contains(err.Error(), "is finished") {
		t.Fatalf("cancel finished: %v", err)
	}
	counts := s.counts()
	for endpoint, expected := range map[string]int{
		"POST /api/v1/applications/app-1/stop":    1,
		"POST /api/v1/applications/app-1/start":   1,
		"POST /api/v1/applications/app-1/restart": 1,
		"POST /api/v1/deployments/d-run/cancel":   1,
		"POST /api/v1/deploy":                     0,
	} {
		if counts[endpoint] != expected {
			t.Errorf("%s requested %d times, want %d", endpoint, counts[endpoint], expected)
		}
	}
}

// runWithFile executes a command with credentials taken from a Coolify CLI
// configuration file rather than the environment pair.
func runWithFile(t *testing.T, configPath, dir, in string, args ...string) (string, string, error) {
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
	root := cmd.NewRootCommand(app, ui.Streams{In: strings.NewReader(in), Out: &out, Err: &diagnostic}, "test-version")
	root.SetArgs(append([]string{"--cwd", dir, "--coolify-config", configPath}, args...))
	err := root.ExecuteContext(context.Background())
	return out.String(), diagnostic.String(), err
}

func TestLoginWritesAFileEveryCommandCanUse(t *testing.T) {
	s := &server{}
	instance := newServer(t, s)
	dir := projectDirectory(t)
	configPath := filepath.Join(t.TempDir(), "coolify", "config.json")
	out, _, err := runWithFile(t, configPath, dir, testToken+"\n", "login", "--url", instance.URL, "--name", "ci", "--token-stdin")
	if err != nil || !strings.Contains(out, "Logged in to ci") || !strings.Contains(out, "PelicanOS") || strings.Contains(out, testToken) {
		t.Fatalf("login: out=%q err=%v", out, err)
	}
	data, _ := os.ReadFile(configPath)
	if info, _ := os.Stat(configPath); info.Mode().Perm() != 0o600 || !strings.Contains(string(data), `"default": true`) {
		t.Fatalf("written file: mode=%o content=%s", info.Mode().Perm(), data)
	}
	// A wrong token is refused by the server and nothing is written for it.
	if _, _, err := runWithFile(t, configPath, dir, "wrong\n", "login", "--url", instance.URL, "--name", "bad", "--token-stdin"); err == nil {
		t.Fatal("wrong token accepted")
	}
	if data, _ := os.ReadFile(configPath); strings.Contains(string(data), `"bad"`) {
		t.Fatal("rejected context was written")
	}
	// The same URL and token under another name is a duplicate, refused with
	// its code before the server is asked about the token.
	_, _, err = runWithFile(t, configPath, dir, testToken+"\n", "login", "--url", instance.URL+"/", "--name", "twin", "--token-stdin")
	if found, ok := problem.Classify(err); !ok || found.Code != problem.CodeAlreadySaved || found.Context != "ci" || ui.ExitCode(err) != 2 {
		t.Fatalf("duplicate: %v %+v", err, found)
	}
	// A URL where something other than Coolify answers fails its health check.
	elsewhere := httptest.NewServer(http.NotFoundHandler())
	defer elsewhere.Close()
	_, _, err = runWithFile(t, configPath, dir, testToken+"\n", "login", "--url", elsewhere.URL, "--name", "other", "--token-stdin")
	if found, ok := problem.Classify(err); !ok || found.Code != problem.CodeNotCoolify || ui.ExitCode(err) != 1 {
		t.Fatalf("not coolify: %v %+v", err, found)
	}
	if data, _ := os.ReadFile(configPath); strings.Contains(string(data), `"twin"`) || strings.Contains(string(data), `"other"`) {
		t.Fatalf("refused logins were written: %s", data)
	}
	if _, _, err := runWithFile(t, configPath, dir, "", "link", "--project", "Personal", "--application", "fenix-bot"); err != nil {
		t.Fatalf("link with the saved context: %v", err)
	}
	out, _, err = runWithFile(t, configPath, dir, "", "doctor")
	if err != nil || !strings.Contains(out, "[ok]   Context: ci at "+instance.URL) {
		t.Fatalf("doctor: out=%q err=%v", out, err)
	}
	if _, _, err := runWithFile(t, configPath, dir, "", "logout", "ci"); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if _, _, err := runWithFile(t, configPath, dir, "", "status"); !errors.Is(err, service.ErrInput) {
		t.Fatalf("status after logout should fail on credentials: %v", err)
	}
}

// linkedDirectory writes a binding directly, so a flow can start from a
// linked project without a server that answers link.
func linkedDirectory(t *testing.T) string {
	t.Helper()
	dir := projectDirectory(t)
	data, err := config.Marshal(config.Config{Version: 1, Project: config.Binding{Project: "Personal", Environment: "production", Application: "fenix-bot", Root: "."}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "coolship.toml"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestRejectedTokensAndRedirectsExplainThemselvesOnEveryCommand(t *testing.T) {
	for _, test := range []struct {
		status int
		code   string
		hint   string
	}{
		{http.StatusUnauthorized, "unauthorized", "Run coolship login"},
		{http.StatusForbidden, "forbidden", "lacks a required ability"},
		{http.StatusMovedPermanently, "redirect", "does not follow redirects"},
	} {
		t.Run(fmt.Sprint(test.status), func(t *testing.T) {
			refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if test.status/100 == 3 {
					w.Header().Set("Location", "https://elsewhere.example.com/")
				}
				w.WriteHeader(test.status)
				fmt.Fprint(w, `{"message":"private-detail"}`)
			}))
			defer refusing.Close()
			dir := linkedDirectory(t)
			for _, args := range [][]string{{"status"}, {"deploy"}, {"env", "pull"}, {"link", "--project", "Personal", "--application", "fenix-bot", "--replace"}} {
				out, _, err := run(t, refusing.URL, dir, "", args...)
				if err == nil || ui.ExitCode(err) != 1 || out != "" {
					t.Fatalf("%v: out=%q err=%v code=%d", args, out, err, ui.ExitCode(err))
				}
				var diagnostic bytes.Buffer
				if err := ui.PrintError(ui.Streams{Err: &diagnostic}, err); err != nil {
					t.Fatal(err)
				}
				text := diagnostic.String()
				if !strings.HasPrefix(text, "Error ["+test.code+"]: ") || !strings.Contains(text, fmt.Sprintf("HTTP %d", test.status)) ||
					strings.Count(text, test.hint) != 1 || !strings.Contains(text, "\nDocs: https://") {
					t.Fatalf("%v: %q", args, text)
				}
				// The error, its hint, and its documentation link.
				if strings.Contains(text, "private-detail") || strings.Contains(text, testToken) || strings.Count(text, "\n") != 3 {
					t.Fatalf("%v leaks or spans lines: %q", args, text)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, ".env")); !os.IsNotExist(err) {
				t.Errorf("failed pull wrote a file: %v", err)
			}
		})
	}
}

func TestLogsOfAStoppedApplicationSayWhy(t *testing.T) {
	s := &server{status: "exited:unhealthy", notRunning: true}
	instance := newServer(t, s)
	dir := linkedDirectory(t)
	for _, args := range [][]string{{"logs"}, {"logs", "--follow"}, {"logs", "--format", "json"}} {
		out, _, err := run(t, instance.URL, dir, "", args...)
		if err == nil || ui.ExitCode(err) != 1 || strings.Contains(out, `"type":"logs"`) || strings.Contains(out, "\n\n") {
			t.Fatalf("%v: out=%q err=%v", args, out, err)
		}
		if !strings.Contains(err.Error(), "application is not running (status exited:unhealthy)") || strings.Contains(err.Error(), "400") {
			t.Fatalf("%v: %v", args, err)
		}
	}
	// A container that goes away mid-follow is reported with the status read
	// then, not the running one seen when the follow started.
	s = &server{stopAfter: 1, logs: []string{"2026-09-09T10:00:00Z hello\n"}}
	instance = newServer(t, s)
	out, _, err := run(t, instance.URL, dir, "", "logs", "--follow")
	if err == nil || ui.ExitCode(err) != 1 || !strings.Contains(out, "hello") {
		t.Fatalf("follow past a stop: out=%q err=%v", out, err)
	}
	if !strings.Contains(err.Error(), "application is not running (status exited:unhealthy)") || strings.Contains(err.Error(), "running:healthy") {
		t.Fatalf("follow past a stop: %v", err)
	}
	// Out-of-range --lines fails before any request.
	before := s.counts()["GET /api/v1/applications/app-1/logs"]
	if _, _, err := run(t, instance.URL, dir, "", "logs", "-n", "10001"); !errors.Is(err, service.ErrInput) {
		t.Fatalf("10001 lines: %v", err)
	}
	if after := s.counts()["GET /api/v1/applications/app-1/logs"]; after != before {
		t.Fatalf("out-of-range lines reached the server: %d -> %d", before, after)
	}
}

func TestLinkUsesTheSavedDefaultInstanceWithoutAsking(t *testing.T) {
	s := &server{}
	instance := newServer(t, s)
	// A closed port for the other instance: reaching it is the failure to detect.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://" + listener.Addr().String()
	listener.Close()
	configPath := filepath.Join(t.TempDir(), "config.json")
	write := func(defaultName string) {
		t.Helper()
		var instances []map[string]any
		for name, url := range map[string]string{"other": closed, "lab": instance.URL} {
			token := "synthetic-other-token"
			if name == "lab" {
				token = testToken
			}
			instances = append(instances, map[string]any{"name": name, "fqdn": url, "token": token, "default": name == defaultName})
		}
		data, err := json.Marshal(map[string]any{"instances": instances})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(configPath, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("lab")
	dir := projectDirectory(t)
	out, _, err := runWithFile(t, configPath, dir, "", "link", "--project", "Personal", "--application", "fenix-bot", "--format", "json")
	if err != nil {
		t.Fatalf("link with a default: %v", err)
	}
	var result service.LinkResult
	if err := json.Unmarshal([]byte(out), &result); err != nil || result.Target.Instance != "lab" {
		t.Fatalf("link result %s: %v", out, err)
	}
	// --context still overrides the default.
	_, _, err = runWithFile(t, configPath, dir, "", "link", "--context", "other", "--project", "Personal", "--application", "fenix-bot", "--replace")
	if err == nil || !strings.Contains(err.Error(), "connection was refused") || strings.Contains(err.Error(), closed) {
		t.Fatalf("--context other: %v", err)
	}
	// Without a default, a noninteractive link must be told which instance.
	write("")
	if _, _, err := runWithFile(t, configPath, projectDirectory(t), "", "link", "--project", "Personal", "--application", "fenix-bot"); !errors.Is(err, service.ErrInput) || !strings.Contains(err.Error(), "--context") {
		t.Fatalf("no default: %v", err)
	}
}
