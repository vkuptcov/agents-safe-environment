// Package cli holds the shared launcher command scaffold. Product and generic launchers differ only
// in their name, usage text, state warning policy, and how post-flag arguments become the container
// command; everything else (flag parsing, project discovery, plan building, exit-code propagation)
// lives here so the binaries cannot drift.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
	"github.com/vkuptcov/agents-safe-environment/internal/terminal"
)

// Launcher runs a command in the managed container described by a launch plan.
type Launcher interface {
	Launch(ctx context.Context, plan launchplan.Plan, image string, command []string, options launchplan.Options) error
}

// Dependencies contains the project discovery and container-launching operations used by Run.
// Product binaries wire production implementations; tests substitute focused doubles.
type Dependencies struct {
	Discover      func(context.Context, string) (gitproject.Project, error)
	ResolveConfig func(gitproject.Project, string, launchplan.Overrides) (ResolvedConfig, error)
	// NewLauncher is deliberately lazy: usage validation and project configuration must complete
	// before host identity or Docker-facing construction can fail.
	NewLauncher func(hostHome string) (Launcher, error)
	// Terminal is where a launch with configuration gaps asks for the Enter that confirms it.
	Terminal Terminal
}

// Terminal is the developer's terminal as the gap prompt sees it. A nil member means the process default.
type Terminal struct {
	// Stdin is read for the Enter that confirms a launch with configuration gaps. Nil means os.Stdin.
	Stdin io.Reader
	// Interactive reports whether the launch waits for Enter, with the gap block coloured when the terminal shows
	// colour. Nil means standard input and Run's stderr are both terminals.
	Interactive func() bool
	// DiscardInput drops input typed before the Enter prompt. Nil means terminal.DiscardInput.
	DiscardInput func(io.Reader)
	// LookupEnv reads the NO_COLOR and TERM variables that decide the gap block's colour. Nil means os.LookupEnv.
	LookupEnv func(string) (string, bool)
}

// ResolvedConfig is the resolver output shared by command assembly and container launch.
type ResolvedConfig struct {
	Plan    launchplan.Plan
	Image   string
	Options launchplan.Options
	// ProjectConfig is the fully layered configuration; Run reads the product section from it.
	ProjectConfig projectenv.ProjectConfig
	Degradations  []launchplan.Degradation
	// Gaps are the product's own configuration gaps, things `agents-safe init --update` can add; they follow the
	// omitted roles in the gap block.
	Gaps []string
	// Warnings are operator-facing notices surfaced before launch (for example a uv config override that
	// automatic discovery skipped for safety). They are distinct from role Degradations.
	Warnings []string
	// DefaultRoles are the mount roles present in this host's default configuration.
	DefaultRoles []projectenv.MountRole
	// AbsentRoleCauses explains why a default role is absent on this host, when the cause is more specific than
	// "the host never had that state". The state-role warning appends it.
	AbsentRoleCauses map[projectenv.MountRole]string
	HostHome         string
}

// Config describes one launcher binary's identity and command policy.
type Config struct {
	// Name is the program name used in the flag set and diagnostics.
	Name string
	// Product selects the project-config section whose arguments this launcher uses.
	Product projectenv.Product
	// DefaultImage is the container image used when --image is not given.
	DefaultImage string
	// Usage is the full help block printed for --help and before usage errors.
	Usage string
	// UpdateUsage is the help block of a product launcher's update subcommand.
	UpdateUsage string
	// ValidateInvocation rejects config-independent command errors before project discovery. agents-safe uses it to
	// reject a missing command; codex-safe accepts an empty invocation for interactive use.
	ValidateInvocation func(args []string) error
	// BuildCommand combines a product's configured arguments and post-flag invocation arguments. It runs only after
	// project resolution because agents-safe must preserve its pre-discovery missing-command usage error.
	BuildCommand func(configuredArgs, invocationArgs []string) []string
	// StateRole is the product's host state role; the launcher warns when the host has no default for it.
	StateRole projectenv.MountRole
	// Warnings returns product-specific notices printed as warning lines before the gap block. Nil means none.
	Warnings func(ResolvedConfig) []string
}

