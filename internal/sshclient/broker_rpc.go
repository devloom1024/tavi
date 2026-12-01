package sshclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"tavi/internal/logging"
)

type brokerRPCRequest struct {
	Token   string        `json:"token"`
	Method  string        `json:"method"`
	Profile string        `json:"profile,omitempty"`
	TTL     time.Duration `json:"ttl,omitempty"`
}

type brokerBootstrap struct {
	Token string `json:"token"`
}
type brokerRPCResponse struct {
	Credential Credential         `json:"credential,omitempty"`
	Statuses   []CredentialStatus `json:"statuses,omitempty"`
	Error      *Error             `json:"error,omitempty"`
}

func brokerSocket(runtimeDir string) string    { return brokerEndpoint(runtimeDir) }
func brokerTokenPath(runtimeDir string) string { return filepath.Join(runtimeDir, "broker.token") }

func readBrokerToken(runtimeDir string) (string, error) {
	token, err := os.ReadFile(brokerTokenPath(runtimeDir))
	if err != nil {
		return "", err
	}
	if len(token) == 0 {
		return "", errors.New("credential broker token is empty")
	}
	return string(token), nil
}

// EnsureCredentialBroker starts the per-user broker process when needed. The
// broker keeps plaintext only in its own memory and exposes a private socket
// inside the 0700 runtime directory.
func EnsureCredentialBroker(ctx context.Context, runtimeDir, binary string) error {
	if runtimeDir == "" || binary == "" {
		return nil
	}
	if err := os.MkdirAll(runtimeDir, 0700); err != nil {
		return err
	}
	if conn, err := dialEndpoint(ctx, brokerSocket(runtimeDir)); err == nil {
		_ = conn.Close()
		if _, tokenErr := readBrokerToken(runtimeDir); tokenErr == nil {
			return nil
		}
	}
	_ = os.Remove(brokerSocket(runtimeDir))
	_ = os.Remove(brokerTokenPath(runtimeDir))
	token := randomID()
	if err := writePrivateFile(brokerTokenPath(runtimeDir), []byte(token)); err != nil {
		return err
	}
	cmd := exec.Command(binary, "__ssh_broker", "--runtime", runtimeDir)
	if requestID := logging.RequestID(ctx); requestID != "" {
		cmd.Env = append(os.Environ(), "TAVI_REQUEST_ID="+requestID)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = os.Remove(brokerTokenPath(runtimeDir))
		return err
	}
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		_ = os.Remove(brokerTokenPath(runtimeDir))
		return err
	}
	go func() {
		_, _ = io.WriteString(stdin, `{"token":"`+token+`"}`+"\n")
		_ = stdin.Close()
		_, _ = cmd.Process.Wait()
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if conn, err := dialEndpoint(ctx, brokerSocket(runtimeDir)); err == nil {
			_ = conn.Close()
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = os.Remove(brokerTokenPath(runtimeDir))
	return errors.New("credential broker did not become ready")
}

func RunCredentialBroker(ctx context.Context, runtimeDir string, keychain Keychain, input ...io.Reader) error {
	logger := logging.FromContext(ctx)
	if logger != nil {
		logger = logger.WithComponent("credential-broker")
		logger.Event(ctx, "info", "broker.started", "Credential broker started", "started", nil)
	}
	if err := os.MkdirAll(runtimeDir, 0700); err != nil {
		return err
	}
	token := ""
	if len(input) > 0 && input[0] != nil {
		var boot brokerBootstrap
		if err := json.NewDecoder(io.LimitReader(input[0], MaxIPCFrame)).Decode(&boot); err != nil {
			return errors.New("invalid credential broker bootstrap")
		}
		token = boot.Token
	}
	if token == "" {
		token = randomID()
	}
	if existing, err := readBrokerToken(runtimeDir); err != nil {
		if err := writePrivateFile(brokerTokenPath(runtimeDir), []byte(token)); err != nil {
			return err
		}
	} else if existing != token {
		return errors.New("credential broker token does not match bootstrap")
	}
	_ = os.Remove(brokerSocket(runtimeDir))
	listener, err := listenEndpoint(brokerSocket(runtimeDir))
	if err != nil {
		return err
	}
	defer listener.Close()
	defer os.Remove(brokerTokenPath(runtimeDir))
	_ = os.Chmod(brokerSocket(runtimeDir), 0600)
	broker := NewCredentialBrokerWithRuntime(keychain, 0, "")
	brokerToken := token
	if logger != nil {
		logger.Event(ctx, "info", "broker.ready", "Credential broker is ready", "success", nil)
	}
	go func() { <-ctx.Done(); _ = listener.Close() }()
	for {
		conn, err := listener.Accept()
		if err != nil {
			return nil
		}
		go serveBrokerRPC(conn, broker, brokerToken)
	}
}

func serveBrokerRPC(conn net.Conn, broker *CredentialBroker, token string) {
	defer conn.Close()
	var request brokerRPCRequest
	if err := json.NewDecoder(io.LimitReader(conn, MaxIPCFrame)).Decode(&request); err != nil {
		return
	}
	response := brokerRPCResponse{}
	if request.Token == "" || request.Token != token {
		response.Error = sshError(CodeCredentialDenied, "credential broker authentication failed", 3, nil)
		_ = json.NewEncoder(conn).Encode(response)
		return
	}
	switch request.Method {
	case "get":
		var err error
		response.Credential, err = broker.UseFor(request.Profile, request.TTL)
		if err != nil {
			response.Error = errorValue(err)
		}
	case "unlock":
		var err error
		response.Credential, err = broker.Unlock(request.Profile)
		if err != nil {
			response.Error = errorValue(err)
		}
	case "lock":
		broker.Lock()
	case "clear":
		if err := broker.Clear(request.Profile); err != nil {
			response.Error = errorValue(err)
		}
	case "status":
		response.Statuses = broker.Status()
	default:
		response.Error = sshError(CodeWorkerUnavailable, "unknown broker method", 3, nil)
	}
	_ = json.NewEncoder(conn).Encode(response)
}

func (b *CredentialBroker) remoteCall(ctx context.Context, request brokerRPCRequest) (brokerRPCResponse, error) {
	token, err := readBrokerToken(filepath.Dir(b.remote))
	if err != nil {
		return brokerRPCResponse{}, err
	}
	request.Token = token
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= 5*time.Second {
		callCtx = ctx
	}
	conn, err := dialEndpoint(callCtx, b.remote)
	if err != nil {
		return brokerRPCResponse{}, err
	}
	defer conn.Close()
	if deadline, ok := callCtx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if err := json.NewEncoder(conn).Encode(request); err != nil {
		return brokerRPCResponse{}, err
	}
	var response brokerRPCResponse
	if err := json.NewDecoder(conn).Decode(&response); err != nil {
		return brokerRPCResponse{}, err
	}
	if response.Error != nil {
		return response, response.Error
	}
	return response, nil
}

func writePrivateFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".ssh-private-")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
