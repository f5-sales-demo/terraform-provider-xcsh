// Copyright (c) 2026 Robin Mordasiewicz. MIT License.

package main_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const repositoryRunnerLabel = "terraform-provider-xcsh"
const repositoryRunnerExpression = "${{ github.event.repository.name }}"
const providerComputeRunnerLabel = "terraform-provider-xcsh-compute"
const providerCandidateRunnerExpression = "${{ needs.validate.outputs.runner_label }}"
const providerComputeRunnerExpression = "${{ github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name != github.repository && 'ubuntu-latest' || 'terraform-provider-xcsh-compute' }}"
const providerShellRunnerExpression = "${{ github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name != github.repository && 'ubuntu-latest' || 'managed-socketless' }}"
const sharedSocketlessRunnerExpression = "${{ github.repository == 'f5-sales-demo/xcsh' && 'xcsh-socketless' || 'managed-socketless' }}"
const sharedHostedLinkedIssueRunnerExpression = "${{ github.repository == 'f5-sales-demo/xcsh' && 'ubuntu-latest' || 'managed-socketless' }}"
const sharedAutoMergeTokenRunnerExpression = "${{ github.repository == 'f5-sales-demo/xcsh' && 'xcsh-socketless' || contains(fromJSON('[\"f5-sales-demo/docs-builder\",\"f5-sales-demo/docs-icons\",\"f5-sales-demo/docs-theme\",\"f5-sales-demo/f5-sales-demo.github.io\",\"f5-sales-demo/i18n-core\",\"f5-sales-demo/starlight-llms-txt\"]'), github.repository) && 'docs-socketless' || 'managed-socketless' }}"
const docsSocketlessRunnerExpression = "${{ github.repository == 'f5-sales-demo/docs-icons' && 'docs-socketless' || 'managed-socketless' }}"

var releaseChainHostedRunnerPattern = regexp.MustCompile(`^\$\{\{ \(github\.repository == 'f5-sales-demo/api-specs-enriched' \|\| github\.repository == 'f5-sales-demo/marketplace' \|\| github\.repository == 'f5-sales-demo/[a-z0-9-]+' \|\| github\.repository == 'f5-sales-demo/terraform-provider-xcsh'\) && 'ubuntu-latest' \|\| \(github\.repository == 'f5-sales-demo/docs-icons' && 'docs-socketless' \|\| 'managed-socketless'\) \}\}$`)

var canonicalManagedSocketlessRunsOn = []string{
	"managed-socketless",
}

var canonicalGitHubHostedRunsOn = []string{
	"ubuntu-latest",
}

var canonicalLegacySelfHostedRunsOn = []string{
	"self-hosted", "Linux", "X64", repositoryRunnerLabel, "ubuntu-24.04",
}

type jobContract struct {
	workflow    string
	job         string
	runsOn      []string
	environment string
	permissions map[string]string
	triggers    []string
	jobIf       *string
	secrets     []string
}

func strptr(value string) *string { return &value }

func TestTerraformToolchainPinnedToLatestStable(t *testing.T) {
	const expected = "1.16.3"
	versionBytes, err := os.ReadFile(filepath.Join("..", ".terraform-version"))
	if err != nil {
		t.Fatalf("read Terraform version pin: %v", err)
	}
	if actual := strings.TrimSpace(string(versionBytes)); actual != expected {
		t.Fatalf("Terraform version pin = %q, want latest stable %q", actual, expected)
	}

	workflows, err := filepath.Glob(filepath.Join("..", ".github", "workflows", "*.yml"))
	if err != nil {
		t.Fatalf("list workflows: %v", err)
	}
	for _, workflowPath := range workflows {
		content, readErr := os.ReadFile(workflowPath)
		if readErr != nil {
			t.Fatalf("read %s: %v", filepath.Base(workflowPath), readErr)
		}
		workflow := string(content)
		if !strings.Contains(workflow, "hashicorp/setup-terraform@") {
			continue
		}
		for _, line := range strings.Split(workflow, "\n") {
			if strings.Contains(line, "terraform_version:") && !strings.Contains(line, "terraform_version: "+expected) {
				t.Errorf("%s has a Terraform setup pin inconsistent with %s: %s", filepath.Base(workflowPath), expected, strings.TrimSpace(line))
			}
		}
	}
}

func TestOnMergeRegenerationSubjectBindsSquashPRNumber(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "on-merge.yml"))
	if err != nil {
		t.Fatalf("read on-merge workflow: %v", err)
	}
	workflow := string(content)
	required := []string{
		`REGENERATION_TITLE="chore: auto-regenerate provider and documentation"`,
		`--arg message "$MESSAGE"`,
		`--arg title "$REGENERATION_TITLE"`,
		`.title == $title and`,
		`$message == $title or`,
		`$message == ($title + " (#" + (.number | tostring) + ")")`,
	}
	for _, fragment := range required {
		if !strings.Contains(workflow, fragment) {
			t.Errorf("on-merge regeneration subject contract is missing %q", fragment)
		}
	}
	if strings.Contains(workflow, `--arg title "$MESSAGE"`) {
		t.Error("on-merge must not treat the squash merge subject as the bare PR title")
	}
}

func TestConstitutionValidatesSourceReceiptsWithoutBlockingLatestUpdates(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(content)
	if !strings.Contains(workflow, "run: scripts/validate-provider-delivery-state.sh") {
		t.Fatal("source receipts are not validated")
	}
	if strings.Contains(workflow, "Check Spec Version Freshness") {
		t.Fatal("recorded build version blocks updates")
	}
	if !strings.Contains(workflow, "Check for generated files") {
		t.Fatal("generated ownership check removed")
	}
}

func TestReleaseRecoveryPathClassifier(t *testing.T) {
	script := filepath.Join("..", "scripts", "is-release-recovery-only.sh")
	cases := []struct {
		name    string
		paths   string
		allowed bool
	}{
		{
			name: "exact recovery implementation and infrastructure",
			paths: strings.Join([]string{
				".github/workflows/on-merge.yml",
				".github/workflows/ci.yml",
				"tools/validate_workflows_test.go",
				"tools/generate-all-schemas.go",
				"tools/pkg/codegen/generate.go",
				"tools/pkg/codegen/codegen_test.go",
				"tools/pkg/schema/scan.go",
				"tools/pkg/schema/scan_test.go",
				"internal/acctest/download_specs_action_test.go",
				"internal/acctest/release_integrity_test.go",
				"internal/acctest/generation_artifact_test.go",
				"internal/acctest/generation_artifact_roundtrip_test.go",
				"internal/acctest/parallel_build_aggregate_test.go",
				"tools/performance_fork_isolation_test.go",
				"scripts/generate-provider-docs.sh",
				"scripts/verify-tfplugindocs.sh",
				"tools/verify_tfplugindocs_test.go",
				"scripts/prepare-spec-delivery-receipt.sh",
				"scripts/validate-provider-delivery-state.sh",
				"scripts/is-pending-delivery-active.sh",
				"scripts/is-release-recovery-only.sh",
			}, "\n"),
			allowed: true,
		},
		{
			name: "SMSv2 release validator recovery",
			paths: strings.Join([]string{
				"scripts/validate-smsv2-release.py",
				"tests/test-smsv2-release-validator.sh",
			}, "\n"),
			allowed: true,
		},
		{
			name: "generator recovery",
			paths: strings.Join([]string{
				"tools/generate-all-schemas.go",
				"tools/pkg/codegen/generate.go",
				"tools/pkg/codegen/codegen_test.go",
				"tools/pkg/schema/scan.go",
				"tools/pkg/schema/scan_test.go",
			}, "\n"),
			allowed: true,
		},
		{name: "empty", paths: "", allowed: false},
		{name: "substantive", paths: "internal/provider/provider.go\n", allowed: false},
		{name: "unlisted codegen file", paths: "tools/pkg/codegen/unrelated.go\n", allowed: false},
		{name: "unlisted schema file", paths: "tools/pkg/schema/unrelated.go\n", allowed: false},
		{
			name:    "mixed substantive",
			paths:   "tools/pkg/codegen/generate.go\ninternal/provider/provider.go\n",
			allowed: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(script)
			cmd.Stdin = strings.NewReader(tc.paths)
			err := cmd.Run()
			if (err == nil) != tc.allowed {
				t.Fatalf("allowed=%v, error=%v", tc.allowed, err)
			}
		})
	}
}

