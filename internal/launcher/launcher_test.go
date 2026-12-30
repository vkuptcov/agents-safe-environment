package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/dockercli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
	"github.com/vkuptcov/agents-safe-environment/internal/session"
)

func TestNewDockerLauncherUsesResolvedHomeWithoutRediscoveringGitConfig(t *testing.T) {
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".gitconfig"), 0o755); err != nil {
		t.Fatal(err)
	}
	docker, err := NewDockerLauncher(home)
	if err != nil {
		t.Fatalf("NewDockerLauncher() error = %v, want no Git-config rediscovery", err)
	}
	if docker.HostHome != home {
		t.Fatalf("HostHome = %q, want resolved %q", docker.HostHome, home)
	}
}

func TestDockerLaunchCreatesDetachedContainerThenExecutesResolvedPlan(t *testing.T) {
	containerID := strings.Repeat("a", 64)
	runner := &fakeCommandRunner{outputs: []commandResult{
		containerNotFound(),
		{output: []byte(`{"runc":{},"sysbox-runc":{}}`)},
		{output: []byte(`[]`)},
		{output: []byte(containerID + "\n")},
	}}
	docker := testDocker(runner)
	plan := simplePlan()
	if err := docker.Launch(context.Background(), plan, "image", []string{"echo", "safe"}, launchplan.Options{}); err != nil {
		t.Fatalf("Launch() error = %v", err)
	}

	wantCalls := [][]string{
		{"docker", "info", "--format", "{{json .Runtimes}}"},
		{"docker", "image", "inspect", "image"},
	}
	if len(runner.listCalls) != 1 || !reflect.DeepEqual(runner.combinedCalls[:2], wantCalls) {
		t.Fatalf("lookups = %#v, pre-create calls = %#v, want one label lookup and %#v",
			runner.listCalls, runner.combinedCalls[:2], wantCalls)
	}
	if !containsSequence(runner.combinedCalls[2], "--name", testSessionName) {
		t.Fatalf("create did not use the session name %q: %v", testSessionName, runner.combinedCalls[2])
	}
	assertColdSessionReadyThenWrappedRun(t, runner.runCalls, containerID, []string{"echo", "safe"})
}

func TestDockerLaunchMaterializesProactiveTmpfsTargetOnlyForColdCreate(t *testing.T) {
	containerID := strings.Repeat("6", 64)
	root := t.TempDir()
	target := filepath.Join(root, ".venv")
	plan := projectOnlyPlan(root)
	plan.TmpfsMounts = []launchplan.TmpfsMount{{
		Target: target, Mode: projectenv.DefaultTmpfsMode, CreateTarget: true,
	}}
	runner := &fakeCommandRunner{outputs: []commandResult{
		containerNotFound(),
		{output: []byte(`{"runc":{},"sysbox-runc":{}}`)},
		{output: []byte(`[]`)},
		{output: []byte(containerID + "\n")},
	}}

	if err := testDocker(runner).Launch(
		context.Background(), plan, "image", []string{"true"}, launchplan.Options{},
	); err != nil {
		t.Fatalf("Launch() error = %v", err)
	}
	info, err := os.Lstat(target)
	if err != nil || !info.IsDir() {
		t.Fatalf("proactive tmpfs target = %#v, %v, want host directory", info, err)
	}
}

