package runproc

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"tavi/internal/javarun"
)

type Kind string

const (
	KindCmd  Kind = "cmd"
	KindJava Kind = "java"
)

type Mode string

const (
	ModeBackground Mode = "bg"
	ModeForeground Mode = "fg"
)

// ForegroundIO carries the terminal I/O streams attached to a foreground managed process.
type ForegroundIO struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

type Status string

const (
	StatusStarting Status = "starting"
	StatusBuilding Status = "building"
	StatusRunning  Status = "running"
	StatusStopping Status = "stopping"
	StatusStopped  Status = "stopped"
	StatusExited   Status = "exited"
	StatusFailed   Status = "failed"
)

// Active reports whether the instance has not yet reached a terminal state.
func (s Status) Active() bool {
	switch s {
	case StatusStarting, StatusBuilding, StatusRunning, StatusStopping:
		return true
	default:
		return false
	}
}

// Error codes returned by runproc operations.
const (
	ErrCodeNotFound       = "INSTANCE_NOT_FOUND"
	ErrCodeAmbiguous      = "INSTANCE_AMBIGUOUS"
	ErrCodeAlreadyRunning = "INSTANCE_ALREADY_RUNNING"
	ErrCodeStartFailed    = "START_FAILED"
	ErrCodeWaitTimeout    = "WAIT_TIMEOUT"
)

// CodedError carries a machine-readable code, exit code, and optional candidates.
type CodedError struct {
	Code       string     `json:"code"`
	Message    string     `json:"message"`
	Exit       int        `json:"-"`
	Candidates []Instance `json:"candidates,omitempty"`
	Cause      error      `json:"-"`
}

func (e *CodedError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code == "" {
		return e.Message
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *CodedError) Unwrap() error { return e.Cause }

func (e *CodedError) ExitCode() int {
	if e == nil || e.Exit == 0 {
		return 1
	}
	return e.Exit
}

// ExecSpec serializes a pre-resolved executable invocation (used for Maven build in worker).
type ExecSpec struct {
	Executable string   `json:"executable"`
	Args       []string `json:"args,omitempty"`
	Dir        string   `json:"dir"`
	Env        []string `json:"env,omitempty"`
}

// CmdLaunchSpec holds all parameters required to run a generic command target in the worker.
type CmdLaunchSpec struct {
	Executable string            `json:"executable"`
	Args       []string          `json:"args,omitempty"`
	WorkDir    string            `json:"workdir"`
	Env        map[string]string `json:"env,omitempty"`
}

// JavaLaunchSpec holds all parameters required to build (if Maven) and launch a Java process in the worker.
type JavaLaunchSpec struct {
	Mode        string              `json:"mode"` // "source" or "maven"
	JavaCmd     string              `json:"java_cmd"`
	JavaHome    string              `json:"java_home,omitempty"`
	JavaVersion string              `json:"java_version,omitempty"`
	WorkDir     string              `json:"workdir"`
	JVMArgs     []string            `json:"jvm_args,omitempty"`
	Entry       string              `json:"entry"`
	ProgramArgs []string            `json:"program_args,omitempty"`
	Shorten     javarun.ShortenMode `json:"shorten,omitempty"`
	MavenModule string              `json:"maven_module,omitempty"`
	MavenBuild  *ExecSpec           `json:"maven_build,omitempty"`
}

// LaunchSpec is the persisted, immutable specification used to start and restart a managed instance.
type LaunchSpec struct {
	Kind        Kind            `json:"kind"`
	Name        string          `json:"name"`
	Target      string          `json:"target,omitempty"`
	ProjectRoot string          `json:"project_root"`
	CommandLine string          `json:"command_line,omitempty"`
	Cmd         *CmdLaunchSpec  `json:"cmd,omitempty"`
	Java        *JavaLaunchSpec `json:"java,omitempty"`
}

func (s LaunchSpec) WorkDir() string {
	if s.Cmd != nil && s.Cmd.WorkDir != "" {
		return s.Cmd.WorkDir
	}
	if s.Java != nil && s.Java.WorkDir != "" {
		return s.Java.WorkDir
	}
	return s.ProjectRoot
}

// Instance is the public runtime snapshot of a managed process.
type Instance struct {
	ID          string     `json:"id"`
	ShortID     string     `json:"short_id"`
	Name        string     `json:"name"`
	Kind        Kind       `json:"kind"`
	Mode        Mode       `json:"mode,omitempty"`
	Target      string     `json:"target,omitempty"`
	ProjectRoot string     `json:"project_root"`
	WorkDir     string     `json:"workdir"`
	CommandLine string     `json:"command_line,omitempty"`
	Status      Status     `json:"status"`
	WorkerPID   int        `json:"worker_pid"`
	ChildPID    int        `json:"child_pid,omitempty"`
	ExitCode    *int       `json:"exit_code,omitempty"`
	Error       string     `json:"error,omitempty"`
	LogPath     string     `json:"log_path,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// EffectiveMode returns the instance execution mode, defaulting to background for legacy records.
func (i Instance) EffectiveMode() Mode {
	if i.Mode == ModeForeground {
		return ModeForeground
	}
	return ModeBackground
}

// IsForeground reports whether the instance is attached to a foreground terminal.
func (i Instance) IsForeground() bool {
	return i.Mode == ModeForeground
}

// diskState adds private IPC coordination fields persisted in state.json (0600) but excluded from public JSON.
type diskState struct {
	Instance
	Endpoint string `json:"endpoint,omitempty"`
	Token    string `json:"token,omitempty"`
}

type workerBootstrap struct {
	ID         string     `json:"id"`
	Token      string     `json:"token"`
	StateDir   string     `json:"state_dir"`
	RuntimeDir string     `json:"runtime_dir"`
	Endpoint   string     `json:"endpoint"`
	Spec       LaunchSpec `json:"spec"`
}

// ValidateName ensures an instance alias is safe for display and CLI lookup.
func ValidateName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", fmt.Errorf("instance name cannot be empty")
	}
	if len(trimmed) > 64 {
		return "", fmt.Errorf("instance name %q is too long (max 64 characters)", trimmed)
	}
	for _, r := range trimmed {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == '.', r == ':':
		default:
			return "", fmt.Errorf("invalid character %q in instance name %q", r, trimmed)
		}
	}
	return trimmed, nil
}

// DeriveName produces a clean default instance name from a target, class, file, or executable.
func DeriveName(preferred, fallback string) string {
	candidate := strings.TrimSpace(preferred)
	if candidate == "" {
		candidate = strings.TrimSpace(fallback)
	}
	if candidate == "" {
		return "process"
	}
	// Strip path prefixes and extensions for file/executable names.
	if strings.ContainsAny(candidate, `/\`) {
		candidate = filepath.Base(candidate)
	}
	if ext := filepath.Ext(candidate); ext != "" && len(candidate) > len(ext) {
		switch strings.ToLower(ext) {
		case ".java", ".exe", ".cmd", ".bat", ".sh", ".ps1":
			candidate = strings.TrimSuffix(candidate, ext)
		default:
			// For Java FQCN like com.example.ApiApplication, take the simple class name.
			if idx := strings.LastIndexByte(candidate, '.'); idx >= 0 && idx < len(candidate)-1 {
				candidate = candidate[idx+1:]
			}
		}
	}
	var b strings.Builder
	for _, r := range candidate {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-', r == '_', r == '.', r == ':':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-.")
	if out == "" {
		return "process"
	}
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

func shortIDOf(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}