// LaunchFlagsUsage documents the launch flags Run parses. Every launcher ends its usage text with it.
const LaunchFlagsUsage = `  --no-host-ports  Disable host forwarding: no product config read, no ports, no relay, no mount.
  --use-host-python-venv Expose project-local host Python virtual environments instead of masking them.
  --docker-storage MODE  Nested Docker storage: worktree (default), project, or shared.
  --keep-container Keep the session container after it stops; the next launch restarts it instead of creating a new one.
  --force-exec   Execute in the owned running container despite a creation fingerprint mismatch.
  --image        Explicitly select an image and bypass automatic .agents-safe/Dockerfile selection.`

// Run parses args, validates config-independent usage, resolves project config, builds the command, and launches it.
func Run(ctx context.Context, cfg Config, args []string, stdout, stderr io.Writer, dependencies Dependencies) int {
	flags := pflag.NewFlagSet(cfg.Name, pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.SetInterspersed(false)
	projectPath := flags.String("project", ".", "Git project path")
	image := flags.String("image", cfg.DefaultImage, "container image")
	noHostPorts := flags.Bool("no-host-ports", false,
		"disable host forwarding: no product config read, no ports, no relay, no mount")
	useHostPythonVenv := flags.Bool("use-host-python-venv", false,
		"use project-local host Python virtual environments instead of masking them")
	keepContainer := flags.Bool("keep-container", false,
		"keep the session container after it stops so a later launch restarts it instead of creating a new one")
	dockerStorage := flags.String("docker-storage", string(projectenv.DefaultDockerStorage),
		"nested Docker storage scope")
	forceExec := flags.Bool("force-exec", false,
		"execute in an owned running container even when its creation fingerprint differs")

	if err := flags.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			fmt.Fprintln(stdout, cfg.Usage)
			return 0
		}
		fmt.Fprintf(stderr, "%s: %v\n", cfg.Name, err)
		fmt.Fprintln(stderr, cfg.Usage)
		return 2
	}

	invocation := flags.Args()
	if cfg.ValidateInvocation != nil {
		if err := cfg.ValidateInvocation(invocation); err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", cfg.Name, err)
			fmt.Fprintln(stderr, cfg.Usage)
			return 2
		}
	}

	project, err := dependencies.Discover(ctx, *projectPath)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", cfg.Name, err)
		return 1
	}
	overrides := launchplan.Overrides{
		DockerStorage:             *dockerStorage,
		DockerStorageOverride:     flags.Changed("docker-storage"),
		Image:                     *image,
		ImageOverride:             flags.Changed("image"),
		NoHostPorts:               *noHostPorts,
		NoHostPortsOverride:       flags.Changed("no-host-ports"),
		UseHostPythonVenv:         *useHostPythonVenv,
		UseHostPythonVenvOverride: flags.Changed("use-host-python-venv"),
		KeepContainer:             *keepContainer,
		KeepContainerOverride:     flags.Changed("keep-container"),
	}
	resolved, err := dependencies.ResolveConfig(project, cfg.DefaultImage, overrides)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", cfg.Name, err)
		return 1
	}
	// force-exec is invocation-only adoption policy. It is deliberately applied after project
	// resolution so it cannot become persistent config or participate in the creation fingerprint.
	resolved.Options.ForceExec = *forceExec
	updateCommand := "agents-safe init --update"
	if flags.Changed("project") {
		// Run from another directory, the bare command would update that directory's worktree instead.
		updateCommand += " --project " + shellWord(project.WorktreeRoot)
	}
	printWarnings(cfg, resolved, stderr)
	command := invocation
	if cfg.BuildCommand != nil {
		command = cfg.BuildCommand(resolved.ProjectConfig.Product(cfg.Product).Arguments, invocation)
	}
	gaps := gapBlock{name: cfg.Name, items: gapItems(resolved), fixCommand: displayedCommand(updateCommand)}
	colour, confirmed := confirmGaps(gaps, dependencies.Terminal, stderr)
	if !confirmed {
		return 1
	}
	if dependencies.NewLauncher == nil {
		fmt.Fprintf(stderr, "%s: launcher dependency is not configured\n", cfg.Name)
		return 1
	}
	launcher, err := dependencies.NewLauncher(resolved.HostHome)
	if err != nil {
		fmt.Fprintf(stderr, "%s: initialize Docker launcher: %v\n", cfg.Name, err)
		return 1
	}
	if launcher == nil {
		fmt.Fprintf(stderr, "%s: launcher dependency is not configured\n", cfg.Name)
		return 1
	}
	err = launcher.Launch(ctx, resolved.Plan, resolved.Image, command, resolved.Options)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", cfg.Name, err)
	}
	// Build logs and the agent's full-screen interface have pushed the first block away; repeat it last.
	gaps.print(stderr, colour, false)
	if err != nil {
		return errorExitCode(err)
	}
	return 0
}

