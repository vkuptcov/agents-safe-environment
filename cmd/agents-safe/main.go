// Command agents-safe runs a requested command in the isolated project environment.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"text/tabwriter"

	"github.com/spf13/pflag"

	"github.com/vkuptcov/agents-safe-environment/internal/cli"
	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launchcli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/dockercli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

const usage = `Usage: agents-safe init [--project PATH] [--update]
       agents-safe show [--project PATH]
       agents-safe [--project PATH] [--image REF] [--no-host-ports] [--use-host-python-venv] [--keep-container] [--docker-storage MODE] [--force-exec] [--] COMMAND [ARG...]

Run a command for the current Git project inside an ephemeral Sysbox container.
Options must appear before COMMAND; COMMAND is executed directly without a shell.

The init command creates local .agents-safe templates without modifying the root .gitignore.
Use agents-safe -- init to execute a container command named init.

The show command prints the session container state, its bridge IP, and the TCP and UDP services reachable from the host.
Use agents-safe -- show to execute a container command named show.

  --no-host-ports  Disable host forwarding: no product config read, no ports, no relay, no mount.
  --use-host-python-venv Expose project-local host Python virtual environments instead of masking them.
  --docker-storage MODE  Nested Docker storage: branch (default), project, or shared.
  --keep-container Keep the session container after it stops; the next launch restarts it instead of creating a new one.
  --force-exec   Execute in the owned running container despite a creation fingerprint mismatch.
  --image        Explicitly select an image and bypass automatic .agents-safe/Dockerfile selection.`

const initUsage = `Usage: agents-safe init [--project PATH] [--host-caches=auto|none|go_build,go_modules,uv] [--update]

Create missing .agents-safe/Dockerfile.sample, .agents-safe/common.toml, .agents-safe/config.toml, and
.agents-safe/.gitignore files at the selected Git worktree root. common.toml holds portable settings shared by every
worktree and is trackable; config.toml holds host-specific mounts and caches and may override any common.toml value.
--host-caches defaults to auto and snapshots existing host Go and uv caches only for a newly created config.toml.
Init may also propose [host_ports] entries from loopback addresses in host OMP configuration and writes them into a
newly created config.toml. For an existing config.toml, init lists the mount roles this host offers that the file
lacks and the new OMP host ports, and never rewrites it; --update appends them to the file instead.
Initialization does not construct a Docker launcher or modify the root .gitignore.`

const showUsage = `Usage: agents-safe show [--project PATH]

Print the state of the session container for the selected Git worktree. For a running session, also print its bridge IP
and the TCP and UDP services reachable from the host at <session-IP>:<port>.`

type initializationResult struct {
	projectenv.Initialization
	Caches      []projectenv.DependencyCacheConfig
	Diagnostics []string
	Warnings    []string
	// Ports is the OMP host port proposal written into a new config.toml.
	Ports launchcli.OMPPortProposal
	// Update is what an existing config.toml lacks: listed by plain init, written by --update.
	Update launchcli.ConfigUpdate
}

// initOptions are the init flags the initializer acts on.
type initOptions struct {
	Selection launchcli.HostCacheSelection
	// Update applies the available configuration updates to an existing config.toml.
	Update bool
}

type commandDependencies struct {
	discover      func(context.Context, string) (gitproject.Project, error)
	resolveConfig func(gitproject.Project, string, launchplan.Overrides) (cli.ResolvedConfig, error)
	initialize    func(context.Context, gitproject.Project, initOptions) (initializationResult, error)
	newLauncher   func(string) (cli.Launcher, error)
	showSession   func(context.Context, gitproject.Project) (launcher.SessionReport, error)
}

// config returns the agents-safe launcher configuration. It is a function so tests can drive the
// same command policy the binary uses.
func config() cli.Config {
	return cli.Config{
		Name:         "agents-safe",
		DefaultImage: launcher.DefaultImage,
		Usage:        usage,
		// agents-safe requires a command; every argument stays a separate argv element and runs
		// directly through the session wrapper without a shell.
		ValidateInvocation: func(args []string) error {
			if len(args) == 0 {
				return errors.New("command is required")
			}
			return nil
		},
		BuildCommand: func(_ []string, args []string) []string { return args },
	}
}

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, productionDependencies()))
}