func TestDockerLaunchDoesNotMaterializeProactiveTmpfsTargetWhenReusing(t *testing.T) {
	containerID := strings.Repeat("5", 64)
	root := t.TempDir()
	target := filepath.Join(root, ".venv")
	plan := projectOnlyPlan(root)
	plan.TmpfsMounts = []launchplan.TmpfsMount{{
		Target: target, Mode: projectenv.DefaultTmpfsMode, CreateTarget: true,
	}}
	runner := &fakeCommandRunner{outputs: []commandResult{{
		output: inspectionJSON(t, containerID, true, "running", matchingLabels(t, plan, 1000)),
	}}}

	if err := testDocker(runner).Launch(
		context.Background(), plan, "image", []string{"true"}, launchplan.Options{},
	); err != nil {
		t.Fatalf("Launch() error = %v", err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("reuse materialized proactive tmpfs target %q: %v", target, err)
	}
}

func TestDockerLaunchMaterializesWorktreeRegistryOnlyForColdCreate(t *testing.T) {
	containerID := strings.Repeat("4", 64)
	root := t.TempDir()
	registry := filepath.Join(root, ".git", "worktrees")
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	plan := projectOnlyPlan(root)
	plan.WorktreeRegistryDir = registry
	plan.Mounts = append(plan.Mounts, launchplan.BindMount{Source: registry, Target: registry, ReadOnly: true})
	runner := &fakeCommandRunner{outputs: []commandResult{
		containerNotFound(),
		{output: []byte(`{"runc":{},"sysbox-runc":{}}`)},
		{output: []byte(`[]`)},
		{output: []byte(containerID + "\n")},
	}}

	if err := testDocker(runner).Launch(
		context.Background(), plan, "image", []string{"true"}, launchplan.Options{},
	); err != nil {
		t.Fatalf("Launch() error = %v", err)
	}
	info, err := os.Lstat(registry)
	if err != nil || !info.IsDir() {
		t.Fatalf("worktree registry = %#v, %v, want host directory", info, err)
	}
}

func TestDockerLaunchDoesNotMaterializeWorktreeRegistryWhenReusing(t *testing.T) {
	containerID := strings.Repeat("3", 64)
	root := t.TempDir()
	registry := filepath.Join(root, ".git", "worktrees")
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	plan := projectOnlyPlan(root)
	plan.WorktreeRegistryDir = registry
	plan.Mounts = append(plan.Mounts, launchplan.BindMount{Source: registry, Target: registry, ReadOnly: true})
	runner := &fakeCommandRunner{outputs: []commandResult{{
		output: inspectionJSON(t, containerID, true, "running", matchingLabels(t, plan, 1000)),
	}}}

	if err := testDocker(runner).Launch(
		context.Background(), plan, "image", []string{"true"}, launchplan.Options{},
	); err != nil {
		t.Fatalf("Launch() error = %v", err)
	}
	if _, err := os.Lstat(registry); !os.IsNotExist(err) {
		t.Fatalf("reuse materialized worktree registry %q: %v", registry, err)
	}
}

func TestColdCreateMaterializesLauncherConfigDir(t *testing.T) {
	containerID := strings.Repeat("5", 64)
	root := t.TempDir()
	configDir := filepath.Join(root, ".agents-safe")
	plan := projectOnlyPlan(root)
	plan.LauncherConfigDir = configDir
	plan.Mounts = append(plan.Mounts, launchplan.BindMount{Source: configDir, Target: configDir, ReadOnly: true})
	runner := &fakeCommandRunner{outputs: []commandResult{
		containerNotFound(),
		{output: []byte(`{"runc":{},"sysbox-runc":{}}`)},
		{output: []byte(`[]`)},
		{output: []byte(containerID + "\n")},
	}}

	if err := testDocker(runner).Launch(
		context.Background(), plan, "image", []string{"true"}, launchplan.Options{},
	); err != nil {
		t.Fatalf("Launch() error = %v", err)
	}
	info, err := os.Lstat(configDir)
	if err != nil || !info.IsDir() {
		t.Fatalf("launcher configuration = %#v, %v, want host directory", info, err)
	}
}

func TestMaterializeWorktreeRegistryRejectsSymlinkAndNonDirectory(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	tests := []struct {
		name  string
		setup func(string) error
	}{
		{
			name: "symlink",
			setup: func(path string) error {
				return os.Symlink(t.TempDir(), path)
			},
		},
		{
			name: "regular file",
			setup: func(path string) error {
				return os.WriteFile(path, nil, 0o600)
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(root, strings.ReplaceAll(test.name, " ", "-"))
			if err := test.setup(path); err != nil {
				t.Fatal(err)
			}
			if err := materializeWorktreeRegistry(path); err == nil ||
				!strings.Contains(err.Error(), "not a directory") {
				t.Fatalf("materializeWorktreeRegistry() error = %v, want non-directory rejection", err)
			}
		})
	}
}

func TestDockerLaunchReportsWorktreeRegistryCreationFailureBeforeCreate(t *testing.T) {
	root := t.TempDir()
	commonGit := filepath.Join(root, ".git")
	if err := os.WriteFile(commonGit, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	plan := projectOnlyPlan(root)
	plan.WorktreeRegistryDir = filepath.Join(commonGit, "worktrees")
	runner := &fakeCommandRunner{outputs: []commandResult{
		containerNotFound(),
		{output: []byte(`{"runc":{},"sysbox-runc":{}}`)},
		{output: []byte(`[]`)},
	}}

	err := testDocker(runner).Launch(context.Background(), plan, "image", []string{"true"}, launchplan.Options{})
	if err == nil || !strings.Contains(err.Error(), "create protected worktree registry") {
		t.Fatalf("Launch() error = %v, want actionable registry creation failure", err)
	}
	if len(runner.combinedCalls) != 2 {
		t.Fatalf("Docker calls = %#v, want failure before container create", runner.combinedCalls)
	}
}

func TestMaterializeTmpfsTargetsRejectsSymlinkRace(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	target := filepath.Join(root, ".venv")
	if err := os.Symlink(t.TempDir(), target); err != nil {
		t.Fatal(err)
	}
	err := materializeTmpfsTargets([]launchplan.TmpfsMount{{
		Target: target, Mode: projectenv.DefaultTmpfsMode, CreateTarget: true,
	}})
	if err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("materializeTmpfsTargets() error = %v, want symlink rejection", err)
	}
}

func TestDockerLaunchReusesExactRunningContainer(t *testing.T) {
	containerID := strings.Repeat("b", 64)
	plan := simplePlan()
	runner := &fakeCommandRunner{outputs: []commandResult{{
		output: inspectionJSON(t, containerID, true, "running", matchingLabels(t, plan, 1000)),
	}}}
	docker := testDocker(runner)
	docker.AllocateTTY = true
	if err := docker.Launch(context.Background(), plan, "image", []string{"make", "test"}, launchplan.Options{}); err != nil {
		t.Fatalf("Launch() error = %v", err)
	}
	if len(runner.combinedCalls) != 1 {
		t.Fatalf("CombinedOutput calls = %#v, want exact inspect only", runner.combinedCalls)
	}
	assertSessionReadyThenWrappedRun(t, runner.runCalls, containerID, []string{"make", "test"})
	if !containsSequence(runner.runCalls[1], "exec", "--interactive", "--tty") {
		t.Fatalf("exec does not preserve TTY: %#v", runner.runCalls[1])
	}
}

func TestDockerLaunchIgnoresDiagnosticMountLabelsWhenFingerprintMatches(t *testing.T) {
	plan := simplePlan()
	labels := matchingLabels(t, plan, 1000)
	labels[codexHomeLabel] = "/home/developer/other-codex"
	runner := &fakeCommandRunner{outputs: []commandResult{{
		output: inspectionJSON(t, strings.Repeat("7", 64), true, "running", labels),
	}}}
	if err := testDocker(runner).Launch(context.Background(), plan, "image", []string{"true"}, launchplan.Options{}); err != nil {
		t.Fatalf("Launch() error = %v, want fingerprint-controlled reuse", err)
	}
	if len(runner.runCalls) != 2 {
		t.Fatalf("Run calls = %#v, want reuse", runner.runCalls)
	}
}

func TestDockerLaunchRejectsForeignOccupantOfSessionName(t *testing.T) {
	foreignID := strings.Repeat("9", 64)
	plan := simplePlan()
	foreignLabels := matchingLabels(t, plan, 1000)
	foreignLabels[projectPathLabel] = "/other/project"
	runner := &fakeCommandRunner{outputs: []commandResult{
		containerNotFound(),
		{output: []byte(`{"runc":{},"sysbox-runc":{}}`)},
		{output: []byte(`[]`)},
		{output: []byte("Error response from daemon: Conflict. The container name is already in use"), err: fakeExitError{code: 125}},
		{output: inspectionJSON(t, foreignID, true, "running", foreignLabels)},
	}}
	err := testDocker(runner).Launch(context.Background(), plan, "image", []string{"true"}, launchplan.Options{})
	if err == nil || !strings.Contains(err.Error(), testSessionName) ||
		!strings.Contains(err.Error(), foreignID) || !strings.Contains(err.Error(), "/other/project") {
		t.Fatalf("Launch() error = %v, want the occupied name and foreign owner", err)
	}
	if len(runner.combinedCalls) != 4 ||
		!containsSequence(runner.combinedCalls[2], "--name", testSessionName) ||
		len(runner.runCalls) != 0 {
		t.Fatalf("want one create and no exec, got combined calls %v and run calls %v", runner.combinedCalls, runner.runCalls)
	}
}

func TestDockerLaunchReusesSameWorktreeAfterNameConflict(t *testing.T) {
	containerID := strings.Repeat("8", 64)
	plan := simplePlan()
	runner := &fakeCommandRunner{outputs: []commandResult{
		containerNotFound(),
		{output: []byte(`{"runc":{},"sysbox-runc":{}}`)},
		{output: []byte(`[]`)},
		{output: []byte("Error response from daemon: Conflict. The container name is already in use"), err: fakeExitError{code: 125}},
		{output: inspectionJSON(t, containerID, true, "running", matchingLabels(t, plan, 1000))},
	}}
	if err := testDocker(runner).Launch(context.Background(), plan, "image", []string{"true"}, launchplan.Options{}); err != nil {
		t.Fatal(err)
	}
	if len(runner.combinedCalls) != 4 ||
		!containsSequence(runner.combinedCalls[3], "container", "inspect", testSessionName) {
		t.Fatalf("want the conflicting session inspected and no second create, got %v", runner.combinedCalls)
	}
	assertSessionReadyThenWrappedRun(t, runner.runCalls, containerID, []string{"true"})
}

func TestDockerLaunchForceExecDoesNotBypassManagerProtocol(t *testing.T) {
	plan := simplePlan()
	labels := matchingLabels(t, plan, 1000)
	labels[managerProtocolLabel] = "incompatible"
	runner := &fakeCommandRunner{outputs: []commandResult{{
		output: inspectionJSON(t, strings.Repeat("c", 64), true, "running", labels),
	}}}
	err := testDocker(runner).Launch(
		context.Background(), plan, "image", []string{"true"}, launchplan.Options{ForceExec: true},
	)
	if err == nil || !strings.Contains(err.Error(), "refusing session reuse") {
		t.Fatalf("Launch() error = %v, want protocol rejection", err)
	}
}

func TestDockerLaunchExplicitImageBypassesInvalidProjectEnvironment(t *testing.T) {
	root, plan := invalidProjectPlan(t)
	_ = root
	containerID := strings.Repeat("d", 64)
	runner := &fakeCommandRunner{outputs: []commandResult{
		containerNotFound(),
		{output: []byte(`{"runc":{},"sysbox-runc":{}}`)},
		{output: []byte(`[]`)},
		{output: []byte(containerID + "\n")},
	}}
	if err := testDocker(runner).Launch(context.Background(), plan, "image", []string{"true"}, launchplan.Options{ImageOverride: true}); err != nil {
		t.Fatalf("Launch() error = %v", err)
	}
}

func TestDockerLaunchRejectsInvalidProjectEnvironmentWithoutImageOverride(t *testing.T) {
	_, plan := invalidProjectPlan(t)
	runner := &fakeCommandRunner{outputs: []commandResult{containerNotFound()}}
	err := testDocker(runner).Launch(context.Background(), plan, "image", []string{"true"}, launchplan.Options{})
	if err == nil || !strings.Contains(err.Error(), "project Dockerfile") {
		t.Fatalf("Launch() error = %v, want project Dockerfile validation failure", err)
	}
	if len(runner.listCalls) != 1 || len(runner.combinedCalls) != 0 || len(runner.runCalls) != 0 {
		t.Fatalf("invalid context calls = combined %#v run %#v", runner.combinedCalls, runner.runCalls)
	}
}

func TestDockerLaunchBuildsProjectImageAndPinsCreate(t *testing.T) {
	root, contextPath := writeProjectDefinition(t)
	derivedID := "sha256:" + strings.Repeat("b", 64)
	containerID := strings.Repeat("c", 64)
	runner := &fakeCommandRunner{outputs: []commandResult{
		containerNotFound(),
		{output: []byte(`{"runc":{},"sysbox-runc":{}}`)},
		{output: []byte(`[]`)},
		{output: imageInspectionJSON(t, derivedID)},
		{output: []byte(containerID + "\n")},
	}}
	plan := projectOnlyPlan(root)
	docker := testDocker(runner)
	if err := docker.Launch(context.Background(), plan, "base:image", []string{"true"}, launchplan.Options{}); err != nil {
		t.Fatalf("Launch() error = %v", err)
	}
	if len(runner.runCalls) != 3 {
		t.Fatalf("Run calls = %#v, want build, root readiness, and user exec", runner.runCalls)
	}
	build := runner.runCalls[0]
	if !containsSequence(build, "build", "--tag") || build[len(build)-1] != contextPath {
		t.Fatalf("project build call = %#v", build)
	}
	create := runner.combinedCalls[len(runner.combinedCalls)-1]
	if create[len(create)-1] != derivedID {
		t.Fatalf("create image = %q, want immutable derived ID %q", create[len(create)-1], derivedID)
	}
}

func TestDockerLaunchRejectsMissingSysbox(t *testing.T) {
	runner := &fakeCommandRunner{outputs: []commandResult{
		containerNotFound(),
		{output: []byte(`{"runc":{}}`)},
	}}
	err := testDocker(runner).Launch(context.Background(), simplePlan(), "image", []string{"true"}, launchplan.Options{ImageOverride: true})
	if err == nil || !strings.Contains(err.Error(), "sysbox-runc") {
		t.Fatalf("Launch() error = %v, want missing Sysbox runtime", err)
	}
}

func TestValidateConfigurationRejectsInvalidIdentityInputs(t *testing.T) {
	tests := []struct {
		name      string
		hostUser  string
		hostGroup string
		hostHome  string
		want      string
	}{
		{name: "empty user", hostGroup: "developers", hostHome: "/home/developer", want: "host user name is empty"},
		{name: "unsafe group", hostUser: "developer", hostGroup: "bad group", hostHome: "/home/developer", want: "host group name"},
		{name: "relative home", hostUser: "developer", hostGroup: "developers", hostHome: "relative/home", want: "host home directory"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			docker := &DockerLauncher{
				DockerBinary: "docker", CommandRunner: &fakeCommandRunner{}, HostOS: "linux",
				HostUID: 1000, HostGID: 1000, HostUser: test.hostUser, HostGroup: test.hostGroup, HostHome: test.hostHome,
			}
			if err := docker.validateConfiguration(); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("validateConfiguration() error = %v, want %q", err, test.want)
			}
		})
	}
}