// printWarnings prints the warning lines: the product's own state role when the host never had that state, which
// is not a gap because the host has nothing to add, then the resolver and product warnings.
func printWarnings(cfg Config, resolved ResolvedConfig, stderr io.Writer) {
	if cfg.StateRole != "" && !slices.Contains(resolved.DefaultRoles, cfg.StateRole) {
		message := launchplan.DegradationMessage(cfg.StateRole)
		if cause := resolved.AbsentRoleCauses[cfg.StateRole]; cause != "" {
			message += "; " + cause
		}
		fmt.Fprintf(stderr, "%s: warning: %s\n", cfg.Name, message)
	}
	for _, warning := range resolved.Warnings {
		fmt.Fprintf(stderr, "%s: warning: %s\n", cfg.Name, warning)
	}
	if cfg.Warnings != nil {
		for _, warning := range cfg.Warnings(resolved) {
			fmt.Fprintf(stderr, "%s: warning: %s\n", cfg.Name, warning)
		}
	}
}

// gapItems lists what `agents-safe init --update` can add: the omitted roles the host default offers, in canonical
// order, then the product's own gaps.
func gapItems(resolved ResolvedConfig) []string {
	var items []string
	for _, degradation := range resolved.Degradations {
		items = append(items, launchplan.DegradationMessage(degradation.Role))
	}
	return append(items, resolved.Gaps...)
}

// confirmGaps prints the gap block before any Docker work and, on an interactive terminal, discards input typed
// ahead, colours the header when the terminal shows colour, and waits for Enter. It returns whether the block is
// coloured, for its repeat, and whether the launch goes on: always without gaps, and on a terminal only after Enter.
func confirmGaps(gaps gapBlock, term Terminal, stderr io.Writer) (colour, confirmed bool) {
	if len(gaps.items) == 0 {
		return false, true
	}
	stdin := term.Stdin
	if stdin == nil {
		stdin = os.Stdin
	}
	interactive := isInteractive(term, stdin, stderr)
	if interactive {
		discardInput := term.DiscardInput
		if discardInput == nil {
			discardInput = terminal.DiscardInput
		}
		discardInput(stdin)
		lookupEnv := term.LookupEnv
		if lookupEnv == nil {
			lookupEnv = os.LookupEnv
		}
		colour = showsColour(lookupEnv)
	}
	gaps.print(stderr, colour, interactive)
	if interactive && !waitForEnter(stdin) {
		fmt.Fprintf(stderr, "%s: launch cancelled\n", gaps.name)
		return colour, false
	}
	return colour, true
}

// gapBlock is the configuration-gap notice of a launch. It is printed as one block right before Docker work, and
// again after the launch returns, so it is not lost among build logs and the agent's full-screen interface.
type gapBlock struct {
	name       string
	items      []string
	fixCommand string
}

// print writes the block, with a bold yellow header when colour is set, and the Enter prompt when prompt is set. A
// block without items prints nothing.
func (block gapBlock) print(stderr io.Writer, colour, prompt bool) {
	if len(block.items) == 0 {
		return
	}
	header := block.name + ": host configuration is not fully connected:"
	if colour {
		header = "\x1b[1;33m" + header + "\x1b[0m"
	}
	fmt.Fprintln(stderr, header)
	for _, item := range block.items {
		fmt.Fprintf(stderr, "  - %s\n", item)
	}
	fmt.Fprintf(stderr, "Fix: run %s on the host, then start a new session.\n", block.fixCommand)
	if prompt {
		fmt.Fprintln(stderr, "Press Enter to start anyway, Ctrl-C to cancel.")
	}
}