func TestOnMergeGeneratorStateClassifier(t *testing.T) {
	workflowBytes, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "on-merge.yml"))
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(workflowBytes)
	for _, fragment := range []string{
		`recovery-infrastructure-only: ${{ steps.changes.outputs.recovery_infrastructure_only }}`,
		`scripts/is-release-recovery-only.sh`,
		`RECOVERY_INFRASTRUCTURE_ONLY: ${{ needs.detect-changes.outputs.recovery-infrastructure-only }}`,
		`elif [ "$RECOVERY_INFRASTRUCTURE_ONLY" != "true" ]; then`,
	} {
		if !strings.Contains(workflow, fragment) {
			t.Errorf("on-merge recovery release classifier is missing %q", fragment)
		}
	}
}

func TestOnMergeDryRunSummaryReceivesDispatchMode(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "on-merge.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string            `yaml:"name"`
				Env  map[string]string `yaml:"env"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(content, &workflow); err != nil {
		t.Fatal(err)
	}
	for _, step := range workflow.Jobs["summary"].Steps {
		if step.Name == "Print summary" {
			if got := step.Env["DRY_RUN"]; got != "${{ inputs.dry-run || false }}" {
				t.Fatalf("summary dry-run binding = %q", got)
			}
			return
		}
	}
	t.Fatal("workflow summary step is missing")
}

func TestOnMergePendingRecoveryPrecedesMetadataOnlySkip(t *testing.T) {
	workflowBytes, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "on-merge.yml"))
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(workflowBytes)
	recoveryAwareMetadataGuard := `elif [[ "$DELIVERY_METADATA_ONLY" == "true" && "$PENDING_DELIVERY" != "true" ]]; then`
	if !strings.Contains(workflow, recoveryAwareMetadataGuard) {
		t.Errorf("pending recovery must bypass the metadata-only skip; missing %q", recoveryAwareMetadataGuard)
	}
}

func TestPendingDeliveryActiveClassifier(t *testing.T) {
	script := filepath.Join("..", "scripts", "is-pending-delivery-active.sh")
	tempDir := t.TempDir()
	pending := filepath.Join(tempDir, "spec-pending-delivery.json")

	run := func(changedPaths, resume string) error {
		cmd := exec.Command(script, pending, resume)
		cmd.Stdin = strings.NewReader(changedPaths)
		return cmd.Run()
	}

	if err := run(pending+"\n", "false"); err == nil {
		t.Fatal("deleted pending-delivery path must not resume generation")
	}
	if err := os.WriteFile(pending, []byte("{}\n"), 0o600); err != nil {
		t.Fatalf("create pending delivery: %v", err)
	}
	if err := run("", "false"); err != nil {
		t.Fatalf("extant unchanged pending delivery must resume generation: %v", err)
	}
	if err := run(pending+"\n", "false"); err != nil {
		t.Fatalf("extant changed pending delivery must resume generation: %v", err)
	}
	if err := os.Remove(pending); err != nil {
		t.Fatalf("remove pending delivery: %v", err)
	}
	if err := run("", "true"); err != nil {
		t.Fatalf("explicit pending recovery must resume generation: %v", err)
	}
	if err := run("", "invalid"); err == nil {
		t.Fatal("invalid resume-pending value must fail closed")
	}
}

func TestProviderDocsGenerationBoundsCompilerMemory(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", "scripts", "generate-provider-docs.sh"))
	if err != nil {
		t.Fatalf("read provider docs generator: %v", err)
	}
	script := string(content)
	for _, fragment := range []string{
		`export GOFLAGS="${GOFLAGS:--p=1}"`,
		`export GOMAXPROCS="${GOMAXPROCS:-2}"`,
		`export GOMEMLIMIT="${GOMEMLIMIT:-1200MiB}"`,
	} {
		if !strings.Contains(script, fragment) {
			t.Errorf("provider docs memory contract is missing %q", fragment)
		}
	}
}

func TestProviderRegenerationVerificationIsMemoryBounded(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "_generate-provider.yml"))
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(content)
	for _, fragment := range []string{
		"inputs.go-concurrency",
		"'16GiB'",
		`go build -p "$GO_PACKAGE_PARALLELISM"`,
		`go vet -p "$GO_PACKAGE_PARALLELISM"`,
		`go test -p "$GO_PACKAGE_PARALLELISM"`,
		"runner-profile --name provider-generation",
	} {
		if !strings.Contains(workflow, fragment) {
			t.Errorf("provider regeneration compute contract is missing %q", fragment)
		}
	}
	onMerge, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "on-merge.yml"))
	if err != nil {
		t.Fatal(err)
	}
	publisher := strings.Split(string(onMerge), "  # STEP 7:")[0]
	publisher = strings.Split(publisher, "  create-regeneration-pr:")[1]
	for _, forbidden := range []string{"go run tools/generate-all-schemas", "go build", "go vet", "generate-provider-docs"} {
		if strings.Contains(publisher, forbidden) {
			t.Errorf("write-capable publisher repeats generated work: %q", forbidden)
		}
	}
}

func TestBuildTestWorkflowBoundsCompilerMemory(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "_build-test.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Env   map[string]string `yaml:"env"`
			Steps []struct {
				Name string `yaml:"name"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(content, &workflow); err != nil {
		t.Fatal(err)
	}
	requiredJobs := map[string]string{
		"build": `go build -p "$GO_PACKAGE_PARALLELISM" -v ./...`,
		"vet":   `go vet -p "$GO_PACKAGE_PARALLELISM" ./...`,
		"race":  `go test -p "$GO_PACKAGE_PARALLELISM" -timeout=30m -v -race ./internal/... ./tools/...`,
	}
	for jobID, command := range requiredJobs {
		job := workflow.Jobs[jobID]
		for key, fragment := range map[string]string{
			"GOGC":       "20",
			"GOMEMLIMIT": "16GiB",
			"GOMAXPROCS": "inputs.go-concurrency",
		} {
			if got := job.Env[key]; !strings.Contains(got, fragment) {
				t.Errorf("%s job %s = %q, want fragment %q", jobID, key, got, fragment)
			}
		}
		if _, exists := job.Env["GOFLAGS"]; exists {
			t.Errorf("%s job must not serialize the independent test packages", jobID)
		}
		found := false
		for _, step := range job.Steps {
			if strings.Contains(step.Run, command) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s job is missing p4 command %q", jobID, command)
		}
	}
}

