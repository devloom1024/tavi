package cmd

import (
	"os"
	"os/exec"

	"github.com/spf13/cobra"

	"tavi/internal/config"
	"tavi/internal/process"
	"tavi/internal/tools/maven"
)

type promptAnswers struct {
	JDK       string
	JDKHome   string
	Maven     string
	MavenHome string
}

type commandDeps struct {
	getwd            func() (string, error)
	userHomeDir      func() string
	loadGlobal       func(string) (config.GlobalConfig, error)
	loadProject      func(string) (config.ProjectConfig, error)
	detectJDKVersion func(string) string
	resolve          func(config.ProjectConfig, config.GlobalConfig, map[string]string, string) (maven.Config, error)
	validateResolved func(maven.Config) error
	buildCommand     func(maven.Config, []string) (*exec.Cmd, error)
	lookupEnv        func() map[string]string
	promptInit       func(*cobra.Command, bool) (promptAnswers, error)
	executeCommand   func(*exec.Cmd) error
}

var deps = commandDeps{
	getwd:       os.Getwd,
	userHomeDir: userHomeDir,
	loadGlobal: func(path string) (config.GlobalConfig, error) {
		cfg, err := config.LoadGlobal(path)
		if err != nil && config.IsNotExist(err) {
			return config.GlobalConfig{}, nil
		}
		return cfg, err
	},
	loadProject: func(path string) (config.ProjectConfig, error) {
		cfg, err := config.LoadProject(path)
		if err != nil && config.IsNotExist(err) {
			return config.ProjectConfig{}, nil
		}
		return cfg, err
	},
	resolve:          maven.Resolve,
	validateResolved: maven.Validate,
	buildCommand:     maven.BuildCommand,
	lookupEnv: func() map[string]string {
		result := map[string]string{}
		for _, key := range []string{
			"JAVA_HOME", "MAVEN_HOME", "M2_HOME",
			"TAVI_JDK", "TAVI_MAVEN", "TAVI_MAVEN_HOME", "TAVI_SETTINGS", "TAVI_LOCAL_REPO",
		} {
			if value := os.Getenv(key); value != "" {
				result[key] = value
			}
		}
		return result
	},
	promptInit: defaultPromptInit,
	executeCommand: func(cmd *exec.Cmd) error {
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return process.Exec(cmd)
	},
}

func userHomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}