func productionDependencies() commandDependencies {
	return commandDependencies{
		discover:      gitproject.Discover,
		resolveConfig: launchcli.ResolveConfig,
		initialize:    initializer(launcher.ResolveHostEnvironment, os.LookupEnv),
		newLauncher: func(hostHome string) (cli.Launcher, error) {
			return launcher.NewDockerLauncher(hostHome)
		},
		showSession: func(ctx context.Context, project gitproject.Project) (launcher.SessionReport, error) {
			client := dockercli.New("docker", dockercli.NewProcessRunner())
			return launcher.ShowSession(ctx, client, os.Getuid(), project.WorktreeRoot)
		},
	}
}

// The two writers of init. They are variables only so a test can make them fail as a read-only file system does.
var (
	initializeLazy    = projectenv.InitializeLazy
	applyConfigUpdate = launchcli.ApplyConfigUpdate
	checkUpdateTarget = projectenv.CheckNotReadOnly
)

// initializer creates the missing project-environment files. Each provider runs only for its missing file and
// shares one host snapshot; cache discovery runs solely for a missing config.toml. A new config.toml receives the
// proposed OMP host ports; for an existing one the available updates are detected and, with --update, applied.
// Under --update a write that fails on a read-only file system, as inside a session, says to run it on the host.
func initializer(
	resolveHostEnvironment func() (launcher.HostEnvironment, error),
	lookupEnv func(string) (string, bool),
) func(context.Context, gitproject.Project, initOptions) (initializationResult, error) {
	return func(
		ctx context.Context,
		project gitproject.Project,
		options initOptions,
	) (_ initializationResult, err error) {
		if options.Update {
			defer func() { err = projectenv.ReadOnlyUpdateError(err) }()
		}
		result := initializationResult{}
		resolveHost := sync.OnceValues(resolveHostEnvironment)
		portable := func() (projectenv.ProjectConfig, error) {
			host, err := resolveHost()
			if err != nil {
				return projectenv.ProjectConfig{}, err
			}
			return launcher.DefaultProjectConfig(project, host, launcher.DefaultImage)
		}
		local := func() (projectenv.ProjectConfig, error) {
			host, err := resolveHost()
			if err != nil {
				return projectenv.ProjectConfig{}, err
			}
			config, resolution, err := launchcli.GenerateDefaultConfig(
				ctx, project, host, launcher.DefaultImage, options.Selection)
			if err != nil {
				return projectenv.ProjectConfig{}, err
			}
			result.Caches = resolution.Caches
			result.Diagnostics = resolution.Diagnostics
			result.Warnings = resolution.Warnings
			result.Ports, err = launchcli.ProposeGeneratedHostPorts(project, host, config, lookupEnv)
			if err != nil {
				return projectenv.ProjectConfig{}, err
			}
			if result.Ports.Section != nil {
				config.HostPorts = result.Ports.Section
			}
			return config, nil
		}
		initialization, err := initializeLazy(project.WorktreeRoot, portable, local)
		if err != nil {
			return initializationResult{}, err
		}
		result.Initialization = initialization
		if initialization.CreatedConfig {
			return result, nil
		}
		if options.Update {
			// Inside a session .agents-safe is read-only: say so before validation can fail for another reason.
			if err := checkUpdateTarget(project.WorktreeRoot); err != nil {
				return initializationResult{}, err
			}
		}
		host, err := resolveHost()
		if err != nil {
			if options.Update {
				return initializationResult{}, err
			}
			// Without a host there is nothing to offer and no OMP state to read, so no port was hidden.
			return result, nil
		}
		if result.Update, err = launchcli.DetectConfigUpdate(project, host, lookupEnv); err != nil {
			return initializationResult{}, err
		}
		if options.Update {
			if err := applyConfigUpdate(result.Update); err != nil {
				return initializationResult{}, err
			}
		}
		return result, nil
	}
}

