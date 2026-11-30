package cmd

import (
	"os/exec"

	"github.com/spf13/cobra"

	"tavi/internal/config"
	"tavi/internal/tools/maven"
)

func baseTestDeps() commandDeps {
	return commandDeps{
		getwd:            func() (string, error) { return `D:/test`, nil },
		userHomeDir:      func() string { return `D:/home` },
		loadGlobal:       func(string) (config.GlobalConfig, error) { return config.GlobalConfig{}, nil },
		loadProject:      func(string) (config.ProjectConfig, error) { return config.ProjectConfig{}, nil },
		detectJDKVersion: func(string) string { return "" },
		resolve: func(config.ProjectConfig, config.GlobalConfig, map[string]string, string) (maven.Config, error) {
			return maven.Config{JavaCmd: `java`, MavenHome: `maven`, ProjectDir: `D:/test`}, nil
		},
		validateResolved: func(maven.Config) error { return nil },
		buildCommand: func(cfg maven.Config, mavenArgs []string) (*exec.Cmd, error) {
			cmd := exec.Command(cfg.JavaCmd, mavenArgs...)
			cmd.Dir = cfg.ProjectDir
			return cmd, nil
		},
		lookupEnv:      func() map[string]string { return map[string]string{} },
		promptInit:     func(*cobra.Command, bool) (promptAnswers, error) { return promptAnswers{}, nil },
		executeCommand: func(*exec.Cmd) error { return nil },
	}
}

func executeForTest(cmd *cobra.Command) ([]string, error) {
	original := deps
	defer func() { deps = original }()
	deps = baseTestDeps()
	var captured []string
	deps.buildCommand = func(cfg maven.Config, args []string) (*exec.Cmd, error) {
		captured = append([]string(nil), args...)
		return exec.Command(cfg.JavaCmd, args...), nil
	}
	err := cmd.Execute()
	return captured, err
}