func TestManagedSocketlessJobsUseImageResidentGoTools(t *testing.T) {
	workflowDir := filepath.Join("..", ".github", "workflows")
	expectedImageJobs := map[string][]string{
		"_build-test.yml/build":           {`test "$(go env GOVERSION)" = go1.25.13`},
		"_build-test.yml/vet":             {`test "$(go env GOVERSION)" = go1.25.13`},
		"_build-test.yml/race":            {`test "$(go env GOVERSION)" = go1.25.13`},
		"_build-test.yml/lint":            {`test "$(go env GOVERSION)" = go1.25.13`},
		"_generate-docs.yml/generate":     {`test "$(go env GOVERSION)" = go1.25.13`, "bash scripts/verify-tfplugindocs.sh"},
		"_generate-provider.yml/generate": {`test "$(go env GOVERSION)" = go1.25.13`},
		"acc-tests.yml/real-api-tests":    {`test "$(go env GOVERSION)" = go1.25.13`},
		"ci.yml/validate-docs-generation": {`test "$(go env GOVERSION)" = go1.25.13`, "mod github.com/hashicorp/terraform-plugin-docs v0.25.0"},
		"ci.yml/validate-mock-fixtures":   {`test "$(go env GOVERSION)" = go1.25.13`},
		"discover-defaults.yml/discover":  {`test "$(go env GOVERSION)" = go1.25.13`},
		"_tag-release.yml/preflight":      {`test "$(go env GOVERSION)" = go1.25.13`, "mod github.com/hashicorp/terraform-plugin-docs v0.25.0"},
		"_tag-release.yml/publish":        {`test "$(go env GOVERSION)" = go1.25.13`},
		"security-audit.yml/govulncheck":  {`test "$(go env GOVERSION)" = go1.25.13`, "mod golang.org/x/vuln v1.6.0"},
	}
	entries, err := filepath.Glob(filepath.Join(workflowDir, "*.y*ml"))
	if err != nil {
		t.Fatal(err)
	}
	foundManagedJob := false
	for _, path := range entries {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var workflow workflowDocument
		if err := yaml.Unmarshal(content, &workflow); err != nil {
			t.Fatalf("parse %s: %v", filepath.Base(path), err)
		}
		for jobID, job := range workflow.Jobs {
			runsOn, _ := stringSlice(job["runs-on"])
			canonicalRunsOn := canonicalizeRunsOn(runsOn, &[]string{}, filepath.Base(path), jobID)
			if !slicesContain(canonicalRunsOn, "managed-socketless") &&
				!slicesContain(canonicalRunsOn, providerComputeRunnerLabel) {
				continue
			}
			foundManagedJob = true
			jobBytes, err := yaml.Marshal(job)
			if err != nil {
				t.Fatalf("marshal %s/%s: %v", filepath.Base(path), jobID, err)
			}
			jobText := string(jobBytes)
			jobKey := filepath.Base(path) + "/" + jobID
			if strings.Contains(jobText, "actions/setup-go@") &&
				!strings.Contains(jobText, "Set up Go for fork isolation") {
				t.Errorf("%s/%s downloads Go instead of using the immutable runner toolchain", filepath.Base(path), jobID)
			}
			for _, tool := range []string{"tfplugindocs", "govulncheck"} {
				forkInstall := strings.Contains(
					jobText,
					"Install "+tool+" for fork isolation",
				)
				if strings.Contains(jobText, "go install") &&
					strings.Contains(jobText, tool) && !forkInstall {
					t.Errorf("%s/%s installs image-resident %s at runtime", filepath.Base(path), jobID, tool)
				}
			}
			if fragments, ok := expectedImageJobs[jobKey]; ok {
				for _, fragment := range fragments {
					if !strings.Contains(jobText, fragment) {
						t.Errorf("%s does not verify immutable image contract %q", jobKey, fragment)
					}
				}
				delete(expectedImageJobs, jobKey)
			}
		}
	}
	if !foundManagedJob {
		t.Fatal("no managed-socketless jobs were inspected")
	}
	if len(expectedImageJobs) != 0 {
		t.Fatalf("immutable image jobs were not inspected: %v", expectedImageJobs)
	}
}

func TestGitHubHostedJobsPreserveGoSetup(t *testing.T) {
	hostedContracts := map[string][]string{
		"acc-tests.yml": {
			"runs-on: ubuntu-latest",
			"actions/setup-go@b7ad1dad31e06c5925ef5d2fc7ad053ef454303e",
			"go-version: '1.25.13'",
		},
		"_generate-docs.yml": {
			providerComputeRunnerExpression,
			"actions/setup-go@",
			"go install github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs@v0.25.0",
		},
		"_generate-provider.yml": {
			providerComputeRunnerExpression,
			"actions/setup-go@",
		},
	}
	for filename, fragments := range hostedContracts {
		content, err := os.ReadFile(filepath.Join("..", ".github", "workflows", filename))
		if err != nil {
			t.Fatalf("read %s: %v", filename, err)
		}
		for _, fragment := range fragments {
			if !strings.Contains(string(content), fragment) {
				t.Errorf("%s no longer preserves hosted-runner contract %q", filename, fragment)
			}
		}
	}
}

func TestReleaseJobsUseManagedSocketlessARC(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "_tag-release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow workflowDocument
	if err := yaml.Unmarshal(content, &workflow); err != nil {
		t.Fatal(err)
	}
	for _, jobID := range []string{"preflight", "tag", "publish"} {
		job, ok := workflow.Jobs[jobID]
		if !ok {
			t.Fatalf("missing release job %s", jobID)
		}
		runsOn, err := stringSlice(job["runs-on"])
		if err != nil || !reflect.DeepEqual(runsOn, canonicalManagedSocketlessRunsOn) {
			t.Errorf("%s runs-on = %v, want %v", jobID, runsOn, canonicalManagedSocketlessRunsOn)
		}
	}
}