func testPlan() launchplan.Plan {
	return planWithCodex("/sources/feature worktree", "/sources/feature worktree/nested", "/home/developer/.codex")
}

func simplePlan() launchplan.Plan {
	return planWithCodex("/project", "/project/nested", "/home/developer/.codex")
}

func testDockerStorage(root string) launchplan.DockerStorage {
	return launchplan.DockerStorage{
		Mode:        projectenv.DockerStorageWorktree,
		Volume:      "agents-safe-docker-test",
		ProjectRoot: root,
	}
}

func projectOnlyPlan(root string) launchplan.Plan {
	worktree := launchplan.BindMount{Source: root, Target: root}
	return launchplan.Plan{
		DockerStorage: testDockerStorage(root),
		ProjectRoot:   root,
		WorkingDir:    root,
		Mounts:        []launchplan.BindMount{worktree},
		Provenance:    []launchplan.MountProvenance{{Mount: worktree, Roles: []projectenv.MountRole{projectenv.RoleWorktree}}},
	}
}

func planWithCodex(root, workingDir, codexHome string) launchplan.Plan {
	primary := launchplan.BindMount{Source: root + "/primary", Target: root + "/primary", ReadOnly: true}
	commonGit := launchplan.BindMount{Source: root + "/common.git", Target: root + "/common.git"}
	worktree := launchplan.BindMount{Source: root, Target: root}
	codex := launchplan.BindMount{Source: codexHome, Target: "/home/developer/.codex"}
	return launchplan.Plan{
		DockerStorage:     testDockerStorage(root),
		ProjectRoot:       root,
		SessionNamePrefix: "agents-safe-" + filepath.Base(root) + "-",
		WorkingDir:        workingDir,
		Mounts:            []launchplan.BindMount{primary, commonGit, worktree, codex},
		TmpfsMounts: []launchplan.TmpfsMount{{
			Target: filepath.Join(root, ".venv"), Mode: projectenv.DefaultTmpfsMode,
		}},
		Provenance: []launchplan.MountProvenance{
			{Mount: primary, Roles: []projectenv.MountRole{projectenv.RolePrimaryCheckout}},
			{Mount: commonGit, Roles: []projectenv.MountRole{projectenv.RoleCommonGitDir}},
			{Mount: worktree, Roles: []projectenv.MountRole{projectenv.RoleWorktree}},
			{Mount: codex, Roles: []projectenv.MountRole{projectenv.RoleCodexHome}},
		},
	}
}

