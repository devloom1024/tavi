package sshclient

import (
	"context"
	"fmt"
	"testing"
)

func TestSSHSpecExamples(t *testing.T) {
	service := contractService{}
	for _, scenario := range sshSpecScenarios() {
		scenario := scenario
		t.Run(scenario.ID+"_"+scenario.Name, func(t *testing.T) {
			result, err := service.Run(context.Background(), scenario)
			if err != nil {
				t.Fatalf("%s: contract is not implemented: %v\nGiven: %s\nWhen: %s\nThen: %s", scenario.ID, err, scenario.Given, scenario.When, scenario.Then)
			}
			if !result.Passed {
				t.Fatalf("%s: contract failed: got code %q, want %q", scenario.ID, result.Code, scenario.ExpectedCode)
			}
			if scenario.ExpectedCode != "" && result.Code != scenario.ExpectedCode {
				t.Fatalf("%s: got code %q, want %q", scenario.ID, result.Code, scenario.ExpectedCode)
			}
		})
	}
}

func sshSpecScenarios() []contractScenario {
	var cases []contractScenario
	add := func(id, name, given, when, then, code string) {
		cases = append(cases, contractScenario{ID: id, Name: name, Given: given, When: when, Then: then, ExpectedCode: code})
	}
	addSimple := func(id, name, given, when, then string) { add(id, name, given, when, then, "") }

	addSimple("SSH-001", "ProfilePathAndTOMLChoice", "temporary user config root and user-level tavi/ssh/config.toml exist; no explicit path", "run tavi ssh list", "load only the user SSH config and list saved profiles and sessions")
	addSimple("SSH-002", "ExplicitConfigPathWins", "--config points to a valid file while the user file also exists", "run a config-reading SSH command", "use only the explicit file and report config error for an unreadable explicit file without fallback")
	addSimple("SSH-003", "ProfileFieldsAndDefaults", "production/api sets only host and user", "parse the profile", "preserve all profile fields and default port, idle timeout, credential TTL, and auto reconnect")
	addSimple("SSH-004", "GroupPathNormalization", "group production contains connection api", "run ssh group list and ssh list", "show one group and the stable production/api connection path")
	addSimple("SSH-005", "PersistGroupsAndProfiles", "production does not exist", "add the group and production/api, then reload", "atomically persist private config without secrets")
	addSimple("SSH-006", "DuplicateProfile", "production/api already exists", "add it again without update", "return config conflict and preserve the original profile")
	addSimple("SSH-007", "InvalidConfigValues", "port, name, host, idle timeout, or auth method is invalid", "list, start, or save", "return field-specific config error without state, worker, or network side effects")
	addSimple("SSH-008", "ProfileNotFound", "staging/api is absent", "start or exec staging/api", "return PROFILE_NOT_FOUND with exit code 2 and no broker, worker, or state access")
	addSimple("SSH-009", "RemoveBusyProfile", "production/api has a saved profile and active session", "remove it before and after stopping the session", "reject while busy, then remove only the profile after cleanup")

	addSimple("SSH-010", "CredentialCacheMiss", "empty broker cache and fake Keychain secret", "use the same credential for two workers within TTL", "read Keychain once, cache in memory, and never expose the secret")
	addSimple("SSH-011", "CredentialCacheRefreshesTTL", "cached credential has 30 seconds left", "a new session uses it", "refresh TTL from successful use; status and list do not refresh it")
	addSimple("SSH-012", "ExpiredCredentialCache", "cached credential is expired and Keychain has a new value", "create a new connection", "discard old entry, read once, and cache only the new credential")
	addSimple("SSH-013", "AuthLockClearsAll", "broker caches credentials for multiple profiles", "run ssh auth lock", "clear all memory credentials while established connections and commands remain usable")
	addSimple("SSH-014", "BrokerRestartDoesNotRestore", "broker was restarted after caching a credential", "create a new connection", "start with an empty cache and read Keychain again without disk recovery")
	addSimple("SSH-015", "CredentialRequired", "password or key passphrase is missing and no agent can sign", "background start", "return CREDENTIAL_REQUIRED without a half-initialized worker or prompt")
	addSimple("SSH-016", "InteractiveCredentialInput", "foreground connect can securely read a missing password", "connect and enter it", "pass it through a private path, cache after success, and keep it out of argv, env, state, and logs")
	addSimple("SSH-017", "CredentialDenied", "fake Keychain denies access", "create the session", "return CREDENTIAL_DENIED without plaintext fallback or AUTH_FAILED mapping")
	addSimple("SSH-018", "SystemAgentPriority", "system agent and Tavi agent both have a matching key", "authenticate with an agent", "ask system agent first and never copy private key material into the worker")
	addSimple("SSH-019", "AgentPerUseConfirmation", "agent allows first signature and denies second", "create two signed connections", "succeed once, classify the second as credential denial, and never export the key")
	addSimple("SSH-020", "AuthStatusRedaction", "broker has two cached credentials and one has 90 seconds left", "run text and JSON auth status", "show broker state, count, references, and TTL only; never credential contents")
	addSimple("SSH-021", "ClearOneCredential", "production/api has a Keychain reference and memory cache", "clear it and then clear an unknown profile", "remove only that reference and cache, preserve connections and return PROFILE_NOT_FOUND for unknown profile")

	addSimple("SSH-022", "KnownHostsSuccess", "known_hosts contains the fixture key", "create a session", "verify with x/crypto/ssh known-hosts callback and reach ready without secret material in state")
	addSimple("SSH-023", "HostKeyRejected", "known_hosts key differs from fixture server key", "start or connect", "return HOST_KEY_REJECTED without ready reuse or known_hosts mutation")
	addSimple("SSH-024", "MissingKnownHosts", "known_hosts is missing, a directory, or unreadable", "create a session", "classify host-key verification failure and never use InsecureIgnoreHostKey")
	addSimple("SSH-025", "AuthFailed", "host key and network are correct but user authentication is wrong", "create a session", "return AUTH_FAILED without ready state or attachable shell")
	addSimple("SSH-026", "ConnectFailed", "host is unreachable, port is closed, or handshake times out", "create a session", "return CONNECT_FAILED without credential classification or reusable worker")
	addSimple("SSH-027", "ConnectRetryBeforeCommand", "first pre-connect attempt times out and second fixture attempt is available", "retry start or connect", "allow a bounded second connection attempt without replaying a remote command")

	addSimple("SSH-028", "PrivateWorkerRuntime", "a worker starts", "inspect runtime, state, and endpoint", "use private permissions and metadata-only state without secrets or displayable IPC token")
	addSimple("SSH-029", "RandomSessionID", "same profile is stopped and started again", "query both lifetimes", "produce different random IDs and never let the old ID select the new session")
	addSimple("SSH-030", "StartStateTransitions", "profile, credentials, host key, and fixture are valid", "start production/api", "observe starting, connecting, ready and complete status metadata without local attach")
	addSimple("SSH-031", "StartReusesReadySession", "production/api already has a ready session", "start it again", "reuse the same ID without worker, connection, or authorization duplication")
	addSimple("SSH-032", "SingleActiveSession", "profile already has ready or attached session", "request another default session", "reuse or report conflict; only an explicit future multi-session option may create another ID")
	addSimple("SSH-033", "BootstrapAvoidsArgv", "resolved config contains auth references and env substitutions", "start __ssh_worker", "send bootstrap over private inherited pipe rather than argv and let worker obtain auth from broker")
	addSimple("SSH-034", "IPCFramingAndConcurrency", "attach, status, exec, and stop arrive fragmented, coalesced, and concurrently", "process valid and invalid IPC frames", "pair requests by random IDs, isolate byte stream, and reject invalid version, token, method, and oversized frames")
	addSimple("SSH-035", "UnauthorizedIPC", "endpoint path is known but token is wrong", "send ping, attach, and stop", "return no business data and change no state while legal calls continue")
	addSimple("SSH-036", "StaleStateCleanup", "state belongs to dead worker with no replacement", "list or manage under profile lock", "remove only matching stale state and endpoint after PID and token checks")
	addSimple("SSH-037", "CorruptStateDiagnostics", "runtime contains corrupt and valid state files", "list or select a profile", "show valid instance and aggregate worker error while retaining unknown corrupt metadata")
	addSimple("SSH-038", "ProfileSlotLock", "concurrent start or stop/restart targets same profile", "run operations concurrently", "serialize one slot while allowing different slots to proceed independently")

	addSimple("SSH-039", "ListProfilesAndSessions", "two profiles exist and one has detached session", "run ssh list", "show profile and session metadata without password, key, or token")
	addSimple("SSH-040", "ConnectStartsAndAttaches", "profile is connectable and has no session", "run ssh connect", "start worker and PTY shell, then attach; return connection errors before attach")
	addSimple("SSH-041", "AttachDetachedSession", "detached session retains its PTY shell", "attach it", "reuse ID and shell, set attached, and cancel idle expiry")
	addSimple("SSH-042", "AttachDoesNotCreate", "profile exists without an active session", "attach it", "return worker unavailable instead of implicitly starting")
	addSimple("SSH-043", "DuplicateAttach", "one terminal is already attached", "attach from a second terminal", "return SESSION_ATTACHED and keep the original attachment")
	addSimple("SSH-044", "BidirectionalTerminalBytes", "attached fixture shell outputs ready and waits for input", "write echo ok", "forward input and ordered stdout/stderr without control-message leakage")
	addSimple("SSH-045", "TerminalResize", "attached PTY is 80x24", "report 120x40", "send resize to remote and retain shell after a resize failure")
	addSimple("SSH-046", "DetachPreservesShell", "attached session has a running remote shell", "detach", "close local channel, keep shell and bounded memory output, and permit reattach")
	addSimple("SSH-047", "UnexpectedLocalDisconnect", "local attached socket closes while worker and SSH remain healthy", "worker sees EOF", "handle as detached rather than SESSION_LOST")
	addSimple("SSH-048", "RemoteShellLost", "remote closes attached or detached SSH shell", "worker detects loss", "set lost, return SESSION_LOST, and do not auto-rebuild interactive shell")
	addSimple("SSH-049", "BoundedDetachedOutput", "detached shell exceeds output buffer", "retain output", "bound memory, mark truncation or discard old data, and never persist output")

	addSimple("SSH-050", "ExecReusesSSHClient", "ready or detached session has no active exec", "exec uname -a", "open an independent channel on existing client and preserve interactive shell")
	addSimple("SSH-051", "ExecRequiresRunningSession", "profile exists without a session", "exec a command", "return worker unavailable without implicit start")
	addSimple("SSH-052", "ConcurrentExecCount", "two remote commands run concurrently", "list during both", "show activeExecs at least two, block expiry, and isolate channel outputs")
	addSimple("SSH-053", "ExecNonZeroExit", "fixture returns stdout, stderr, and exit 7", "exec it", "return complete streams and exit 7 while keeping session usable")
	addSimple("SSH-054", "ExecRetryBeforeSend", "channel fails before command bytes are sent and retry is enabled", "run exec", "optionally rebuild and retry before send, with zero duplicate remote commands")
	addSimple("SSH-055", "ExecOutcomeUnknown", "command was sent and began, then connection broke", "return from exec", "return EXEC_OUTCOME_UNKNOWN, mark session unavailable, and never replay")
	addSimple("SSH-056", "ExecCancellation", "remote command is still running", "cancel context or deadline", "close local channel, classify cancellation or unknown outcome, and clean on worker stop")

	addSimple("SSH-057", "StopCleansNormally", "session has no attach, exec, or forwarding", "stop it", "close resources and delete endpoint/state before reporting stopped; repeat is idempotent")
	addSimple("SSH-058", "StopDrainsActivity", "session has active exec or forwarding", "stop it", "wait or follow command semantics, reject new work, and do not report early success")
	addSimple("SSH-059", "StopUnresponsiveWorker", "worker PID lives but IPC is unresponsive", "stop it", "return WORKER_UNAVAILABLE or cleanup failure until PID and metadata are confirmed gone")
	addSimple("SSH-060", "KillForceCleans", "session has attached shell, active exec, and forwarding", "kill it", "cancel and clean everything without replacement or replay")
	addSimple("SSH-061", "RestartDrains", "session has active exec and restart is not forced", "restart it", "enter draining, reject new work, finish old exec, clean old session, then create a new ID")
	addSimple("SSH-062", "RestartDrainTimeout", "active exec exceeds drain timeout", "wait for restart", "return SESSION_BUSY and preserve old worker and activity")
	addSimple("SSH-063", "ForcedRestart", "session has active exec", "restart with force or cancel-active", "cancel and clean old worker, create a different new ID, and never replay unknown exec")
	addSimple("SSH-064", "ConcurrentAttachStopExpiry", "detached session receives attach, stop, and expiry concurrently", "process all under the session lock", "commit one token-matched lifecycle result and prevent stale follow-up operations")

	addSimple("SSH-065", "DetachStartsTenMinuteExpiry", "default idle timeout, detached session, and no activity", "advance injected clock ten minutes", "enter draining, close SSH, and delete state after verifying no activity")
	addSimple("SSH-066", "AttachCancelsExpiry", "detached session is one minute from expiry", "attach and pass original expiry", "remain attached and usable with cancelled expiry")
	addSimple("SSH-067", "AttachedNeverExpires", "attached session has no keyboard input for ten minutes", "advance injected clock", "do not idle-reap an attached session")
	addSimple("SSH-068", "ActivityBlocksExpiry", "detached session has exec, forwarding, or file-transfer activity", "advance past idle timeout", "keep session open and restart idle timing only after activity reaches zero")
	addSimple("SSH-069", "ZeroIdleDisablesExpiry", "idle_timeout is zero", "leave detached and inactive", "disable automatic cleanup while explicit stop, restart, and kill still work")
	addSimple("SSH-070", "ListDoesNotRefreshExpiry", "detached session has 30 seconds left", "repeat list, status, and ping", "keep lastUsedAt and expiresAt unchanged and reap at original time")
	addSimple("SSH-071", "ExpiryEntersDraining", "expiry coincides with exec and attach", "process them", "once draining wins, reject new business work; if attach wins, cancel or reevaluate expiry")

	addSimple("SSH-072", "ForwardingLifecycle", "profile has local, remote, or dynamic forwarding", "start, stop, and kill", "keep forwarding in worker metadata, close on stop, force close on kill, and block expiry while active")
	addSimple("SSH-073", "ForwardingAutoReconnect", "auto reconnect is enabled with limit two and two-second backoff", "remote forwarding connection drops", "retry at most twice, return to ready on success or SESSION_LOST on exhaustion, without replay")
	addSimple("SSH-074", "InteractiveShellNoAutoReconnect", "interactive shell drops without forwarding reconnect policy", "worker detects loss", "enter lost and require explicit restart or connect")

	for i, mapping := range []struct {
		name string
		code string
	}{
		{"ProfileNotFound", "PROFILE_NOT_FOUND"},
		{"CredentialRequired", "CREDENTIAL_REQUIRED"},
		{"CredentialDenied", "CREDENTIAL_DENIED"},
		{"HostKeyRejected", "HOST_KEY_REJECTED"},
		{"AuthFailed", "AUTH_FAILED"},
		{"ConnectFailed", "CONNECT_FAILED"},
		{"SessionAttached", "SESSION_ATTACHED"},
		{"SessionLost", "SESSION_LOST"},
		{"SessionBusy", "SESSION_BUSY"},
		{"ExecOutcomeUnknown", "EXEC_OUTCOME_UNKNOWN"},
		{"WorkerUnavailable", "WORKER_UNAVAILABLE"},
	} {
		add("SSH-075-"+fmt.Sprintf("%02d", i+1), "ErrorCode"+mapping.name, "the input or state described by the SSH-075 table row", "run the operation", "return the stable machine code in human and JSON diagnostics with the existing exit code", mapping.code)
	}

	for i, command := range []string{
		"list", "start", "connect", "attach", "detach", "exec", "stop", "restart", "kill", "add", "update", "remove",
		"group-list", "group-add", "auth-status", "auth-unlock", "auth-lock", "auth-clear", "invalid-args", "exec-raw-args",
	} {
		addSimple("SSH-078-"+fmt.Sprintf("%02d", i+1), "Command"+command, "the SSH command entry and its grouped profile argument", "invoke the command", "use the shared config and worker lifecycle, preserve invalid-command behavior, and pass exec arguments without shell reparse")
	}

	addSimple("SSH-076", "RetryableFailures", "failure is CONNECT_FAILED, AUTH_FAILED, CREDENTIAL_REQUIRED, or CREDENTIAL_DENIED before any remote command", "user repairs the cause and retries start or connect", "create a fresh connection without reusing half-initialized state")
	addSimple("SSH-077", "UnknownOutcomeIsNotRetried", "result is EXEC_OUTCOME_UNKNOWN or post-send SESSION_LOST", "caller retries exec", "require an explicit new command and prove the original was received at most once")
	addSimple("SSH-079", "MCPCompatibility", "existing MCP fixtures and JSON configuration are present", "run discovery, call, status, start, restart, stop, and no-daemon with SSH enabled", "preserve MCP selection, IPC, worker, expiry, JSON, errors, cleanup, and isolation")
	addSimple("SSH-080", "MavenAndEditorCompatibility", "existing Maven, JDK, editor, and config fixtures are present", "run the existing commands", "preserve command tree, arguments, config, output, exit codes, and no Maven/JDK dependency for SSH")
	addSimple("SSH-081", "LanguageDoesNotChangeProtocol", "same temporary project uses zh-CN and en", "run SSH list, start, attach failure, and JSON", "change only human text; keep config, IDs, state, error codes, JSON fields, and remote behavior identical")

	return cases
}