func TestTerraformDocumentationSnapshotFollowsSealedProviderRelease(t *testing.T) {
	root := filepath.Join("..", ".github", "workflows")
	releaseBytes, err := os.ReadFile(filepath.Join(root, "_tag-release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var release workflowDocument
	if err := yaml.Unmarshal(releaseBytes, &release); err != nil {
		t.Fatal(err)
	}
	job, ok := release.Jobs["documentation"]
	if !ok {
		t.Fatal("release transaction lacks documentation publication")
	}
	needs, ok := job["needs"].([]any)
	if !ok || !reflect.DeepEqual(needs, []any{"tag", "publish"}) {
		t.Errorf("documentation dependencies = %v", job["needs"])
	}
	if job["uses"] != "./.github/workflows/terraform-docs-snapshot.yml" {
		t.Errorf("documentation job uses %v", job["uses"])
	}
	permissions, ok := job["permissions"].(map[string]any)
	if !ok || permissions["contents"] != "write" {
		t.Error("documentation job lacks contents: write")
	}
	inputs, ok := job["with"].(map[string]any)
	if !ok || inputs["provider_tag"] != "${{ needs.tag.outputs.new_tag }}" {
		t.Error("documentation job does not use the exact released tag")
	}
	secrets, ok := job["secrets"].(map[string]any)
	if !ok || secrets["REPO_SYNC_TOKEN"] != "${{ secrets.repository-administration-token }}" {
		t.Error("documentation job does not pass the immutable-policy read token")
	}

	snapshotBytes, err := os.ReadFile(filepath.Join(root, "terraform-docs-snapshot.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var snapshot workflowDocument
	if err := yaml.Unmarshal(snapshotBytes, &snapshot); err != nil {
		t.Fatal(err)
	}
	var triggers map[string]any
	if err := snapshot.On.Decode(&triggers); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"workflow_call", "workflow_dispatch", "schedule"} {
		if _, ok := triggers[name]; !ok {
			t.Errorf("documentation snapshot lacks %s trigger", name)
		}
	}
	called, ok := triggers["workflow_call"].(map[string]any)
	if !ok {
		t.Fatal("documentation workflow_call is malformed")
	}
	calledInputs, ok := called["inputs"].(map[string]any)
	if !ok {
		t.Fatal("documentation workflow_call inputs are missing")
	}
	providerTag, ok := calledInputs["provider_tag"].(map[string]any)
	if !ok || providerTag["required"] != true {
		t.Error("documentation workflow_call does not require the provider tag")
	}
	calledSecrets, ok := called["secrets"].(map[string]any)
	if !ok || calledSecrets["REPO_SYNC_TOKEN"] == nil {
		t.Error("documentation workflow_call lacks the policy-read secret")
	}
	publish := snapshot.Jobs["publish"]
	if publish["environment"] != "terraform-documentation-publication" {
		t.Error("documentation publication bypasses its environment")
	}
	steps, ok := publish["steps"].([]any)
	if !ok {
		t.Fatal("documentation publisher has no steps")
	}
	found := false
	for _, value := range steps {
		step, ok := value.(map[string]any)
		if !ok || step["name"] != "Publish canonical snapshot without rebuilding schemas" {
			continue
		}
		found = true
		env, ok := step["env"].(map[string]any)
		if !ok || env["GH_TOKEN"] != "${{ secrets.REPO_SYNC_TOKEN }}" {
			t.Error("documentation publisher does not use the passed release credential")
		}
	}
	if !found {
		t.Fatal("documentation publish step is missing")
	}
}

func TestAcceptanceHostedJobsPinGoToolchain(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "acc-tests.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow workflowDocument
	if err := yaml.Unmarshal(content, &workflow); err != nil {
		t.Fatal(err)
	}

	const setupGo = "actions/setup-go@b7ad1dad31e06c5925ef5d2fc7ad053ef454303e"
	for _, jobID := range []string{"mock-tests", "compare-results"} {
		job, ok := workflow.Jobs[jobID]
		if !ok {
			t.Fatalf("missing acceptance job %s", jobID)
		}
		runsOn, _ := stringSlice(job["runs-on"])
		if !reflect.DeepEqual(runsOn, canonicalGitHubHostedRunsOn) {
			t.Errorf("%s runs-on = %v, want %v", jobID, runsOn, canonicalGitHubHostedRunsOn)
		}
		assertPinnedSetupGoStep(t, jobID, job, setupGo, "1.25.13", true)
	}

	for _, jobID := range []string{"real-api-tests"} {
		job, ok := workflow.Jobs[jobID]
		if !ok {
			t.Fatalf("missing acceptance job %s", jobID)
		}
		assertPinnedSetupGoStep(t, jobID, job, setupGo, "1.25.13", false)
	}
}

func assertPinnedSetupGoStep(t *testing.T, jobID string, job map[string]any, setupGo, goVersion string, want bool) {
	t.Helper()
	found := false
	steps, _ := job["steps"].([]any)
	for _, raw := range steps {
		step, _ := raw.(map[string]any)
		uses, _ := step["uses"].(string)
		if !strings.HasPrefix(uses, "actions/setup-go@") {
			continue
		}
		found = true
		if uses != setupGo {
			t.Errorf("%s setup-go action = %q, want %q", jobID, uses, setupGo)
		}
		with, _ := step["with"].(map[string]any)
		if got, _ := with["go-version"].(string); got != goVersion {
			t.Errorf("%s Go version = %q, want %q", jobID, got, goVersion)
		}
	}
	if found != want {
		t.Errorf("%s setup-go presence = %v, want %v", jobID, found, want)
	}
}

var protectedJobs = []jobContract{
	{"acc-tests.yml", "mock-tests", canonicalGitHubHostedRunsOn, "", map[string]string{"checks": "write", "contents": "read"}, []string{"pull_request", "schedule", "workflow_dispatch"}, nil, nil},
	{"acc-tests.yml", "real-api-tests", canonicalManagedSocketlessRunsOn, "acceptance-tests", map[string]string{"checks": "write", "contents": "read"}, []string{"pull_request", "schedule", "workflow_dispatch"}, strptr("always() &&\ngithub.event_name != 'pull_request' &&\n((github.event_name == 'schedule' &&\n  needs.mock-tests.result == 'success') ||\n (github.event_name == 'workflow_dispatch' &&\n  github.event.inputs.mode == 'full' &&\n  needs.mock-tests.result == 'success') ||\n (github.event_name == 'workflow_dispatch' &&\n  github.event.inputs.mode == 'real-only' &&\n  needs.mock-tests.result == 'skipped'))\n"), []string{"XCSH_API_TOKEN", "XCSH_API_URL"}},
	{"discover-defaults.yml", "discover", canonicalManagedSocketlessRunsOn, "default-discovery", map[string]string{}, []string{"schedule", "workflow_dispatch"}, nil, []string{"REPO_SYNC_TOKEN", "XCSH_API_TOKEN", "XCSH_API_URL"}},
	{"sync-openapi.yml", "sync", canonicalManagedSocketlessRunsOn, "provider-delivery", map[string]string{}, []string{"repository_dispatch", "schedule", "workflow_dispatch"}, nil, []string{"GITHUB_TOKEN", "REPO_SYNC_TOKEN"}},
	{"on-merge.yml", "create-regeneration-pr", canonicalManagedSocketlessRunsOn, "provider-delivery", map[string]string{"contents": "read"}, []string{"push", "workflow_dispatch"}, nil, []string{"REPO_SYNC_TOKEN"}},
	{"on-merge.yml", "tag-release", nil, "", map[string]string{"contents": "write"}, []string{"push", "workflow_dispatch"}, nil, []string{"GPG_PRIVATE_KEY", "PASSPHRASE", "REPO_SYNC_TOKEN"}},
	{"on-merge.yml", "receipt-spec-delivery", canonicalManagedSocketlessRunsOn, "provider-delivery", map[string]string{"contents": "read"}, []string{"push", "workflow_dispatch"}, nil, []string{"REPO_SYNC_TOKEN"}},
	{"auto-merge.yml", "require-token", canonicalManagedSocketlessRunsOn, "repository-settings", map[string]string{}, []string{"pull_request"}, nil, []string{"REPO_SYNC_TOKEN"}},
}

type workflowDocument struct {
	On          yaml.Node                 `yaml:"on"`
	Permissions map[string]string         `yaml:"permissions"`
	Jobs        map[string]map[string]any `yaml:"jobs"`
}

var secretReference = regexp.MustCompile(`\bsecrets\s*(?:\.\s*([A-Za-z_][A-Za-z0-9_]*)\b|\[\s*['"]([A-Za-z_][A-Za-z0-9_]*)['"]\s*\])`)
var secretContext = regexp.MustCompile(`\bsecrets\b`)
var githubExpression = regexp.MustCompile(`(?s)\$\{\{(.*?)\}\}`)

// These hashes cover the complete decoded `on` mapping, including branches,
// paths, schedules, dispatch inputs, types, defaults, and options. A deliberate
// trigger change must update the corresponding contract and its mutation tests.
var expectedTriggerHashes = map[string]string{
	"acc-tests.yml":         "42e091fc0d777948a5378faa29b8ef544a6418829d1184902668495fc3975711",
	"auto-merge.yml":        "8effa43649d3b4a53cffb5aabf06e4906c55c0875d15b5ddf86c73e2d5a9137c",
	"discover-defaults.yml": "a096243c69275bdfc113bb1830a4ac0ce6a3c6c627bc62e5fad7c295315b943d",
	"on-merge.yml":          "c560f1d567e1c564318f111fc026679d03a771099c027a116408e408c4aad849",
	"sync-openapi.yml":      "e838b227fb2006671f0a2688fe549905e4bcc54a2b9cf811b9030d27ece4d750",
}

var environmentBoundSecrets = map[string]bool{
	"REPO_SYNC_TOKEN": true,
	"XCSH_API_TOKEN":  true,
	"XCSH_API_URL":    true,
}

var environmentBoundWorkflows = map[string]bool{
	"acc-tests.yml":         true,
	"discover-defaults.yml": true,
	"on-merge.yml":          true,
	"sync-openapi.yml":      true,
}

func scalarString(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

func stringSlice(value any) ([]string, error) {
	switch typed := value.(type) {
	case string:
		return []string{typed}, nil
	case []any:
		result := make([]string, 0, len(typed))
		for _, item := range typed {
			text, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("non-literal runs-on item %T", item)
			}
			result = append(result, text)
		}
		return result, nil
	default:
		return nil, fmt.Errorf("runs-on must be a literal string or list, got %T", value)
	}
}

func canonicalizeRunsOn(runsOn []string, errors *[]string, filename, jobID string) []string {
	canonical := append([]string(nil), runsOn...)
	for index, label := range runsOn {
		if !strings.Contains(label, "${{") {
			continue
		}
		switch label {
		case repositoryRunnerExpression:
			canonical[index] = repositoryRunnerLabel
		case providerCandidateRunnerExpression:
			canonical[index] = providerComputeRunnerLabel
		case providerComputeRunnerExpression:
			canonical[index] = providerComputeRunnerLabel
		case providerShellRunnerExpression:
			if jobID == "validate-shell-scripts" {
				canonical[index] = canonicalManagedSocketlessRunsOn[0]
			} else {
				*errors = append(*errors, jobID+": isolated shell route requires its exact job")
			}
		case sharedSocketlessRunnerExpression:
			canonical[index] = canonicalManagedSocketlessRunsOn[0]
		case sharedHostedLinkedIssueRunnerExpression:
			if filename == "super-linter.yml" && jobID == "linked-issue" {
				canonical[index] = canonicalManagedSocketlessRunsOn[0]
			} else {
				*errors = append(*errors, jobID+": shared hosted linked-issue route requires its exact workflow job")
			}
		case sharedAutoMergeTokenRunnerExpression:
			if filename == "auto-merge.yml" && jobID == "require-token" {
				canonical[index] = canonicalManagedSocketlessRunsOn[0]
			} else {
				*errors = append(*errors, jobID+": shared auto-merge token route requires its exact workflow job")
			}
		case docsSocketlessRunnerExpression:
			canonical[index] = canonicalManagedSocketlessRunsOn[0]
		default:
			if releaseChainHostedRunnerPattern.MatchString(label) {
				canonical[index] = canonicalGitHubHostedRunsOn[0]
			} else {
				*errors = append(*errors, jobID+": dynamic runs-on is forbidden")
			}
		}
	}
	return canonical
}

func stringMap(value any) (map[string]string, error) {
	if value == nil {
		return nil, nil
	}
	raw, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("must be a mapping, got %T", value)
	}
	result := map[string]string{}
	for key, item := range raw {
		text, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("%s must be a string", key)
		}
		result[key] = text
	}
	return result, nil
}

func triggerMapping(node yaml.Node) (map[string]any, error) {
	var value any
	if err := node.Decode(&value); err != nil {
		return nil, err
	}
	switch typed := value.(type) {
	case string:
		return map[string]any{typed: nil}, nil
	case []any:
		out := map[string]any{}
		for _, item := range typed {
			name, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("non-string trigger")
			}
			out[name] = nil
		}
		return out, nil
	case map[string]any:
		return typed, nil
	default:
		return nil, fmt.Errorf("on must be a trigger mapping, got %T", value)
	}
}