func invalidProjectPlan(t *testing.T) (string, launchplan.Plan) {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, projectenv.Directory), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", filepath.Join(root, projectenv.Directory, projectenv.DockerfileName)); err != nil {
		t.Fatal(err)
	}
	return root, projectOnlyPlan(root)
}

func testDocker(runner dockercli.Runner) *DockerLauncher {
	return &DockerLauncher{
		DockerBinary: "docker", CommandRunner: runner, HostOS: "linux", Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard,
		HostUID: 1000, HostGID: 1000, HostUser: "developer", HostGroup: "developers", HostHome: "/home/developer",
		LookupEnv: func(string) (string, bool) { return "", false },
	}
}

// hostLauncher supplies only the identity request builders need. The fourth argument is retained
// at the test boundary while host Git is now a resolved plan role rather than launcher state.
func hostLauncher(hostUID, hostGID int, hostHome, _ string) *DockerLauncher {
	return &DockerLauncher{HostUID: hostUID, HostGID: hostGID, HostUser: "developer", HostGroup: "developers", HostHome: hostHome}
}

// testSessionName is the Docker name scripted inspections report for an existing session.
const testSessionName = "agents-safe-project-cfebb0"

func matchingLabels(t *testing.T, plan launchplan.Plan, hostUID int) map[string]string {
	t.Helper()
	fingerprint, err := creationFingerprint(plan, "image", false, !plan.HostMCPChannel, false)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		managedLabel: managedLabelValue, projectPathLabel: plan.ProjectRoot, hostUIDLabel: strconv.Itoa(hostUID),
		managerProtocolLabel: session.ProtocolVersion, codexHomeLabel: mountRoleLabel(plan, projectenv.RoleCodexHome),
		personalSkillsLabel: mountRoleLabel(plan, projectenv.RolePersonalSkills), hostMCPLabel: "absent",
		launchConfigLabel: fingerprint,
	}
}

