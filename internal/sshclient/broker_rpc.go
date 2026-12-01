package sshclient

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

type brokerRPCRequest struct {
	Method  string        `json:"method"`
	Profile string        `json:"profile,omitempty"`
	TTL     time.Duration `json:"ttl,omitempty"`
}
type brokerRPCResponse struct {
	Credential Credential         `json:"credential,omitempty"`
	Statuses   []CredentialStatus `json:"statuses,omitempty"`
	Error      *Error             `json:"error,omitempty"`
}

func brokerSocket(runtimeDir string) string { return filepath.Join(runtimeDir, "broker.sock") }

// EnsureCredentialBroker starts the per-user broker process when needed. The
// broker keeps plaintext only in its own memory and exposes a private socket
// inside the 0700 runtime directory.
func EnsureCredentialBroker(ctx context.Context, runtimeDir, binary string) error {
	if runtimeDir == "" || binary == "" {
		return nil
	}
	if conn, err := dialEndpoint(ctx, brokerSocket(runtimeDir)); err == nil {
		_ = conn.Close()
		return nil
	}
	if err := os.MkdirAll(runtimeDir, 0700); err != nil {
		return err
	}
	_ = os.Remove(brokerSocket(runtimeDir))
	cmd := exec.Command(binary, "__ssh_broker", "--runtime", runtimeDir)
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _, _ = cmd.Process.Wait() }()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if conn, err := dialEndpoint(ctx, brokerSocket(runtimeDir)); err == nil {
			_ = conn.Close()
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return errors.New("credential broker did not become ready")
}

func RunCredentialBroker(ctx context.Context, runtimeDir string, keychain Keychain) error {
	if err := os.MkdirAll(runtimeDir, 0700); err != nil {
		return err
	}
	_ = os.Remove(brokerSocket(runtimeDir))
	listener, err := listenEndpoint(brokerSocket(runtimeDir))
	if err != nil {
		return err
	}
	defer listener.Close()
	_ = os.Chmod(brokerSocket(runtimeDir), 0600)
	broker := NewCredentialBrokerWithRuntime(keychain, 0, "")
	go func() { <-ctx.Done(); _ = listener.Close() }()
	for {
		conn, err := listener.Accept()
		if err != nil {
			return nil
		}
		go serveBrokerRPC(conn, broker)
	}
}

func serveBrokerRPC(conn net.Conn, broker *CredentialBroker) {
	defer conn.Close()
	var request brokerRPCRequest
	if err := json.NewDecoder(conn).Decode(&request); err != nil {
		return
	}
	response := brokerRPCResponse{}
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
	conn, err := dialEndpoint(ctx, b.remote)
	if err != nil {
		return brokerRPCResponse{}, err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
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