func recursivelyCollectSecrets(value any, path []string, found map[string]bool, errors *[]string) {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			recursivelyCollectSecrets(child, append(path, key), found, errors)
		}
	case []any:
		for index, child := range typed {
			recursivelyCollectSecrets(child, append(path, fmt.Sprint(index)), found, errors)
		}
	case string:
		referenceCount := 0
		for _, expression := range githubExpression.FindAllStringSubmatch(typed, -1) {
			body := expression[1]
			matches := secretReference.FindAllStringSubmatchIndex(body, -1)
			covered := make([][2]int, 0, len(matches))
			for _, match := range matches {
				name := ""
				if match[2] >= 0 {
					name = body[match[2]:match[3]]
				} else if match[4] >= 0 {
					name = body[match[4]:match[5]]
				}
				found[name] = true
				covered = append(covered, [2]int{match[0], match[1]})
				referenceCount++
			}
			for _, context := range secretContext.FindAllStringIndex(body, -1) {
				isCovered := false
				for _, span := range covered {
					if span[0] <= context[0] && context[1] <= span[1] {
						isCovered = true
					}
				}
				if !isCovered {
					*errors = append(*errors, "dynamic or malformed secret reference in "+strings.Join(path, "."))
				}
			}
		}
		if referenceCount > 0 {
			allowed := false
			for _, component := range path {
				if component == "env" || component == "with" || component == "secrets" {
					allowed = true
				}
			}
			for _, component := range path {
				if component == "run" {
					allowed = false
				}
			}
			if !allowed {
				*errors = append(*errors, "secret reference in unsupported location "+strings.Join(path, "."))
			}
		}
	}
}

func validateWorkflowBytes(filename string, content []byte) []string {
	var workflow workflowDocument
	if err := yaml.Unmarshal(content, &workflow); err != nil {
		return []string{err.Error()}
	}
	triggers, err := triggerMapping(workflow.On)
	if err != nil {
		return []string{err.Error()}
	}
	triggerNames := make([]string, 0, len(triggers))
	for name := range triggers {
		triggerNames = append(triggerNames, name)
	}
	sort.Strings(triggerNames)
	errors := []string{}
	if expectedHash, ok := expectedTriggerHashes[filename]; ok {
		encoded, marshalErr := json.Marshal(triggers)
		if marshalErr != nil {
			errors = append(errors, "cannot canonicalize triggers: "+marshalErr.Error())
		} else {
			digest := sha256.Sum256(encoded)
			actualHash := hex.EncodeToString(digest[:])
			if actualHash != expectedHash {
				errors = append(errors, "complete trigger structure mismatch: "+actualHash)
			}
		}
	}

	contracts := map[string]jobContract{}
	for _, contract := range protectedJobs {
		if contract.workflow == filename {
			contracts[contract.job] = contract
		}
	}
	if len(contracts) > 0 {
		for _, name := range []string{"pull_request_target", "workflow_run"} {
			if _, ok := triggers[name]; ok {
				errors = append(errors, "forbidden trigger "+name)
			}
		}
		if push, ok := triggers["push"]; ok {
			mapping, ok := push.(map[string]any)
			if !ok || !reflect.DeepEqual(mapping["branches"], []any{"main"}) {
				errors = append(errors, "push is not bounded exactly to main")
			}
		}
		if filename == "acc-tests.yml" {
			dispatch, _ := triggers["workflow_dispatch"].(map[string]any)
			inputs, _ := dispatch["inputs"].(map[string]any)
			if _, ok := inputs["runner"]; ok {
				errors = append(errors, "workflow_dispatch must not expose runner selection")
			}
			pullRequest, _ := triggers["pull_request"].(map[string]any)
			if !reflect.DeepEqual(pullRequest["branches"], []any{"main"}) {
				errors = append(errors, "pull_request is not bounded exactly to main")
			}
		}
		if filename == "sync-openapi.yml" {
			dispatch, _ := triggers["repository_dispatch"].(map[string]any)
			if !reflect.DeepEqual(dispatch["types"], []any{"enriched-specs-updated"}) {
				errors = append(errors, "repository_dispatch types are not exact")
			}
		}
	}
	for jobID, job := range workflow.Jobs {
		runsOn, runErr := stringSlice(job["runs-on"])
		isSelfHosted := runErr == nil && slicesContain(runsOn, "self-hosted")
		canonicalRunsOn := runsOn
		if runErr == nil {
			canonicalRunsOn = canonicalizeRunsOn(runsOn, &errors, filename, jobID)
		}
		if isSelfHosted && !reflect.DeepEqual(canonicalRunsOn, canonicalLegacySelfHostedRunsOn) {
			errors = append(errors, jobID+": invalid self-hosted tuple")
		}
		contract, listed := contracts[jobID]
		if !listed {
			continue
		}
		if runErr != nil && !(contract.runsOn == nil && scalarString(job["uses"]) != "") {
			errors = append(errors, jobID+": "+runErr.Error())
			continue
		}
		if !reflect.DeepEqual(canonicalRunsOn, contract.runsOn) {
			errors = append(errors, fmt.Sprintf("%s: runs-on %v", jobID, canonicalRunsOn))
		}
		if scalarString(job["environment"]) != contract.environment {
			errors = append(errors, jobID+": environment mismatch")
		}
		permissions, permErr := stringMap(job["permissions"])
		if permErr != nil {
			errors = append(errors, jobID+": "+permErr.Error())
		} else {
			if permissions == nil {
				permissions = workflow.Permissions
			}
			if !reflect.DeepEqual(permissions, contract.permissions) {
				errors = append(errors, fmt.Sprintf("%s: permissions %v", jobID, permissions))
			}
		}
		expectedTriggers := append([]string(nil), contract.triggers...)
		sort.Strings(expectedTriggers)
		if !reflect.DeepEqual(triggerNames, expectedTriggers) {
			errors = append(errors, fmt.Sprintf("%s: triggers %v", jobID, triggerNames))
		}
		if contract.jobIf != nil && scalarString(job["if"]) != *contract.jobIf {
			errors = append(errors, jobID+": exact if mismatch")
		}
		found := map[string]bool{}
		secretErrors := []string{}
		recursivelyCollectSecrets(job, nil, found, &secretErrors)
		errors = append(errors, secretErrors...)
		actualSecrets := make([]string, 0, len(found))
		for name := range found {
			actualSecrets = append(actualSecrets, name)
		}
		sort.Strings(actualSecrets)
		expectedSecrets := append([]string(nil), contract.secrets...)
		sort.Strings(expectedSecrets)
		if strings.Join(actualSecrets, "\x00") != strings.Join(expectedSecrets, "\x00") {
			errors = append(errors, fmt.Sprintf("%s: secrets %v", jobID, actualSecrets))
		}
		steps, _ := job["steps"].([]any)
		for _, raw := range steps {
			step, _ := raw.(map[string]any)
			uses, _ := step["uses"].(string)
			if strings.HasPrefix(uses, "actions/checkout@") {
				with, _ := step["with"].(map[string]any)
				if value, ok := with["persist-credentials"].(bool); !ok || value {
					errors = append(errors, jobID+": checkout persists credentials")
				}
			}
		}
	}
	if environmentBoundWorkflows[filename] {
		for jobID, job := range workflow.Jobs {
			found := map[string]bool{}
			secretErrors := []string{}
			recursivelyCollectSecrets(job, nil, found, &secretErrors)
			for secret := range found {
				if !environmentBoundSecrets[secret] {
					continue
				}
				contract, ok := contracts[jobID]
				if !ok || !slicesContain(contract.secrets, secret) {
					errors = append(errors, fmt.Sprintf("%s: environment-bound secret %s is not in the exact job contract", jobID, secret))
				}
			}
		}
	}
	for jobID := range contracts {
		if _, ok := workflow.Jobs[jobID]; !ok {
			errors = append(errors, "missing protected job "+jobID)
		}
	}
	return errors
}