func assertLabel(t *testing.T, args []string, name, want string) {
	t.Helper()
	target := name + "=" + want
	for index, arg := range args {
		if arg == "--label" && index+1 < len(args) && args[index+1] == target {
			return
		}
	}
	t.Fatalf("args missing --label %q: %#v", target, args)
}

func inspectionJSON(t *testing.T, containerID string, running bool, status string, labels map[string]string) []byte {
	t.Helper()
	inspection := dockercli.ContainerInspection{ID: containerID, Name: "/" + testSessionName}
	inspection.Config.Labels = labels
	inspection.State.Running = running
	inspection.State.Status = status
	return encodeInspection(t, inspection)
}

func imageInspectionJSON(t *testing.T, imageID string) []byte {
	t.Helper()
	inspection := dockercli.ImageInspection{ID: imageID, Architecture: runtime.GOARCH}
	inspection.Config.Entrypoint = []string{"/usr/bin/tini", "--", "/usr/local/bin/agents-safe-session"}
	inspection.Config.Command = []string{"serve"}
	inspection.Config.Environment = []string{"DOCKER_HOST=unix:///var/run/docker.sock"}
	data, err := json.Marshal([]dockercli.ImageInspection{inspection})
	if err != nil {
		t.Fatalf("marshal image inspection: %v", err)
	}
	return data
}

