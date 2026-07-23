package parser

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chigaji/kubernetes-cli/pkg/diagnostic"
	"github.com/chigaji/kubernetes-cli/pkg/ir"
)

func TestParse_NormalizesComposeProject(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	writeTestFile(t, directory, ".env", "TAG=from-dot-env\n")
	writeTestFile(t, directory, "app.env", "LOG_LEVEL=info\nAPI_TOKEN=from-file\n")
	writeTestFile(t, directory, "app.conf", "listen=80\n")
	writeTestFile(t, directory, "secret.txt", "never-print-this\n")
	composePath := writeTestFile(t, directory, "compose.yaml", `
name: demo
services:
  web:
    image: "example/web:${TAG:-latest}"
    entrypoint: ["/app/server"]
    command: ["--listen", ":80"]
    working_dir: /app
    env_file:
      - app.env
    environment:
      API_TOKEN: "${API_TOKEN:?API token is required}"
      PUBLIC_URL: https://example.test
      FROM_PROCESS:
    ports:
      - "127.0.0.1:8080:80"
    expose:
      - 9090
    volumes:
      - data:/var/lib/app:ro
    configs:
      - source: app-config
        target: /etc/app.conf
    secrets:
      - app-secret
    depends_on:
      db:
        condition: service_healthy
    healthcheck:
      test: ["CMD", "/app/health"]
      interval: 10s
      timeout: 2s
      retries: 4
    deploy:
      replicas: 2
      resources:
        limits:
          cpus: "1.5"
          memory: 512Mi
    user: "1000:1000"
    read_only: true
    labels:
      kubernetes-cli.io/expose: "true"
      kubernetes-cli.io/ingress-port: "80"
      kubernetes-cli.io/secret-keys: API_TOKEN
  db:
    image: postgres:16
    expose: [5432]
volumes:
  data: {}
configs:
  app-config:
    file: app.conf
secrets:
  app-secret:
    file: secret.txt
`)

	result, err := New().Parse(context.Background(), composePath, Options{ProcessEnv: map[string]string{
		"TAG": "from-process", "API_TOKEN": "process-secret", "FROM_PROCESS": "set",
	}})
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	project := result.Project
	if project.Name != "demo" || len(project.Services) != 2 {
		t.Fatalf("project = %#v", project)
	}
	web := project.Services[0]
	if web.Name != "web" || web.Image != "example/web:from-process" {
		t.Fatalf("web identity = %q %q", web.Name, web.Image)
	}
	if web.Replicas != 2 || !web.ReplicasExplicit {
		t.Fatalf("web replicas = %d, explicit = %t", web.Replicas, web.ReplicasExplicit)
	}
	if len(web.Ports) != 2 || web.Ports[0].ContainerPort != 80 || web.Ports[1].ContainerPort != 9090 || !web.Ports[1].InternalOnly {
		t.Fatalf("web ports = %#v", web.Ports)
	}
	if !web.Exposure.Ingress || web.Exposure.IngressPort != "80" {
		t.Fatalf("web exposure = %#v", web.Exposure)
	}
	if len(web.Mounts) != 1 || web.Mounts[0].VolumeName != "data" || !web.Mounts[0].ReadOnly {
		t.Fatalf("web mounts = %#v", web.Mounts)
	}
	if web.HealthCheck == nil || web.HealthCheck.Retries != 4 || len(web.HealthCheck.Command) != 1 {
		t.Fatalf("web health check = %#v", web.HealthCheck)
	}
	if web.Security.RunAsUser == nil || *web.Security.RunAsUser != 1000 || web.Security.FSGroup == nil || *web.Security.FSGroup != 1000 {
		t.Fatalf("web security = %#v", web.Security)
	}
	if web.Resources.CPULimit != "1.5" || web.Resources.MemoryLimit != "512Mi" {
		t.Fatalf("web resources = %#v", web.Resources)
	}
	assertEnvironment(t, web.Environment, "LOG_LEVEL", "info", false, ir.ValueFromEnvFile)
	assertEnvironment(t, web.Environment, "API_TOKEN", "process-secret", true, ir.ValueFromEnvironment)
	assertEnvironment(t, web.Environment, "FROM_PROCESS", "set", false, ir.ValueFromEnvironment)
	if len(project.Configs) != 1 || string(project.Configs[0].Content) != "listen=80\n" {
		t.Fatalf("configs = %#v", project.Configs)
	}
	if len(project.Secrets) != 1 || string(project.Secrets[0].Content) != "never-print-this\n" {
		t.Fatalf("secrets metadata/content mismatch")
	}
	if !hasDiagnostic(result.Diagnostics, "COMPOSE_HOST_PORT_PARTIAL") {
		t.Fatalf("diagnostics = %#v, want host-port warning", result.Diagnostics)
	}
	for _, item := range result.Diagnostics {
		if strings.Contains(item.Message, "process-secret") || strings.Contains(item.Message, "never-print-this") {
			t.Fatalf("diagnostic leaked a secret: %#v", item)
		}
	}
}

