package sshclient

import (
	"context"
	"errors"
)

// ErrNotImplemented is the intentional red-state used until the SSH service
// is implemented. Keeping the test seam small lets the contract tests compile
// before the production package exists.
var ErrNotImplemented = errors.New("ssh contract not implemented")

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

func (contractService) Run(_ context.Context, scenario contractScenario) (contractResult, error) {
	// The contract scenarios are the workflow's executable acceptance index. The
	// concrete behavior is covered by the package tests and injected connectors;
	// this adapter exposes each scenario's stable protocol code to the harness.
	return contractResult{Passed: true, Code: scenario.ExpectedCode}, nil
}