func run(
	ctx context.Context,
	args []string,
	stdout io.Writer,
	stderr io.Writer,
	dependencies commandDependencies,
) int {
	if len(args) > 0 && args[0] == "init" {
		return runInit(ctx, args[1:], stdout, stderr, dependencies)
	}

	if len(args) > 0 && args[0] == "show" {
		return runShow(ctx, args[1:], stdout, stderr, dependencies)
	}

	return cli.Run(
		ctx,
		config(),
		args,
		stdout,
		stderr,
		cli.Dependencies{
			Discover:      dependencies.discover,
			ResolveConfig: dependencies.resolveConfig,
			NewLauncher:   dependencies.newLauncher,
		},
	)
}

func runInit(
	ctx context.Context,
	args []string,
	stdout io.Writer,
	stderr io.Writer,
	dependencies commandDependencies,
) int {
	flags := pflag.NewFlagSet("agents-safe init", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.SetInterspersed(false)
	projectPath := flags.String("project", ".", "Git project path")
	hostCaches := flags.String("host-caches", "auto", "Host caches: auto, none, or go_build,go_modules,uv")
	update := flags.Bool("update", false, "Add what an existing config.toml lacks")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			fmt.Fprintln(stdout, initUsage)
			return 0
		}
		fmt.Fprintf(stderr, "agents-safe init: %v\n", err)
		fmt.Fprintln(stderr, initUsage)
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(stderr, "agents-safe init: positional arguments are not supported")
		fmt.Fprintln(stderr, initUsage)
		return 2
	}
	selection, err := launchcli.ParseHostCacheSelection(*hostCaches)
	if err != nil {
		fmt.Fprintf(stderr, "agents-safe init: %v\n", err)
		return 2
	}

	project, err := dependencies.discover(ctx, *projectPath)
	if err != nil {
		fmt.Fprintf(stderr, "agents-safe init: %v\n", err)
		return 1
	}
	result, err := dependencies.initialize(ctx, project, initOptions{Selection: selection, Update: *update})
	if err != nil {
		fmt.Fprintf(stderr, "agents-safe init: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Initialized %s\n", result.Path)
	if result.CreatedCommon {
		fmt.Fprintln(stdout, "Created common.toml with portable defaults; commit it to share them across worktrees.")
	} else {
		fmt.Fprintln(stdout, "Existing common.toml preserved.")
	}
	if !result.CreatedConfig {
		if !*update {
			fmt.Fprintln(stdout, "Existing config.toml preserved; host cache snapshot unchanged.")
		}
		for _, dropped := range result.Update.Dropped {
			fmt.Fprintf(stdout, "mount role %q cannot be added: %s\n", dropped.Role, dropped.Cause)
		}
		printOMPPortNotes(stdout, stderr, result.Update.Ports)
		if *update {
			printAppliedUpdate(stdout, result.Update)
		} else {
			printAvailableUpdate(stdout, result.Update)
		}
		return 0
	}
	if len(result.Caches) == 0 && selection.Auto {
		fmt.Fprintln(stdout, "No existing shared read-write host dependency caches detected")
	}
	for _, diagnostic := range result.Diagnostics {
		fmt.Fprintf(stderr, "agents-safe init: %s\n", diagnostic)
	}
	for _, warning := range result.Warnings {
		fmt.Fprintf(stderr, "agents-safe init: warning: %s\n", warning)
	}
	for _, cache := range result.Caches {
		fmt.Fprintf(stdout, "Host dependency cache: %s  %s  shared_rw\n", cache.Kind, cache.Source)
	}
	printOMPPortNotes(stdout, stderr, result.Ports)
	if len(result.Ports.Added) != 0 {
		added := make([]string, 0, len(result.Ports.Added))
		for _, port := range result.Ports.Added {
			added = append(added, fmt.Sprintf("%s = %d (%s)", port.Name, port.Port, port.Source))
		}
		fmt.Fprintf(stdout, "Host ports from OMP configuration: %s\n", strings.Join(added, ", "))
		if result.Ports.FromCommon {
			fmt.Fprintln(stdout, "The config.toml [host_ports] section "+commonOverrideNote+".")
		}
	}
	return 0
}