func writeProjectDefinition(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	contextPath := filepath.Join(root, projectenv.Directory)
	if err := os.Mkdir(contextPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contextPath, projectenv.DockerfileName), []byte("ARG AGENTS_SAFE_BASE\nFROM ${AGENTS_SAFE_BASE}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	discovered, err := projectenv.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, discovered
}

func containerNotFound() commandResult {
	return commandResult{output: []byte("Error: No such container: codex-safe-test"), err: fakeExitError{code: 1}}
}

func containsSequence(values []string, sequence ...string) bool {
	for index := range values {
		if index+len(sequence) <= len(values) && reflect.DeepEqual(values[index:index+len(sequence)], sequence) {
			return true
		}
	}
	return false
}

func assertWrappedRun(t *testing.T, calls [][]string, containerID string, command []string) {
	t.Helper()
	if len(calls) != 1 {
		t.Fatalf("Run calls = %#v, want one", calls)
	}
	wantSuffix := append([]string{containerID, "agents-safe-session", "run", "--"}, command...)
	if len(calls[0]) < len(wantSuffix) || !reflect.DeepEqual(calls[0][len(calls[0])-len(wantSuffix):], wantSuffix) {
		t.Fatalf("wrapped exec = %#v, want suffix %#v", calls[0], wantSuffix)
	}
}

func assertColdSessionReadyThenWrappedRun(t *testing.T, calls [][]string, containerID string, command []string) {
	assertSessionReadyThenWrappedRun(t, calls, containerID, command)
}

func assertSessionReadyThenWrappedRun(t *testing.T, calls [][]string, containerID string, command []string) {
	t.Helper()
	if len(calls) != 2 {
		t.Fatalf("Run calls = %#v, want root readiness then user command", calls)
	}
	ready := calls[0]
	if !containsSequence(ready, "exec", "--user", "0:0", "--workdir", "/project/nested", containerID,
		"agents-safe-session", "wait-ready") {
		t.Fatalf("readiness exec = %#v", ready)
	}
	assertWrappedRun(t, calls[1:], containerID, command)
}

type commandResult struct {
	output []byte
	err    error
}

type fakeCommandRunner struct {
	listCalls     [][]string
	listResult    commandResult
	volumeCalls   [][]string
	volumeError   error
	psCalls       [][]string
	psOutput      string
	psError       error
	outputs       []commandResult
	combinedCalls [][]string
	runCalls      [][]string
	runErrors     []error
	// beforeCombined, when set, observes each combined-output call before it is answered.
	beforeCombined func(arguments []string)
}

func (runner *fakeCommandRunner) CombinedOutput(_ context.Context, name string, arguments ...string) ([]byte, error) {
	if len(arguments) >= 2 && arguments[0] == "volume" && arguments[1] == "create" {
		runner.volumeCalls = append(runner.volumeCalls, append([]string{name}, arguments...))
		return nil, runner.volumeError
	}
	if len(arguments) >= 2 && arguments[0] == "container" && arguments[1] == "ls" {
		runner.listCalls = append(runner.listCalls, append([]string{name}, arguments...))
		if runner.listResult.output != nil || runner.listResult.err != nil {
			return runner.listResult.output, runner.listResult.err
		}
		return runner.listScriptedSession(arguments), nil
	}
	if len(arguments) >= 1 && arguments[0] == "ps" {
		runner.psCalls = append(runner.psCalls, append([]string{name}, arguments...))
		return []byte(runner.psOutput), runner.psError
	}
	runner.combinedCalls = append(runner.combinedCalls, append([]string{name}, arguments...))
	if runner.beforeCombined != nil {
		runner.beforeCombined(arguments)
	}
	if len(runner.outputs) == 0 {
		return nil, errors.New("unexpected CombinedOutput call")
	}
	result := runner.outputs[0]
	runner.outputs = runner.outputs[1:]
	return result.output, result.err
}

// listScriptedSession answers a label lookup the way Docker would for the scripted daemon state. A queued
// "No such container" is consumed as an absent session. A queued container inspection is listed when its labels
// pass every filter and is left queued for the inspect that follows.
func (runner *fakeCommandRunner) listScriptedSession(arguments []string) []byte {
	if len(runner.outputs) == 0 {
		return nil
	}
	next := runner.outputs[0]
	if next.err != nil && strings.Contains(string(next.output), "No such container") {
		runner.outputs = runner.outputs[1:]
		return nil
	}
	var inspections []dockercli.ContainerInspection
	if next.err != nil || json.Unmarshal(next.output, &inspections) != nil || len(inspections) != 1 {
		return nil
	}
	var filters []dockercli.KeyValue
	for index, argument := range arguments {
		if argument == "--filter" && index+1 < len(arguments) {
			key, value, _ := strings.Cut(strings.TrimPrefix(arguments[index+1], "label="), "=")
			filters = append(filters, dockercli.KeyValue{Key: key, Value: value})
		}
	}
	if _, _, mismatch := labelMismatch(inspections[0].Config.Labels, filters); mismatch {
		return nil
	}
	return []byte(inspections[0].ID + "\n")
}

func (runner *fakeCommandRunner) Run(_ context.Context, name string, arguments []string, _ io.Reader, _ io.Writer, _ io.Writer) error {
	runner.runCalls = append(runner.runCalls, append([]string{name}, arguments...))
	if len(runner.runErrors) == 0 {
		return nil
	}
	err := runner.runErrors[0]
	runner.runErrors = runner.runErrors[1:]
	return err
}

type fakeExitError struct{ code int }

func (err fakeExitError) Error() string { return "exit failure" }
func (err fakeExitError) ExitCode() int { return err.code }

func TestColdCreateMaterializesOMPLeaseDir(t *testing.T) {
	containerID := strings.Repeat("6", 64)
	ompDir := t.TempDir()
	lease := filepath.Join(ompDir, "run", "session-owners")
	plan := projectOnlyPlan(t.TempDir())
	plan.OMPLeaseDir = lease
	runner := &fakeCommandRunner{outputs: []commandResult{
		containerNotFound(),
		{output: []byte(`{"runc":{},"sysbox-runc":{}}`)},
		{output: []byte(`[]`)},
		{output: []byte(containerID + "\n")},
	}}
	if err := testDocker(runner).Launch(
		context.Background(), plan, "image", []string{"true"}, launchplan.Options{},
	); err != nil {
		t.Fatalf("Launch() error = %v", err)
	}
	for _, dir := range []string{filepath.Dir(lease), lease} {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Fatalf("%q = %v, %v, want a 0700 directory", dir, info, err)
		}
	}
}

