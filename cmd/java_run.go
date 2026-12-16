package cmd

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"tavi/internal/i18n"
	"tavi/internal/javarun"
	"tavi/internal/process"
	"tavi/internal/runproc"
	"tavi/internal/toolchain"
	"tavi/internal/tools/maven"
	"tavi/internal/util"
)

type javaRunOptions struct {
	target, module, main string
	list, dryRun         bool
	detach               detachOptions
}

func newJavaRunCommand() *cobra.Command {
	var options javaRunOptions
	java := &cobra.Command{
		Use:   "java [file or directory] [-- program arguments...]",
		Short: "Run Java source files and Maven application classes",
		Example: "  tavi run java Hello.java -- --name Alice\n  tavi run java ./project --list\n" +
			"  tavi run java --target api\n  tavi run java --target api -d --wait\n  tavi run java --module apps/api --class com.example.Main",
		RunE: options.run,
	}
	java.Flags().StringVar(&options.target, "target", "", "Select a configured Java target")
	java.Flags().StringVar(&options.module, "module", "", "Select a Maven module by its project-relative path")
	java.Flags().StringVar(&options.main, "class", "", "Select a Java main class")
	java.Flags().BoolVar(&options.list, "list", false, "List configured and discovered Java targets")
	java.Flags().BoolVar(&options.dryRun, "dry-run", false, "Preview the build and Java launch")
	options.detach.bindFlags(java)
	return java
}

func (o *javaRunOptions) run(cmd *cobra.Command, args []string) error {
	var programArgs []string
	if dash := cmd.ArgsLenAtDash(); dash >= 0 {
		programArgs, args = append([]string{}, args[dash:]...), args[:dash]
	}
	if len(args) > 1 {
		return i18n.Errorf("provide one Java file or directory and place program arguments after --")
	}
	if o.target != "" && (o.module != "" || o.main != "") {
		return i18n.Errorf("--target cannot be combined with --module or --class")
	}
	if o.list && (o.target != "" || o.module != "" || o.main != "" || o.dryRun || programArgs != nil) {
		return i18n.Errorf("--list accepts only a directory")
	}
	startOpts, err := o.detach.validate(cmd, o.list, o.dryRun)
	if err != nil {
		return err
	}

	dir, err := deps.getwd()
	if err != nil {
		return err
	}
	if len(args) == 1 {
		path := util.ResolvePath(args[0], dir)
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if info.IsDir() {
			dir = path
		} else {
			if o.list || o.target != "" || o.module != "" || o.main != "" {
				return i18n.Errorf("a Java source file cannot be combined with target selection or --list")
			}
			dir = filepath.Dir(path)
			project := javarun.Project{Root: dir, Kind: javarun.Source}
			return o.launch(cmd, project, javarun.Target{File: path}, programArgs, startOpts)
		}
	}
	// On Windows and macOS the same project can be reached through different link paths.
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	project, err := javarun.LoadProject(dir, deps.userHomeDir())
	if err != nil {
		return err
	}
	target, err := o.selectTarget(cmd, project)
	if err != nil || o.list {
		return err
	}
	return o.launch(cmd, project, target, programArgs, startOpts)
}

func (o javaRunOptions) selectTarget(cmd *cobra.Command, project javarun.Project) (javarun.Target, error) {
	var empty javarun.Target
	configured := project.ConfiguredTargets()
	if o.target != "" {
		if target, ok := project.ConfiguredTarget(o.target); ok {
			return target, nil
		}
		return empty, i18n.Errorf("unknown Java target %q. Use --list to see available targets", o.target)
	}
	if o.module != "" {
		if project.Kind != javarun.Maven || !filepath.IsLocal(o.module) {
			return empty, i18n.Errorf("--module requires a Maven module path relative to the project root")
		}
		o.module = filepath.Clean(o.module)
	}
	if o.main != "" && !javarun.ValidMainClass(o.main) {
		return empty, i18n.Errorf("invalid Java main class %q", o.main)
	}
	if o.module != "" && o.main != "" {
		target := javarun.Target{Module: o.module, Main: o.main}
		for _, dir := range project.MavenDirs() {
			if module, err := filepath.Rel(dir, o.module); err == nil && filepath.IsLocal(module) &&
				(dir != "." && len(dir) > len(target.ProjectDir)) {
				target.ProjectDir, target.Module = dir, module
			}
		}
		return target, nil
	}
	if !o.list && o.module == "" && o.main == "" && len(configured) > 0 {
		if project.Default != "" {
			target, _ := project.ConfiguredTarget(project.Default)
			return target, nil
		}
		return chooseJavaTarget(cmd, project, configured)
	}

	discovered, err := discoverJavaTargets(cmd, project)
	if err != nil {
		return empty, err
	}
	if o.list {
		discovered = append(configured, omitConfiguredJavaTargets(project, discovered, configured)...)
		return empty, writeJavaTargets(cmd, cmd.OutOrStdout(), project, discovered)
	}
	var matches []javarun.Target
	for _, target := range discovered {
		if (o.module == "" || javaModulePath(target) == o.module) && (o.main == "" || target.Main == o.main) {
			matches = append(matches, target)
		}
	}
	return chooseJavaTarget(cmd, project, matches)
}