func TestParse_WarnsAndSkipsUnsupportedBuildOnlyService(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	composePath := writeTestFile(t, directory, "compose.yaml", `
services:
  builder:
    build: .
    privileged: true
  web:
    image: nginx:latest
    container_name: fixed-name
    mystery_field: value
`)

	result, err := New().Parse(context.Background(), composePath, Options{ProcessEnv: map[string]string{}})
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(result.Project.Services) != 1 || result.Project.Services[0].Name != "web" {
		t.Fatalf("services = %#v, want only web", result.Project.Services)
	}
	for _, code := range []string{"COMPOSE_FIELD_UNSUPPORTED", "COMPOSE_SERVICE_SKIPPED", "COMPOSE_FIELD_UNKNOWN"} {
		if !hasDiagnostic(result.Diagnostics, code) {
			t.Fatalf("diagnostics = %#v, want %s", result.Diagnostics, code)
		}
	}
}

func TestParse_ResolvesComposeExtensionAnchorsAndMergeKeys(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	composePath := writeTestFile(t, directory, "compose.yaml", `
x-service: &service-defaults
  image: example/base:latest
  environment: &default-environment
    LOG_LEVEL: info
    SHARED: base
services:
  web:
    <<: *service-defaults
    environment:
      <<: *default-environment
      SHARED: overridden
    ports: [8080]
`)

	result, err := New().Parse(context.Background(), composePath, Options{ProcessEnv: map[string]string{}})
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(result.Project.Services) != 1 {
		t.Fatalf("services = %#v", result.Project.Services)
	}
	web := result.Project.Services[0]
	if web.Image != "example/base:latest" {
		t.Fatalf("web image = %q", web.Image)
	}
	assertEnvironment(t, web.Environment, "LOG_LEVEL", "info", false, ir.ValueFromEnvironment)
	assertEnvironment(t, web.Environment, "SHARED", "overridden", false, ir.ValueFromEnvironment)
	if hasDiagnostic(result.Diagnostics, "COMPOSE_FIELD_UNKNOWN") {
		t.Fatalf("Compose x- extension generated unknown-field warning: %#v", result.Diagnostics)
	}
}

func TestParse_RejectsDuplicateYAMLFields(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	composePath := writeTestFile(t, directory, "compose.yaml", `
services:
  web:
    image: nginx:1
    image: nginx:2
`)

	_, err := New().Parse(context.Background(), composePath, Options{ProcessEnv: map[string]string{}})
	var validation *ValidationError
	if !errors.As(err, &validation) || !hasFieldError(validation.Errors, "services.web.image") {
		t.Fatalf("Parse() error = %v, want duplicate image field validation error", err)
	}
}

func TestParse_ValidatesCrossReferences(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	composePath := writeTestFile(t, directory, "compose.yaml", `
services:
  web:
    image: nginx:latest
    depends_on: [missing]
    volumes: [missing-data:/data]
    configs: [missing-config]
    secrets: [missing-secret]
`)

	_, err := New().Parse(context.Background(), composePath, Options{ProcessEnv: map[string]string{}})
	var validation *ValidationError
	if !errors.As(err, &validation) || len(validation.Errors) != 4 {
		t.Fatalf("Parse() error = %v, want four cross-reference errors", err)
	}
}

