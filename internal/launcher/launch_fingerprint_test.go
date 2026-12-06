package launcher

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/hostmcp"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

func TestCreationFingerprintCoversOnlyCreationTimeFields(t *testing.T) {
	plan := testPlan()
	endpoints := hostmcp.Set{Endpoints: []hostmcp.Endpoint{{Host: "localhost", Port: 8080, Names: []string{"idea"}}}}
	base := mustCreationFingerprint(t, plan, "image:one", false, false, false, endpoints)

	mutations := []struct {
		name              string
		plan              launchplan.Plan
		image             string
		imageOverride     bool
		noHostPorts       bool
		useHostPythonVenv bool
		endpoints         hostmcp.Set
	}{
		{name: "image reference", plan: plan, image: "image:two", endpoints: endpoints},
		{name: "image override", plan: plan, image: "image:one", imageOverride: true, endpoints: endpoints},
		{name: "mount", plan: changedMountPlan(plan), image: "image:one", endpoints: endpoints},
		{name: "host MCP policy", plan: plan, image: "image:one", noHostPorts: true, endpoints: endpoints},
		{name: "host virtual environment policy", plan: plan, image: "image:one", useHostPythonVenv: true, endpoints: endpoints},
		{name: "endpoint", plan: plan, image: "image:one", endpoints: hostmcp.Set{Endpoints: []hostmcp.Endpoint{{Host: "localhost", Port: 8081}}}},
		{name: "dependency cache", plan: planWithCache(plan), image: "image:one", endpoints: endpoints},
		{name: "uv cache", plan: planWithUVCache(plan), image: "image:one", endpoints: endpoints},
		{name: "tmpfs mount", plan: planWithTmpfsMount(plan), image: "image:one", endpoints: endpoints},
	}
	for _, mutation := range mutations {
		t.Run(mutation.name, func(t *testing.T) {
			if got := mustCreationFingerprint(
				t, mutation.plan, mutation.image, mutation.imageOverride, mutation.noHostPorts, mutation.useHostPythonVenv, mutation.endpoints,
			); got == base {
				t.Fatalf("fingerprint = %q, want change from %q", got, base)
			}
		})
	}

	commandOnly := plan
	commandOnly.WorkingDir = "/another/invocation/directory"
	commandOnly.HostMCPChannel = !plan.HostMCPChannel
	commandOnly.Provenance = nil
	if got := mustCreationFingerprint(t, commandOnly, "image:one", false, false, false,
		hostmcp.Set{Endpoints: []hostmcp.Endpoint{{Host: "localhost", Port: 8080, Names: []string{"renamed"}}}}); got != base {
		t.Fatalf("non-creation fields changed fingerprint = %q, want %q", got, base)
	}

	materialized := planWithTmpfsMount(plan)
	beforeCreate := materialized
	beforeCreate.TmpfsMounts = append([]launchplan.TmpfsMount(nil), materialized.TmpfsMounts...)
	beforeCreate.TmpfsMounts[0].CreateTarget = true
	if got, want := mustCreationFingerprint(t, beforeCreate, "image:one", false, false, false, endpoints),
		mustCreationFingerprint(t, materialized, "image:one", false, false, false, endpoints); got != want {
		t.Fatalf("one-time target materialization changed fingerprint = %q, want %q", got, want)
	}
}

func TestCreationFingerprintIncludesSchemaVersionNine(t *testing.T) {
	plan := testPlan()
	got := mustCreationFingerprint(t, plan, "image", false, false, false, hostmcp.Set{})
	if launchConfigSchemaVersion != 9 || got == "" {
		t.Fatalf("schema/fingerprint = %d/%q", launchConfigSchemaVersion, got)
	}
}

func TestCreationFingerprintChangesOnceWhenRegistryGuardIsAdded(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		before     []launchplan.BindMount
		guardMount []launchplan.BindMount
	}{
		{
			name:   "regular checkout",
			before: []launchplan.BindMount{{Source: "/repo", Target: "/repo"}},
			guardMount: []launchplan.BindMount{{
				Source: "/repo/.git/worktrees", Target: "/repo/.git/worktrees", ReadOnly: true,
			}},
		},
		{
			name: "linked worktree",
			before: []launchplan.BindMount{
				{Source: "/repo", Target: "/repo", ReadOnly: true},
				{Source: "/repo/.git", Target: "/repo/.git"},
				{Source: "/feature", Target: "/feature"},
			},
			guardMount: []launchplan.BindMount{
				{Source: "/repo/.git/worktrees", Target: "/repo/.git/worktrees", ReadOnly: true},
				{Source: "/repo/.git/worktrees/feature", Target: "/repo/.git/worktrees/feature"},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			before := launchplan.Plan{ProjectRoot: "/feature", Mounts: test.before}
			after := before
			after.Mounts = append(append([]launchplan.BindMount(nil), test.before...), test.guardMount...)
			beforeFingerprint := mustCreationFingerprint(t, before, "image", false, false, false, hostmcp.Set{})
			afterFingerprint := mustCreationFingerprint(t, after, "image", false, false, false, hostmcp.Set{})
			if beforeFingerprint == afterFingerprint {
				t.Fatalf("fingerprint = %q before and after derived registry guard", afterFingerprint)
			}
		})
	}
}