func discoverJavaTargets(cmd *cobra.Command, project javarun.Project) ([]javarun.Target, error) {
	dirs := []string{"."}
	if project.Kind == javarun.Maven {
		dirs = project.MavenDirs()
	}
	var targets []javarun.Target
	for _, dir := range dirs {
		scope := project
		scope.Root = filepath.Join(project.Root, dir)
		java, err := resolveJavaAt(scope.Root)
		if err != nil {
			return nil, err
		}
		found, err := scope.Discover(cmd.Context(), java)
		if err != nil {
			return nil, err
		}
		for _, target := range found {
			if dir != "." {
				target.ProjectDir = dir
			}
			targets = append(targets, target)
		}
	}
	return targets, nil
}

func javaModulePath(target javarun.Target) string {
	if target.Module == "" {
		return ""
	}
	return filepath.Join(target.ProjectDir, target.Module)
}

func omitConfiguredJavaTargets(project javarun.Project, discovered, configured []javarun.Target) []javarun.Target {
	key := func(target javarun.Target) string {
		if project.Kind == javarun.Source {
			return util.ResolvePath(target.File, project.Root)
		}
		return javaModulePath(target) + "\x00" + target.Main
	}
	seen := make(map[string]bool)
	for _, target := range configured {
		seen[key(target)] = true
	}
	var remaining []javarun.Target
	for _, target := range discovered {
		if id := key(target); !seen[id] {
			seen[id] = true
			remaining = append(remaining, target)
		}
	}
	return remaining
}

func chooseJavaTarget(cmd *cobra.Command, project javarun.Project, targets []javarun.Target) (javarun.Target, error) {
	switch len(targets) {
	case 0:
		return javarun.Target{}, i18n.Errorf("no runnable Java entry found in %q", project.Root)
	case 1:
		return targets[0], nil
	}
	if err := writeJavaTargets(cmd, cmd.ErrOrStderr(), project, targets); err != nil {
		return javarun.Target{}, err
	}
	return javarun.Target{}, i18n.Errorf("multiple Java entries found. Choose a launch command from the list")
}