// isInteractive reports whether the launch can wait for the developer: the Interactive seam when set, else whether
// standard input and stderr are both terminals.
func isInteractive(term Terminal, stdin io.Reader, stderr io.Writer) bool {
	if term.Interactive != nil {
		return term.Interactive()
	}
	stderrFile, isFile := stderr.(*os.File)
	return isFile && terminal.IsTerminal(stdin) && terminal.IsTerminal(stderrFile)
}

// showsColour reports whether the terminal of an interactive launch shows colour: NO_COLOR unset
// (https://no-color.org) and TERM neither empty nor dumb.
func showsColour(lookupEnv func(string) (string, bool)) bool {
	if _, noColour := lookupEnv("NO_COLOR"); noColour {
		return false
	}
	term, _ := lookupEnv("TERM")
	return term != "" && term != "dumb"
}

// waitForEnter reads standard input up to a newline or a carriage return, which a terminal left in non-canonical
// mode sends for Enter, and reports whether one arrived before end of input or a read error. It reads one byte at a
// time so input typed after the Enter stays for the agent. Ctrl-C needs no handling: no signal handler is installed
// yet, so SIGINT ends the launcher before any Docker work.
func waitForEnter(stdin io.Reader) bool {
	var buffer [1]byte
	for {
		read, err := stdin.Read(buffer[:])
		if read == 1 && (buffer[0] == '\n' || buffer[0] == '\r') {
			return true
		}
		if err != nil {
			return false
		}
	}
}

// shellLiteral holds the characters a POSIX shell takes literally in an argument word.
const shellLiteral = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_./+-:@%,="

// shellWord writes value as one POSIX shell word: bare when every character is in shellLiteral, else in single
// quotes, which keep every character but a single quote; that one closes the quotes, is escaped, and reopens them.
func shellWord(value string) string {
	special := func(char rune) bool { return !strings.ContainsRune(shellLiteral, char) }
	if value != "" && !strings.ContainsFunc(value, special) {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// displayedCommand sets a command off in double quotes, the hint's form, unless it holds a double quote of its own,
// which would make the quoted form ambiguous to read.
func displayedCommand(command string) string {
	if strings.Contains(command, `"`) {
		return command
	}
	return `"` + command + `"`
}

// errorExitCode returns the launch error's own exit code when it carries one, so a failed command's
// status propagates through the launcher.
func errorExitCode(err error) int {
	var exitError interface{ ExitCode() int }
	if errors.As(err, &exitError) {
		if code := exitError.ExitCode(); code >= 0 {
			return code
		}
	}
	return 1
}

// ProductDependencies are the operations of a product launcher: a launch and the installation update.
type ProductDependencies struct {
	Launch Dependencies
	// Update runs the product's updater in a maintenance container created from image.
	Update func(ctx context.Context, image string, stdout, stderr io.Writer) error
}

// RunProduct runs a product launcher. A first argument of update selects the installation update; anything
// else, including update after --, is a launch.
func RunProduct(
	ctx context.Context, cfg Config, args []string, stdout, stderr io.Writer, dependencies ProductDependencies,
) int {
	if len(args) > 0 && args[0] == "update" {
		return runUpdate(ctx, cfg, args[1:], stdout, stderr, dependencies.Update)
	}
	return Run(ctx, cfg, args, stdout, stderr, dependencies.Launch)
}

// runUpdate runs a product's update subcommand. It accepts no arguments besides --help, needs neither Git nor
// Sysbox, and propagates the maintenance container's exit code.
func runUpdate(
	ctx context.Context,
	cfg Config,
	args []string,
	stdout io.Writer,
	stderr io.Writer,
	update func(context.Context, string, io.Writer, io.Writer) error,
) int {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(stdout, cfg.UpdateUsage)
		return 0
	}
	if len(args) != 0 {
		fmt.Fprintf(stderr, "%s update: arguments are not supported\n", cfg.Name)
		fmt.Fprintln(stderr, cfg.UpdateUsage)
		return 2
	}
	if update == nil {
		fmt.Fprintf(stderr, "%s update: updater dependency is not configured\n", cfg.Name)
		return 1
	}
	if err := update(ctx, cfg.DefaultImage, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "%s update: %v\n", cfg.Name, err)
		return errorExitCode(err)
	}
	return 0
}