func TestCreationFingerprintIgnoresWorktreeRegistryHostState(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	commonGit := filepath.Join(root, ".git")
	registry := filepath.Join(commonGit, "worktrees")
	if err := os.Mkdir(commonGit, 0o755); err != nil {
		t.Fatal(err)
	}
	plan := launchplan.Plan{
		ProjectRoot: root,
		Mounts: []launchplan.BindMount{
			{Source: root, Target: root},
			{Source: registry, Target: registry, ReadOnly: true},
		},
		WorktreeRegistryDir: registry,
	}
	want := mustCreationFingerprint(t, plan, "image", false, false, false, hostmcp.Set{})
	assertFingerprint := func(state string) {
		t.Helper()
		if got := mustCreationFingerprint(t, plan, "image", false, false, false, hostmcp.Set{}); got != want {
			t.Fatalf("%s registry fingerprint = %q, want %q", state, got, want)
		}
	}
	assertFingerprint("absent")
	if err := os.Mkdir(registry, 0o755); err != nil {
		t.Fatal(err)
	}
	assertFingerprint("materialized")
	entry := filepath.Join(registry, "feature")
	if err := os.Mkdir(entry, 0o755); err != nil {
		t.Fatal(err)
	}
	assertFingerprint("populated")
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(registry); err != nil {
		t.Fatal(err)
	}
	assertFingerprint("host-pruned")
}

func TestCreationFingerprintKeepsVersionNineBaselines(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		plan launchplan.Plan
		want string
	}{
		{name: "empty", plan: testPlan(), want: "a909cc4d3f27c79b4adf8f7f5040ab344dddf0911ae40307c3c76a5550d857ff"},
		{name: "go only", plan: planWithCache(testPlan()), want: "4628cb20ebeab073b1588364416b04d259501e62b81da1d0a166b9ea49ec5fbd"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := mustCreationFingerprint(t, test.plan, "image", false, false, false, hostmcp.Set{}); got != test.want {
				t.Fatalf("fingerprint = %q, want version-9 baseline %q", got, test.want)
			}
		})
	}
}

func TestCreationFingerprintDistinguishesOwnedTmpfsMask(t *testing.T) {
	t.Parallel()
	// Owned fixes ownership and executability of a tmpfs mask at creation, so toggling only that bit must
	// change the digest: a session holding a root-owned, noexec mask must not be reused as a virtual
	// environment. See fingerprintTmpfsMount.Owned.
	scratch := planWithTmpfsMount(testPlan())
	owned := planWithTmpfsMount(testPlan())
	owned.TmpfsMounts[0].Owned = true
	if scratch.TmpfsMounts[0].Owned {
		t.Fatal("baseline tmpfs mask should be unowned scratch")
	}
	scratchPrint := mustCreationFingerprint(t, scratch, "image", false, false, false, hostmcp.Set{})
	ownedPrint := mustCreationFingerprint(t, owned, "image", false, false, false, hostmcp.Set{})
	if scratchPrint == ownedPrint {
		t.Fatalf("fingerprints match despite differing Owned bit: %q", ownedPrint)
	}
}

func TestDockerLaunchRejectsFingerprintMismatchBeforePreflight(t *testing.T) {
	plan := simplePlan()
	containerID := strings.Repeat("b", 64)
	containerName := mustContainerName(t, 1000, plan.ProjectRoot)
	labels := matchingLabels(t, plan, 1000)
	labels[launchConfigLabel] = strings.Repeat("f", 64)
	runner := &fakeCommandRunner{outputs: []commandResult{{
		output: inspectionJSON(t, containerID, true, "running", labels),
	}}}
	err := testDocker(runner).Launch(context.Background(), plan, "image", []string{"true"}, launchplan.Options{})
	if err == nil || !strings.Contains(err.Error(), "creation fingerprint") ||
		!strings.Contains(err.Error(), "finish the active session") || !strings.Contains(err.Error(), "--force-exec") {
		t.Fatalf("Launch() error = %v, want fingerprint mismatch", err)
	}
	if !strings.Contains(err.Error(), containerName) || !strings.Contains(err.Error(), containerID) {
		t.Fatalf("Launch() error = %v, want container name %q and ID %q", err, containerName, containerID)
	}
	var mismatch *launchConfigMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("Launch() error = %T, want launchConfigMismatchError", err)
	}
	if mismatch.containerName != containerName || mismatch.containerID != containerID {
		t.Fatalf("mismatch container = %q/%q, want %q/%q", mismatch.containerName, mismatch.containerID, containerName, containerID)
	}
	if len(runner.combinedCalls) != 1 || len(runner.runCalls) != 0 {
		t.Fatalf("mismatch reached Docker lifecycle: combined %#v run %#v", runner.combinedCalls, runner.runCalls)
	}
}