func slicesContain(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func TestProviderWorkflowContracts(t *testing.T) {
	workflowDir := filepath.Join("..", ".github", "workflows")
	policyPath := filepath.Join("..", ".github", "config", "self-hosted-runner-policy.json")
	policyBytes, err := os.ReadFile(policyPath)
	if err != nil {
		t.Fatal(err)
	}
	var policy struct {
		SchemaVersion int `json:"schema_version"`
	}
	if err := json.Unmarshal(policyBytes, &policy); err != nil {
		t.Fatal(err)
	}
	entries, err := filepath.Glob(filepath.Join(workflowDir, "*.y*ml"))
	if err != nil {
		t.Fatal(err)
	}
	managedSocketless := map[string]bool{}
	for _, path := range entries {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		filename := filepath.Base(path)
		for _, issue := range validateWorkflowBytes(filename, content) {
			t.Errorf("%s: %s", filename, issue)
		}
		var workflow workflowDocument
		if err := yaml.Unmarshal(content, &workflow); err != nil {
			t.Fatal(err)
		}
		for jobID, job := range workflow.Jobs {
			runsOn, _ := stringSlice(job["runs-on"])
			canonicalRunsOn := canonicalizeRunsOn(runsOn, &[]string{}, filename, jobID)
			if slicesContain(canonicalRunsOn, "managed-socketless") ||
				slicesContain(canonicalRunsOn, providerComputeRunnerLabel) {
				managedSocketless[filename+"/"+jobID] = true
			}
			steps, _ := job["steps"].([]any)
			for _, raw := range steps {
				step, _ := raw.(map[string]any)
				uses, _ := step["uses"].(string)
				if strings.HasPrefix(uses, "actions/checkout@") {
					with, _ := step["with"].(map[string]any)
					if value, ok := with["persist-credentials"].(bool); !ok || value {
						t.Errorf("%s/%s: checkout must set literal persist-credentials: false", filename, jobID)
					}
				}
			}
		}
	}
	expected := map[string]bool{
		"acc-tests.yml/real-api-tests":                    true,
		"ci.yml/check-constitution":                       true,
		"ci.yml/validate-docs-generation":                 true,
		"ci.yml/validate-mock-fixtures":                   true,
		"ci.yml/validate-shell-scripts":                   true,
		"ci.yml/validate-terraform-examples":              true,
		"discover-defaults.yml/discover":                  true,
		"discover-defaults.yml/summary":                   true,
		"enforce-repo-settings.yml/resolve-source":        true,
		"_tag-release.yml/preflight":                      true,
		"_tag-release.yml/tag":                            true,
		"_tag-release.yml/publish":                        true,
		"recover-v11-4-release.yml/validate-source":       true,
		"recover-v11-4-release.yml/receipt-spec-delivery": true,
		"_build-test.yml/build":                           true,
		"_build-test.yml/aggregate":                       true,
		"_build-test.yml/vet":                             true,
		"_build-test.yml/race":                            true,
		"_build-test.yml/lint":                            true,
		"_generate-docs.yml/generate":                     true,
		"_generate-provider.yml/generate":                 true,
		"on-merge.yml/create-regeneration-pr":             true,
		"on-merge.yml/detect-changes":                     true,
		"on-merge.yml/generation-state":                   true,
		"on-merge.yml/receipt-spec-delivery":              true,
		"on-merge.yml/summary":                            true,
		"require-linked-issue.yml/check":                  true,
		"security-audit.yml/govulncheck":                  true,
		"sync-openapi.yml/sync":                           true,
	}
	if policy.SchemaVersion != 5 {
		t.Fatalf("unsupported runner policy schema version: %d", policy.SchemaVersion)
	}
	// Schema v5 is the sole supported prerelease contract. It preserves the
	// managed routes while adding attested compute-runner policy.
	expected["auto-merge.yml/require-token"] = true
	expected["semgrep.yml/semgrep"] = true
	expected["super-linter.yml/linked-issue"] = true
	expected["workflow-security-audit.yml/audit"] = true
	expected["terraform-docs-snapshot.yml/publish"] = true
	if _, err := os.Stat(filepath.Join(workflowDir, "dependabot-auto-merge.yml")); err == nil {
		expected["dependabot-auto-merge.yml/auto-merge"] = true
	} else if !os.IsNotExist(err) {
		t.Fatalf("stat managed Dependabot workflow: %v", err)
	}
	delete(expected, "enforce-repo-settings.yml/resolve-source")
	delete(expected, "require-linked-issue.yml/check")
	expected["self-hosted-runner-python-uv-smoke.yml/tool-cache-smoke"] = true
	expected["workload-benchmark.yml/compare"] = true
	expected["workload-benchmark.yml/eks-candidate"] = true
	expected["workload-benchmark.yml/validate"] = true
	if !reflect.DeepEqual(managedSocketless, expected) {
		t.Fatalf("managed socketless inventory mismatch: %v", managedSocketless)
	}
}

func TestGenerationRecoveryTriggerMutationsFail(t *testing.T) {
	base, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "on-merge.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if issues := validateWorkflowBytes("on-merge.yml", base); len(issues) != 0 {
		t.Fatalf("reviewed recovery trigger failed validation: %v", issues)
	}
	input := "      reconcile-generated:\n" +
		"        description: Regenerate current main after a superseded generation run, without requiring a pending spec delivery.\n" +
		"        required: true\n" +
		"        type: boolean\n" +
		"        default: false\n"
	if !strings.Contains(string(base), input) {
		t.Fatal("exact opt-in recovery input missing")
	}
	for name, replacement := range map[string]string{
		"missing recovery input":      "",
		"renamed recovery input":      strings.Replace(input, "reconcile-generated:", "unreviewed-recovery:", 1),
		"recovery enabled by default": strings.Replace(input, "default: false", "default: true", 1),
		"string recovery input":       strings.Replace(input, "type: boolean", "type: string", 1),
		"optional recovery input":     strings.Replace(input, "required: true", "required: false", 1),
	} {
		t.Run(name, func(t *testing.T) {
			mutated := strings.Replace(string(base), input, replacement, 1)
			if mutated == string(base) {
				t.Fatal("mutation did not apply")
			}
			if issues := validateWorkflowBytes("on-merge.yml", []byte(mutated)); len(issues) == 0 {
				t.Fatal("changed recovery trigger passed exact contract validation")
			}
		})
	}
}

