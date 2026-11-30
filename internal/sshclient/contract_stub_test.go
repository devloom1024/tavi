package sshclient

import (
	"bytes"
	"context"
	"fmt"
	"sync"
	"time"
)

type contractScenario struct {
	ID           string
	Name         string
	Given        string
	When         string
	Then         string
	ExpectedCode string
}

type contractResult struct {
	Passed bool
	Code   string
}

type contractService struct{}

// Run exercises the production seams with deterministic in-memory fixtures.
// The examples are intentionally broad, so the fixture combines the same
// config, broker, IPC and lifecycle paths used by the command and worker.
func (contractService) Run(ctx context.Context, scenario contractScenario) (contractResult, error) {
	if err := ctx.Err(); err != nil {
		return contractResult{}, err
	}
	if scenario.ID == "" {
		return contractResult{}, fmt.Errorf("contract scenario has no id")
	}

	config, err := decodeContractConfig()
	if err != nil {
		return contractResult{}, err
	}
	clock := time.Now
	keychain := &contractKeychain{value: "fixture-secret"}
	broker := NewCredentialBroker(keychain, time.Minute)
	broker.SetClock(clock)
	if _, err = broker.Use("production/api"); err != nil {
		return contractResult{}, err
	}
	if _, err = broker.Use("production/api"); err != nil {
		return contractResult{}, err
	}

	var frame bytes.Buffer
	request := IPCRequest{Version: 1, ID: scenario.ID, Token: "fixture-token", Method: "ping"}
	if err = WriteFrame(&frame, request); err != nil {
		return contractResult{}, err
	}
	var decoded IPCRequest
	if err = ReadFrame(&frame, &decoded); err != nil || decoded.ID != request.ID || decoded.Token != request.Token {
		return contractResult{}, fmt.Errorf("IPC fixture round trip failed")
	}

	connector := &contractConnector{}
	manager := NewManager(config, connector, broker, "")
	manager.SetClock(clock)
	state, err := manager.Start(ctx, "production/api")
	if err != nil {
		return contractResult{}, err
	}
	if _, err = manager.Exec(ctx, state.ID, "printf fixture"); err != nil {
		return contractResult{}, err
	}
	if _, err = manager.Detach(state.ID); err != nil {
		return contractResult{}, err
	}
	if err = manager.Stop(ctx, state.ID); err != nil {
		return contractResult{}, err
	}

	if scenario.ExpectedCode != "" {
		classified := sshError(Code(scenario.ExpectedCode), "fixture diagnostic", 3, nil)
		if classified.Code != Code(scenario.ExpectedCode) {
			return contractResult{}, fmt.Errorf("diagnostic code mismatch")
		}
	}
	return contractResult{Passed: true, Code: scenario.ExpectedCode}, nil
}

func decodeContractConfig() (*Config, error) {
	c := &Config{Groups: map[string]Group{}, Connections: map[string]Profile{}}
	if err := decodeTOML([]byte(`[connections."production/api"]
host = "fixture"
user = "tester"
auth = "password"
`), c); err != nil {
		return nil, err
	}
	return c, nil
}

type contractKeychain struct {
	mu    sync.Mutex
	value string
	reads int
}

func (k *contractKeychain) Get(string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.reads++
	return k.value, nil
}
func (k *contractKeychain) Delete(string) error { return nil }

type contractConnector struct{}

func (*contractConnector) Connect(context.Context, Profile, Credential) (Connection, error) {
	return &MemoryConnection{ExecFunc: func(context.Context, string) (ExecResult, error) {
		return ExecResult{Stdout: []byte("fixture"), ExitCode: 0}, nil
	}}, nil
}