func TestDockerLaunchForceExecReusesFingerprintMismatch(t *testing.T) {
	plan := planWithCache(simplePlan())
	containerID := strings.Repeat("b", 64)
	labels := matchingLabels(t, plan, 1000)
	runningFingerprint := strings.Repeat("f", 64)
	labels[launchConfigLabel] = runningFingerprint
	runner := &fakeCommandRunner{outputs: []commandResult{{
		output: inspectionJSON(t, containerID, true, "running", labels),
	}}}
	docker := testDocker(runner)
	stderr := new(strings.Builder)
	docker.Stderr = stderr

	if err := docker.Launch(
		context.Background(), plan, "image", []string{"true"}, launchplan.Options{ForceExec: true},
	); err != nil {
		t.Fatalf("Launch() error = %v", err)
	}
	assertSessionReadyThenWrappedRun(t, runner.runCalls, containerID, []string{"true"})
	if !containsSequence(runner.runCalls[1], "--env", "GOCACHE=/host/cache") {
		t.Fatalf("forced exec = %#v, want ordinary current-plan environment", runner.runCalls[1])
	}
	warning := stderr.String()
	if !strings.Contains(warning, "--force-exec") ||
		!strings.Contains(warning, runningFingerprint) ||
		!strings.Contains(warning, "existing creation-time configuration remains in effect") {
		t.Fatalf("warning = %q, want forced mismatch details", warning)
	}
	if got := strings.Count(warning, "creation fingerprint mismatch"); got != 1 {
		t.Fatalf("warning count = %d, want one; warning = %q", got, warning)
	}
}

func mustCreationFingerprint(
	t *testing.T,
	plan launchplan.Plan,
	image string,
	imageOverride bool,
	noHostPorts bool,
	useHostPythonVenv bool,
	endpoints hostmcp.Set,
) string {
	t.Helper()
	fingerprint, err := creationFingerprint(plan, image, imageOverride, noHostPorts, useHostPythonVenv, endpoints)
	if err != nil {
		t.Fatal(err)
	}
	return fingerprint
}

func changedMountPlan(plan launchplan.Plan) launchplan.Plan {
	changed := plan
	changed.Mounts = append([]launchplan.BindMount(nil), plan.Mounts...)
	changed.Mounts[0].Source = "/different/source"
	return changed
}

func planWithCache(plan launchplan.Plan) launchplan.Plan {
	changed := plan
	changed.DependencyCaches = []launchplan.DependencyCache{{
		Kind: projectenv.DependencyCacheGoBuild, Source: "/physical/cache", Target: "/host/cache",
	}}
	changed.Mounts = append(changed.Mounts, launchplan.BindMount{Source: "/physical/cache", Target: "/host/cache"})
	return changed
}

func planWithUVCache(plan launchplan.Plan) launchplan.Plan {
	changed := plan
	changed.DependencyCaches = []launchplan.DependencyCache{{
		Kind: projectenv.DependencyCacheUV, Source: "/physical/uv", Target: "/host/cache/uv",
	}}
	changed.Mounts = append(changed.Mounts, launchplan.BindMount{Source: "/physical/uv", Target: "/host/cache/uv"})
	return changed
}

func planWithTmpfsMount(plan launchplan.Plan) launchplan.Plan {
	changed := plan
	changed.TmpfsMounts = []launchplan.TmpfsMount{{Target: "/project/.venv-dev", Mode: projectenv.DefaultTmpfsMode}}
	return changed
}

func TestCreationFingerprintRejectsUnknownDependencyCacheKind(t *testing.T) {
	plan := testPlan()
	plan.DependencyCaches = []launchplan.DependencyCache{{Kind: "future", Source: "/physical/cache", Target: "/host/cache"}}
	if _, err := creationFingerprint(plan, "image", false, false, false, hostmcp.Set{}); err == nil {
		t.Fatal("creationFingerprint() accepted unknown cache kind")
	}
}