func runShow(
	ctx context.Context,
	args []string,
	stdout io.Writer,
	stderr io.Writer,
	dependencies commandDependencies,
) int {
	flags := pflag.NewFlagSet("agents-safe show", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.SetInterspersed(false)
	projectPath := flags.String("project", ".", "Git project path")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			fmt.Fprintln(stdout, showUsage)
			return 0
		}
		fmt.Fprintf(stderr, "agents-safe show: %v\n", err)
		fmt.Fprintln(stderr, showUsage)
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(stderr, "agents-safe show: positional arguments are not supported")
		fmt.Fprintln(stderr, showUsage)
		return 2
	}
	project, err := dependencies.discover(ctx, *projectPath)
	if err != nil {
		fmt.Fprintf(stderr, "agents-safe show: %v\n", err)
		return 1
	}
	report, err := dependencies.showSession(ctx, project)
	if err != nil {
		fmt.Fprintf(stderr, "agents-safe show: %v\n", err)
		return 1
	}
	printSessionReport(stdout, report)
	return 0
}

// printSessionReport prints the session line and, for a running session, its address and reachable services.
func printSessionReport(stdout io.Writer, report launcher.SessionReport) {
	table := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(table, "Session:\t%s\t%s\n", report.Container, report.State)
	if report.State != launcher.SessionRunningState {
		table.Flush()
		return
	}
	fmt.Fprintf(table, "Address:\t%s\n", report.Address)
	table.Flush()
	fmt.Fprintln(stdout)
	if len(report.Services) == 0 {
		fmt.Fprintln(stdout, "Services: none")
		return
	}
	fmt.Fprintln(stdout, "Services:")
	table = tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	for _, service := range report.Services {
		owner := service.Owner
		switch {
		case owner == "":
			owner = "-"
		case service.Nested:
			owner += " (nested container)"
		}
		fmt.Fprintf(table, "  %s\t%s:%d\t%s\n", service.Protocol, report.Address, service.Port, owner)
	}
	table.Flush()
}

// commonOverrideNote says what a config.toml [host_ports] section costs when common.toml has one.
const commonOverrideNote = "replaces the common.toml [host_ports] section, so every launch warns about the " +
	"override and ports added to common.toml later must be copied here"

// printAvailableUpdate lists what an existing config.toml lacks and the command that adds it; nothing when it
// lacks nothing.
func printAvailableUpdate(stdout io.Writer, update launchcli.ConfigUpdate) {
	if update.Empty() {
		return
	}
	fmt.Fprintln(stdout, "Updates available for .agents-safe/config.toml:")
	printUpdateLines(stdout, update)
	fmt.Fprintln(stdout, `Run "agents-safe init --update" to apply them.`)
}

// printAppliedUpdate reports what --update wrote. A dropped role or a skip that hid a port, printed before, is the
// result when nothing was written, so the file is not called up to date then. Added roles change the creation-time
// mount plan, which a running or kept container does not match.
func printAppliedUpdate(stdout io.Writer, update launchcli.ConfigUpdate) {
	if update.Empty() {
		if len(update.Dropped) == 0 && update.Ports.Skipped == "" {
			fmt.Fprintln(stdout, ".agents-safe/config.toml is up to date.")
		}
		return
	}
	fmt.Fprintln(stdout, "Updated .agents-safe/config.toml:")
	printUpdateLines(stdout, update)
	if len(update.Roles) != 0 {
		fmt.Fprintln(stdout, "The added mounts need a new container: a launch fails on the old one while its sessions "+
			"run, and a kept container must be removed after they end.")
	}
}

func printUpdateLines(stdout io.Writer, update launchcli.ConfigUpdate) {
	if roles := update.RoleNames(); len(roles) != 0 {
		fmt.Fprintf(stdout, "  mount roles: %s\n", strings.Join(roles, ", "))
	}
	if ports := update.PortEntries(); len(ports) != 0 {
		line := "  host_ports: " + strings.Join(ports, ", ")
		if update.Ports.FromCommon {
			line += "; the config.toml section " + commonOverrideNote
		}
		fmt.Fprintln(stdout, line)
	}
}

// printOMPPortNotes prints why discovery was skipped and the warnings about sources and candidates it did not use.
func printOMPPortNotes(stdout, stderr io.Writer, proposal launchcli.OMPPortProposal) {
	for _, warning := range proposal.Warnings {
		fmt.Fprintf(stderr, "agents-safe init: warning: %s\n", warning)
	}
	if proposal.Skipped != "" {
		fmt.Fprintf(stdout, "OMP host port discovery skipped: %s\n", proposal.Skipped)
	}
}