func writeJavaTargets(cmd *cobra.Command, output io.Writer, project javarun.Project, targets []javarun.Target) error {
	t := commandTranslator(cmd)
	if len(targets) == 0 {
		_, err := fmt.Fprintln(output, t.Sprintf("no runnable Java entry found in %q", project.Root))
		return err
	}
	table := tabwriter.NewWriter(output, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, strings.Join([]string{t.Text("Target"), t.Text("Module"), t.Text("Entry"),
		t.Text("Source"), t.Text("Launch command")}, "\t"))
	prefix := "tavi run java "
	projectCommand := prefix + quoteJavaSelection(project.Root)
	for _, target := range targets {
		source := t.Text("discovered")
		var selection string
		switch {
		case target.Name != "":
			source = t.Text("configured")
			if target.Name == project.Default {
				source = t.Text("configured (default)")
			}
			selection = projectCommand + " --target " + quoteJavaSelection(target.Name)
		case target.File != "":
			selection = prefix + quoteJavaSelection(util.ResolvePath(target.File, project.Root))
		default:
			selection = projectCommand + " --module " + quoteJavaSelection(javaModulePath(target)) + " --class " + quoteJavaSelection(target.Main)
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", target.Name, javaModulePath(target), target.DisplayEntry(), source, selection)
	}
	return table.Flush()
}

func quoteJavaSelection(value string) string {
	if strings.ContainsAny(value, " \t\r\n\"'$;&|<>*?()[]{}`!#~\\") {
		if runtime.GOOS == "windows" {
			return "'" + strings.ReplaceAll(value, "'", "''") + "'"
		}
		return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
	}
	return value
}

func (o *javaRunOptions) launch(cmd *cobra.Command, project javarun.Project, target javarun.Target, args []string, startOpts runproc.StartOptions) error {
	if args == nil {
		args = target.Args
	}
	projectDir := filepath.Join(project.Root, target.ProjectDir)
	workDir := projectDir
	if project.Kind == javarun.Source && target.Name == "" {
		workDir = filepath.Dir(util.ResolvePath(target.File, project.Root))
	}
	if target.WorkDir != "" {
		workDir = util.ResolvePath(target.WorkDir, project.Root)
	}
	if info, err := os.Stat(workDir); err != nil || !info.IsDir() {
		return i18n.Errorf("Java working directory does not exist: %q", workDir)
	}

	if o.detach.detach {
		return o.launchDetached(cmd, project, target, projectDir, workDir, args, startOpts)
	}
	if !o.dryRun {
		launchSpec, err := o.buildLaunchSpec(cmd, project, target, projectDir, workDir, args)
		if err != nil {
			return err
		}
		mgr := newRunManager(deps.userHomeDir())
		return mgr.RunForeground(cmd.Context(), launchSpec, runproc.ForegroundIO{
			Stdin:  cmd.InOrStdin(),
			Stdout: cmd.OutOrStdout(),
			Stderr: cmd.ErrOrStderr(),
		})
	}

	spec := javarun.LaunchSpec{
		WorkDir:     workDir,
		JVMArgs:     append([]string(nil), target.JVMArgs...),
		ProgramArgs: args,
		Shorten:     target.Shorten,
	}
	if project.Kind == javarun.Source {
		path := util.ResolvePath(target.File, project.Root)
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || filepath.Ext(path) != ".java" {
			return i18n.Errorf("Java source file must be an existing .java file: %q", path)
		}
		resolved, err := resolveJavaInfoAt(project.Root)
		if err != nil {
			return err
		}
		spec.JavaCmd, spec.JavaHome, spec.JavaVersion = resolved.JavaCmd, resolved.Home, resolved.Version
		spec.Entry = path
	} else {
		cfg, err := javaMavenConfig(projectDir)
		if err != nil {
			return err
		}
		spec.JavaCmd, spec.JavaHome, spec.JavaVersion = cfg.JavaCmd, cfg.JDKHome, cfg.JavaSelection.Version
		build, err := javarun.MavenBuildCommand(cmd.Context(), cfg, target.Module)
		if err != nil {
			return err
		}
		spec.Entry = target.Main
		if o.dryRun {
			if target.ProjectDir != "" && target.ProjectDir != "." {
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", commandTranslator(cmd).Text("Maven working directory"), build.Dir); err != nil {
					return err
				}
			}
			if _, err := fmt.Fprintln(cmd.OutOrStdout(), process.Render(build)); err != nil {
				return err
			}
			spec.Classpath = []string{"<Maven runtime classpath>"}
		} else {
			classpath, err := javarun.MavenClasspathContext(cmd.Context(), build, target.Module, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			spec.Classpath = classpath
		}
	}
	if o.dryRun && (workDir != project.Root || (target.ProjectDir != "" && target.ProjectDir != ".")) {
		if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", commandTranslator(cmd).Text("Working directory"), workDir); err != nil {
			return err
		}
	}
	return runJavaProcess(cmd, spec, o.dryRun)
}

func resolveJavaAt(dir string) (string, error) {
	resolved, err := resolveJavaInfoAt(dir)
	if err != nil {
		return "", err
	}
	return resolved.JavaCmd, nil
}

func resolveJavaInfoAt(dir string) (toolchain.Java, error) {
	env := deps.lookupEnv()
	shared, err := sharedLoader().Load(dir, deps.userHomeDir(), env)
	if err != nil {
		return toolchain.Java{}, err
	}
	java, err := shared.Java(env)
	if err != nil {
		return toolchain.Java{}, err
	}
	cmd, err := locateJava(java.JavaCmd)
	if err != nil {
		return toolchain.Java{}, err
	}
	java.JavaCmd = cmd
	return java, nil
}

func locateJava(configured string) (string, error) {
	if configured != "" {
		if info, err := os.Stat(configured); err != nil || info.IsDir() {
			return "", i18n.Errorf("java executable not found: %s", configured)
		}
		return filepath.Abs(configured)
	}
	java, err := exec.LookPath("java")
	if err != nil {
		return "", i18n.Errorf("Java executable not found. Register a JDK or set JAVA_HOME")
	}
	return java, nil
}

func javaMavenConfig(dir string) (maven.Config, error) {
	env, err := loadMavenConfigWith(func() (string, error) { return dir, nil })
	if err != nil {
		return maven.Config{}, err
	}
	cfg, err := deps.resolve(env.Project, env.Global, env.Env, dir)
	if err != nil {
		return cfg, err
	}
	cfg.JavaCmd, err = locateJava(cfg.JavaCmd)
	if err != nil {
		return cfg, err
	}
	return cfg, maven.Validate(cfg)
}