func TestProviderWorkflowMutationsFail(t *testing.T) {
	base, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "acc-tests.yml"))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(string) string{
		"changed schedule": func(s string) string {
			return strings.Replace(s, "cron: '0 2 * * 1'", "cron: '0 3 * * 1'", 1)
		},
		"changed dispatch mode": func(s string) string {
			return strings.Replace(s, "          - real-only      # Sequential real API tests (repository-scoped ARC)", "          - unsafe-mode    # unauthorized dispatch mode", 1)
		},
		"changed PR path": func(s string) string {
			return strings.Replace(s, "      - 'internal/provider/**'", "      - 'unsafe/**'", 1)
		},
		"obsolete runner input": func(s string) string {
			return strings.Replace(s, "      timeout:\n", "      runner:\n        default: ubuntu-latest\n        type: string\n      timeout:\n", 1)
		},
		"removed PR exclusion": func(s string) string {
			return strings.Replace(s, "github.event_name != 'pull_request' &&", "true &&", 1)
		},
		"OR guard": func(s string) string {
			return strings.Replace(s, "github.event_name != 'pull_request' &&", "github.event_name != 'pull_request' ||", 1)
		},
		"repository dispatch": func(s string) string {
			return strings.Replace(s, "  pull_request:\n", "  repository_dispatch:\n\n  pull_request:\n", 1)
		},
		"unbounded push": func(s string) string {
			return strings.Replace(s, "  pull_request:\n", "  push:\n\n  pull_request:\n", 1)
		},
		"direct run secret": func(s string) string {
			return strings.Replace(s, "          echo \"Checking API credentials...\"", "          echo \"${{ secrets.XCSH_API_TOKEN }}\"", 1)
		},
		"dynamic secret": func(s string) string {
			return strings.Replace(s, "${{ secrets.XCSH_API_TOKEN }}", "${{ secrets[matrix.secret_name] }}", 1)
		},
		"persist checkout": func(s string) string {
			return strings.Replace(s, "persist-credentials: false", "persist-credentials: true", 1)
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			mutated := mutate(string(base))
			if mutated == string(base) {
				t.Fatal("mutation did not apply")
			}
			if issues := validateWorkflowBytes("acc-tests.yml", []byte(mutated)); len(issues) == 0 {
				t.Fatal("unsafe mutation passed validation")
			}
		})
	}
}

func TestWorkflowContractsRejectNonCanonicalDynamicRunner(t *testing.T) {
	valid := []byte(`
name: runner contract fixture
on: workflow_dispatch
jobs:
  check:
    runs-on: [self-hosted, Linux, X64, "${{ github.event.repository.name }}", ubuntu-24.04]
`)
	if issues := validateWorkflowBytes("fixture.yml", valid); len(issues) != 0 {
		t.Fatalf("canonical repository runner expression failed: %v", issues)
	}

	docsSocketless := []byte(strings.Replace(string(valid), "[self-hosted, Linux, X64, \"${{ github.event.repository.name }}\", ubuntu-24.04]", docsSocketlessRunnerExpression, 1))
	if issues := validateWorkflowBytes("fixture.yml", docsSocketless); len(issues) != 0 {
		t.Fatalf("canonical docs socketless runner expression failed: %v", issues)
	}

	unsafe := []byte(strings.Replace(string(valid), "github.event.repository.name", "github.event.inputs.runner", 1))
	if issues := validateWorkflowBytes("fixture.yml", unsafe); len(issues) == 0 {
		t.Fatal("non-canonical dynamic runner passed validation")
	}
}

func TestSharedHostedLinkedIssueRunnerIsScoped(t *testing.T) {
	runsOn := []string{sharedHostedLinkedIssueRunnerExpression}
	var issues []string
	canonical := canonicalizeRunsOn(runsOn, &issues, "super-linter.yml", "linked-issue")
	if len(issues) != 0 || !reflect.DeepEqual(canonical, canonicalManagedSocketlessRunsOn) {
		t.Fatalf("shared linked-issue runner = %v, errors = %v", canonical, issues)
	}
	for _, route := range [][2]string{{"fixture.yml", "linked-issue"}, {"super-linter.yml", "another-job"}} {
		issues = nil
		canonicalizeRunsOn(runsOn, &issues, route[0], route[1])
		if len(issues) == 0 {
			t.Fatalf("shared linked-issue runner was accepted for %s/%s", route[0], route[1])
		}
	}
}

func TestSharedAutoMergeTokenRunnerIsScoped(t *testing.T) {
	runsOn := []string{sharedAutoMergeTokenRunnerExpression}
	var issues []string
	canonical := canonicalizeRunsOn(runsOn, &issues, "auto-merge.yml", "require-token")
	if len(issues) != 0 || !reflect.DeepEqual(canonical, canonicalManagedSocketlessRunsOn) {
		t.Fatalf("shared auto-merge token runner = %v, errors = %v", canonical, issues)
	}
	for _, route := range [][2]string{{"fixture.yml", "require-token"}, {"auto-merge.yml", "another-job"}} {
		issues = nil
		canonicalizeRunsOn(runsOn, &issues, route[0], route[1])
		if len(issues) == 0 {
			t.Fatalf("shared auto-merge token runner was accepted for %s/%s", route[0], route[1])
		}
	}
}

func TestReleaseChainLinkedIssueRunnerAcceptsRenamedRepository(t *testing.T) {
	runsOn := []string{"${{ (github.repository == 'f5-sales-demo/api-specs-enriched' || github.repository == 'f5-sales-demo/marketplace' || github.repository == 'f5-sales-demo/multi-cloud-networking' || github.repository == 'f5-sales-demo/terraform-provider-xcsh') && 'ubuntu-latest' || (github.repository == 'f5-sales-demo/docs-icons' && 'docs-socketless' || 'managed-socketless') }}"}
	issues := []string{}
	canonical := canonicalizeRunsOn(runsOn, &issues, "require-linked-issue.yml", "check-linked-issues")
	if len(issues) != 0 {
		t.Fatalf("renamed release-chain runner failed validation: %v", issues)
	}
	if !reflect.DeepEqual(canonical, canonicalGitHubHostedRunsOn) {
		t.Fatalf("renamed release-chain runner = %v, want %v", canonical, canonicalGitHubHostedRunsOn)
	}
}

func TestReleaseChainLinkedIssueRunnerIsCanonicalHosted(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "require-linked-issue.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow workflowDocument
	if err := yaml.Unmarshal(content, &workflow); err != nil {
		t.Fatal(err)
	}
	job, ok := workflow.Jobs["check-linked-issues"]
	if !ok {
		t.Fatal("missing check-linked-issues job")
	}
	runsOn, err := stringSlice(job["runs-on"])
	if err != nil {
		t.Fatal(err)
	}
	issues := []string{}
	canonical := canonicalizeRunsOn(runsOn, &issues, "require-linked-issue.yml", "check-linked-issues")
	if len(issues) != 0 {
		t.Fatalf("release-chain linked-issue runner failed validation: %v", issues)
	}
	if !reflect.DeepEqual(canonical, canonicalGitHubHostedRunsOn) {
		t.Fatalf("release-chain linked-issue runner = %v, want %v", canonical, canonicalGitHubHostedRunsOn)
	}
}

func TestProviderWorkflowSecretReferenceForms(t *testing.T) {
	found := map[string]bool{}
	errors := []string{}
	recursivelyCollectSecrets(
		map[string]any{
			"env":     map[string]any{"A": "${{ secrets.DOT_NAME }}", "B": "${{ secrets['BRACKET_NAME'] }}"},
			"secrets": map[string]any{"token": "${{ secrets.REUSABLE_TOKEN }}"},
		},
		nil,
		found,
		&errors,
	)
	if len(errors) != 0 {
		t.Fatalf("literal secret forms failed: %v", errors)
	}
	expected := map[string]bool{"DOT_NAME": true, "BRACKET_NAME": true, "REUSABLE_TOKEN": true}
	if !reflect.DeepEqual(found, expected) {
		t.Fatalf("secret inventory mismatch: %v", found)
	}
	found = map[string]bool{}
	errors = nil
	recursivelyCollectSecrets(map[string]any{"env": map[string]any{"A": "${{ secrets[matrix.name] }}"}}, nil, found, &errors)
	if len(errors) == 0 {
		t.Fatal("dynamic secret expression passed validation")
	}
}