func TestMaterializeOMPLeaseDir(t *testing.T) {
	t.Parallel()
	t.Run("creates both components 0700", func(t *testing.T) {
		t.Parallel()
		dir := filepath.Join(t.TempDir(), "run", "session-owners")
		if err := materializeOMPLeaseDir(dir); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{filepath.Dir(dir), dir} {
			if info, err := os.Lstat(path); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
				t.Fatalf("%q = %v, %v, want 0700 directory", path, info, err)
			}
		}
	})
	t.Run("keeps existing parent mode and siblings", func(t *testing.T) {
		t.Parallel()
		run := filepath.Join(t.TempDir(), "run")
		if err := os.Mkdir(run, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(run, 0o755); err != nil {
			t.Fatal(err)
		}
		sibling := filepath.Join(run, "daemon.sock")
		if err := os.WriteFile(sibling, []byte("live"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := materializeOMPLeaseDir(filepath.Join(run, "session-owners")); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Lstat(run); err != nil || info.Mode().Perm() != 0o755 {
			t.Fatalf("run = %v, %v, want mode 0755 kept", info, err)
		}
		if data, err := os.ReadFile(sibling); err != nil || string(data) != "live" {
			t.Fatalf("sibling = %q, %v, want untouched", data, err)
		}
	})
	for _, component := range []string{"run", "session-owners"} {
		for _, kind := range []string{"symlink", "file"} {
			t.Run(kind+" at "+component, func(t *testing.T) {
				t.Parallel()
				base := t.TempDir()
				dir := filepath.Join(base, "run", "session-owners")
				path := filepath.Join(base, "run")
				if component == "session-owners" {
					if err := os.Mkdir(path, 0o700); err != nil {
						t.Fatal(err)
					}
					path = dir
				}
				if kind == "symlink" {
					target := filepath.Join(base, "elsewhere")
					if err := os.Mkdir(target, 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(target, path); err != nil {
						t.Fatal(err)
					}
				} else if err := os.WriteFile(path, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := materializeOMPLeaseDir(dir); err == nil {
					t.Fatal("materializeOMPLeaseDir() succeeded, want an error")
				}
			})
		}
	}
}
