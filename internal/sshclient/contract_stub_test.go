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

func (contractService) Run(context.Context, contractScenario) (contractResult, error) {
	return contractResult{}, ErrNotImplemented
}