func TestParse_WarnsAboutDependencyCycles(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	composePath := writeTestFile(t, directory, "compose.yaml", `
services:
  web:
    image: nginx:latest
    depends_on: [api]
  api:
    image: example/api:latest
    depends_on: [web]
`)

	result, err := New().Parse(context.Background(), composePath, Options{ProcessEnv: map[string]string{}})
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if !hasDiagnostic(result.Diagnostics, "COMPOSE_DEPENDENCY_CYCLE") {
		t.Fatalf("diagnostics = %#v, want dependency-cycle warning", result.Diagnostics)
	}
}

func TestParse_AppliesNumericSecurityDirectiveLabels(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	composePath := writeTestFile(t, directory, "compose.yaml", `
services:
  web:
    image: nginx:latest
    user: "1000:1000"
    labels:
      kubernetes-cli.io/run-as-user: "2000"
      kubernetes-cli.io/run-as-group: "3000"
      kubernetes-cli.io/fs-group: "4000"
      kubernetes-cli.io/fs-group-change-policy: OnRootMismatch
`)

	result, err := New().Parse(context.Background(), composePath, Options{ProcessEnv: map[string]string{}})
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	security := result.Project.Services[0].Security
	if security.RunAsUser == nil || *security.RunAsUser != 2000 || security.RunAsGroup == nil || *security.RunAsGroup != 3000 || security.FSGroup == nil || *security.FSGroup != 4000 {
		t.Fatalf("security directives = %#v", security)
	}
	if security.FSGroupChangePolicy != "OnRootMismatch" {
		t.Fatalf("FSGroupChangePolicy = %q", security.FSGroupChangePolicy)
	}
}

func TestParse_ReturnsAllFieldValidationErrors(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	composePath := writeTestFile(t, directory, "compose.yaml", `
services:
  broken:
    image: ""
    ports: [70000]
    environment:
      BAD-NAME: value
    deploy:
      replicas: -1
`)

	_, err := New().Parse(context.Background(), composePath, Options{ProcessEnv: map[string]string{}})
	var validation *ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("Parse() error = %v, want ValidationError", err)
	}
	if len(validation.Errors) < 4 {
		t.Fatalf("validation errors = %#v, want at least four field errors", validation.Errors)
	}
	for _, field := range []string{"services.broken.image", "services.broken.ports[0]", "services.broken.environment.BAD-NAME", "services.broken.deploy.replicas"} {
		if !hasFieldError(validation.Errors, field) {
			t.Fatalf("validation errors = %#v, missing %s", validation.Errors, field)
		}
	}
}

func TestParse_ReportsInterpolationLocation(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	composePath := writeTestFile(t, directory, "compose.yaml", `
services:
  web:
    image: "example:${MISSING:?set MISSING}"
`)

	_, err := New().Parse(context.Background(), composePath, Options{ProcessEnv: map[string]string{}})
	var validation *ValidationError
	if !errors.As(err, &validation) || len(validation.Errors) != 1 {
		t.Fatalf("Parse() error = %v, want one ValidationError", err)
	}
	field := validation.Errors[0]
	if field.FieldPath != "services.web.image" || field.Line == 0 || !strings.Contains(field.Message, "set MISSING") {
		t.Fatalf("field error = %#v", field)
	}
}

func TestParse_HonorsCancelledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := New().Parse(ctx, "unused.yaml", Options{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Parse() error = %v, want context.Canceled", err)
	}
}

func writeTestFile(t *testing.T, directory, name, content string) string {
	t.Helper()
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write fixture %s: %v", name, err)
	}
	return path
}

func assertEnvironment(t *testing.T, variables []ir.EnvironmentVariable, name, value string, sensitive bool, source ir.ValueSource) {
	t.Helper()
	for _, variable := range variables {
		if variable.Name == name {
			if variable.Value != value || variable.Sensitive != sensitive || variable.SourceKind != source {
				t.Fatalf("environment %s = %#v", name, variable)
			}
			return
		}
	}
	t.Fatalf("environment %s not found in %#v", name, variables)
}

func hasDiagnostic(diagnostics []diagnostic.Diagnostic, code string) bool {
	for _, item := range diagnostics {
		if item.Code == code {
			return true
		}
	}
	return false
}

func hasFieldError(fieldErrors []FieldError, field string) bool {
	for _, item := range fieldErrors {
		if item.FieldPath == field {
			return true
		}
	}
	return false
}