func TestAcceptanceSummaryDownloadsNamedEvidence(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "acc-tests.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow workflowDocument
	if err := yaml.Unmarshal(content, &workflow); err != nil {
		t.Fatal(err)
	}
	summary, ok := workflow.Jobs["summary"]
	if !ok {
		t.Fatal("missing summary job")
	}
	type downloadContract struct {
		condition string
		path      string
	}
	expected := map[string]downloadContract{
		"mock-test-reports": {
			condition: "needs.mock-tests.result == 'success'",
			path:      "all-reports/mock-test-reports/",
		},
		"real-api-test-reports": {
			condition: "always() && needs.real-api-tests.result != 'skipped'",
			path:      "all-reports/real-api-test-reports/",
		},
		"comparison-reports": {
			condition: "needs.compare-results.result == 'success'",
			path:      "all-reports/comparison-reports/",
		},
	}
	found := map[string]bool{}
	steps, ok := summary["steps"].([]any)
	if !ok {
		t.Fatal("summary steps must be a list")
	}
	for _, raw := range steps {
		step, ok := raw.(map[string]any)
		if !ok {
			t.Fatal("summary step must be a mapping")
		}
		uses, _ := step["uses"].(string)
		if !strings.HasPrefix(uses, "actions/download-artifact@") {
			continue
		}
		with, ok := step["with"].(map[string]any)
		if !ok {
			t.Fatal("artifact download must have literal inputs")
		}
		name, ok := with["name"].(string)
		if !ok || name == "" {
			t.Fatal("broad artifact download is forbidden")
		}
		contract, ok := expected[name]
		if !ok {
			t.Fatalf("unexpected summary artifact %q", name)
		}
		if found[name] {
			t.Fatalf("duplicate summary artifact %q", name)
		}
		found[name] = true
		if scalarString(step["if"]) != contract.condition {
			t.Errorf("%s: condition mismatch", name)
		}
		if scalarString(with["path"]) != contract.path {
			t.Errorf("%s: path mismatch", name)
		}
	}
	if len(found) != len(expected) {
		t.Fatalf("summary artifact inventory mismatch: %v", found)
	}
}

func TestDocsTfplugindocsMetadataVerification(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "_generate-docs.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct{ Name, Run string }
		}
	}
	if err := yaml.Unmarshal(content, &workflow); err != nil {
		t.Fatal(err)
	}
	var script string
	for _, step := range workflow.Jobs["generate"].Steps {
		if step.Name == "Verify immutable generation toolchain" {
			script = step.Run
		}
	}
	if script == "" {
		t.Fatal("documentation workflow has no tfplugindocs verification")
	}
	bin := t.TempDir()
	for name, body := range map[string]string{
		"tfplugindocs": "#!/bin/sh\nexit 0\n",
		"terraform":    "#!/bin/sh\nprintf '{\"terraform_version\":\"1.16.3\"}\\n'\n",
		"go":           "#!/bin/sh\n[ \"$1\" = env ] && { echo go1.25.13; exit 0; }\n[ \"$1\" = version ] && [ \"$2\" = -m ] || exit 2\nprintf '/fixture/tfplugindocs: go1.25.13\\n\\tmod\\tgithub.com/hashicorp/terraform-plugin-docs\\t%s\\th1:synthetic\\n' \"$TEST_DOCS_VERSION\"\nexit \"$TEST_DOCS_EXIT\"\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, version, exit string
		wantSuccess         bool
	}{
		{"matching tabs", "v0.25.0", "0", true},
		{"wrong version", "v0.24.0", "0", false},
		{"metadata command failure", "v0.25.0", "1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("bash", "-e", "-c", script)
			cmd.Dir = ".."
			cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
				"TEST_DOCS_VERSION="+tc.version, "TEST_DOCS_EXIT="+tc.exit)
			output, err := cmd.CombinedOutput()
			if (err == nil) != tc.wantSuccess {
				t.Fatalf("success = %v, want %v: %s", err == nil, tc.wantSuccess, output)
			}
			if !strings.Contains(string(output), "\tmod\tgithub.com/hashicorp/terraform-plugin-docs\t"+tc.version) {
				t.Fatalf("original module metadata was not printed: %s", output)
			}
		})
	}
}

func TestGeneratorRunnerContractsMatchOnMerge(t *testing.T) {
	read := func(filename string) map[string]any {
		t.Helper()
		content, err := os.ReadFile(filepath.Join("..", ".github", "workflows", filename))
		if err != nil {
			t.Fatal(err)
		}
		var workflow map[string]any
		if err := yaml.Unmarshal(content, &workflow); err != nil {
			t.Fatal(err)
		}
		return workflow
	}
	caller := read("on-merge.yml")["jobs"].(map[string]any)
	for job, filename := range map[string]string{
		"regenerate-provider": "_generate-provider.yml",
		"regenerate-docs":     "_generate-docs.yml",
	} {
		t.Run(job, func(t *testing.T) {
			label := caller[job].(map[string]any)["with"].(map[string]any)["runner-label"].(string)
			if label != providerComputeRunnerLabel {
				t.Fatalf("caller label = %q, want governed compute label", label)
			}
			workflow := read(filename)
			inputs := workflow["on"].(map[string]any)["workflow_call"].(map[string]any)["inputs"].(map[string]any)
			if actual := inputs["runner-label"].(map[string]any)["default"]; actual != label {
				t.Errorf("default runner = %v, caller supplies %s", actual, label)
			}
			generator := workflow["jobs"].(map[string]any)["generate"].(map[string]any)
			if generator["runs-on"] != providerComputeRunnerExpression {
				t.Errorf("actual runner = %v, want fork-isolated route for %s", generator["runs-on"], label)
			}
			var script string
			for _, raw := range generator["steps"].([]any) {
				step := raw.(map[string]any)
				if step["name"] == "Verify governed runner input" {
					script = step["run"].(string)
				}
			}
			if script == "" {
				t.Fatal("missing governed runner verification")
			}
			for _, tc := range []struct {
				label string
				pass  bool
			}{{label, true}, {"managed-socketless", false}, {"unapproved-runner", false}} {
				cmd := exec.Command("bash", "-e", "-c", script)
				cmd.Env = append(os.Environ(), "RUNNER_LABEL="+tc.label)
				output, err := cmd.CombinedOutput()
				if (err == nil) != tc.pass {
					t.Errorf("runner %q accepted = %v, want %v: %s", tc.label, err == nil, tc.pass, output)
				}
			}
		})
	}
}

func TestLatestSpecSyncTriggerMutationsFail(t *testing.T) {
	base, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "sync-openapi.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if issues := validateWorkflowBytes("sync-openapi.yml", base); len(issues) != 0 {
		t.Fatalf("latest sync contract: %v", issues)
	}
	for name, replacement := range map[string]string{
		"changed cadence":        "    - cron: '*/5 * * * *'",
		"removed reconciliation": "",
	} {
		t.Run(name, func(t *testing.T) {
			changed := strings.Replace(string(base), "    - cron: '17 * * * *'", replacement, 1)
			if changed == string(base) {
				t.Fatal("mutation did not apply")
			}
			if issues := validateWorkflowBytes("sync-openapi.yml", []byte(changed)); len(issues) == 0 {
				t.Fatal("changed latest reconciliation contract passed")
			}
		})
	}
}

func TestProviderCIUsesOnePullRequestEntryPoint(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow workflowDocument
	if err := yaml.Unmarshal(content, &workflow); err != nil {
		t.Fatal(err)
	}
	triggers, err := triggerMapping(workflow.On)
	if err != nil {
		t.Fatal(err)
	}
	if len(triggers) != 1 {
		t.Fatalf("CI creates duplicate runs outside PR updates: %v", triggers)
	}
	pull, ok := triggers["pull_request"].(map[string]any)
	if !ok || !reflect.DeepEqual(pull["branches"], []any{"main"}) {
		t.Fatal("PR CI is not bounded to main")
	}
}