func runJavaProcess(cmd *cobra.Command, spec javarun.LaunchSpec, dryRun bool) error {
	if dryRun {
		drySpec := spec
		drySpec.Shorten = javarun.ShortenNone
		prepared, err := javarun.PrepareLaunch(cmd.Context(), drySpec)
		if err != nil {
			return err
		}
		command := exec.CommandContext(cmd.Context(), spec.JavaCmd, prepared.Args...)
		command.Dir = spec.WorkDir
		_, err = fmt.Fprintln(cmd.OutOrStdout(), process.Render(command))
		return err
	}
	prepared, err := javarun.PrepareLaunch(cmd.Context(), spec)
	if err != nil {
		return err
	}
	defer prepared.Cleanup()
	command := exec.CommandContext(cmd.Context(), spec.JavaCmd, prepared.Args...)
	command.Dir = spec.WorkDir
	command.Stdin, command.Stdout, command.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
	return process.ExecManaged(cmd.Context(), command, process.ExecOptions{})
}

func (o *javaRunOptions) launchDetached(
	cmd *cobra.Command,
	project javarun.Project,
	target javarun.Target,
	projectDir, workDir string,
	args []string,
	startOpts runproc.StartOptions,
) error {
	launchSpec, err := o.buildLaunchSpec(cmd, project, target, projectDir, workDir, args)
	if err != nil {
		return err
	}
	mgr := newRunManager(deps.userHomeDir())
	inst, err := mgr.Start(cmd.Context(), launchSpec, startOpts)
	if err != nil {
		return err
	}
	return writeStartedInstance(cmd, inst, o.detach.jsonOut)
}

func (o *javaRunOptions) buildLaunchSpec(
	cmd *cobra.Command,
	project javarun.Project,
	target javarun.Target,
	projectDir, workDir string,
	args []string,
) (runproc.LaunchSpec, error) {
	javaSpec := &runproc.JavaLaunchSpec{
		WorkDir:     workDir,
		JVMArgs:     append([]string(nil), target.JVMArgs...),
		ProgramArgs: append([]string(nil), args...),
		Shorten:     target.Shorten,
	}
	var cmdSummary string
	if project.Kind == javarun.Source {
		path := util.ResolvePath(target.File, project.Root)
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || filepath.Ext(path) != ".java" {
			return runproc.LaunchSpec{}, i18n.Errorf("Java source file must be an existing .java file: %q", path)
		}
		resolved, err := resolveJavaInfoAt(project.Root)
		if err != nil {
			return runproc.LaunchSpec{}, err
		}
		javaSpec.Mode = "source"
		javaSpec.JavaCmd, javaSpec.JavaHome, javaSpec.JavaVersion = resolved.JavaCmd, resolved.Home, resolved.Version
		javaSpec.Entry = path
		cmdSummary = resolved.JavaCmd + " " + path
	} else {
		cfg, err := javaMavenConfig(projectDir)
		if err != nil {
			return runproc.LaunchSpec{}, err
		}
		build, err := javarun.MavenBuildCommand(cmd.Context(), cfg, target.Module)
		if err != nil {
			return runproc.LaunchSpec{}, err
		}
		var buildArgs []string
		if len(build.Args) > 1 {
			buildArgs = append([]string(nil), build.Args[1:]...)
		}
		javaSpec.Mode = "maven"
		javaSpec.JavaCmd, javaSpec.JavaHome, javaSpec.JavaVersion = cfg.JavaCmd, cfg.JDKHome, cfg.JavaSelection.Version
		javaSpec.Entry = target.Main
		javaSpec.MavenModule = target.Module
		javaSpec.MavenBuild = &runproc.ExecSpec{
			Executable: build.Path,
			Args:       buildArgs,
			Dir:        build.Dir,
			Env:        append([]string(nil), build.Env...),
		}
		cmdSummary = cfg.JavaCmd + " " + target.Main
	}

	instanceName := o.detach.name
	if instanceName == "" {
		instanceName = runproc.DeriveName(target.Name, target.DisplayEntry())
	}
	return runproc.LaunchSpec{
		Kind:        runproc.KindJava,
		Name:        instanceName,
		Target:      target.Name,
		ProjectRoot: runproc.ResolveProjectRoot(project.Root, deps.userHomeDir()),
		CommandLine: cmdSummary,
		Java:        javaSpec,
	}, nil
}
