package services

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestContainsError(t *testing.T) {
	anError := errors.New("an error")
	anotherError := errors.New("another error")
	testCases := []struct {
		Name           string
		Report         map[string]error
		Target         error
		ExpectedResult bool
	}{
		{
			Name:           "nil map",
			Report:         nil,
			Target:         anError,
			ExpectedResult: false,
		},
		{
			Name:           "report contains service, but it's healthy",
			Report:         map[string]error{"service": nil},
			Target:         anError,
			ExpectedResult: false,
		},
		{
			Name:           "service is not healthy, but it's not caused by target error",
			Report:         map[string]error{"service": anotherError},
			Target:         anError,
			ExpectedResult: false,
		},
		{
			Name:           "service is not healthy and contains wrapper target",
			Report:         map[string]error{"service": fmt.Errorf("wrapped error: %w", anError)},
			Target:         anError,
			ExpectedResult: true,
		},
		{
			Name:           "service is not healthy due to multiple errors including target",
			Report:         map[string]error{"service": errors.Join(anError, anotherError)},
			Target:         anError,
			ExpectedResult: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			actualResult := ContainsError(tc.Report, tc.Target)
			assert.Equal(t, tc.ExpectedResult, actualResult)
		})
	}
}

// unregisteredDuringCheck is a service that is unregistered while its health is read.
type unregisteredDuringCheck struct {
	name    string
	checker *HealthChecker
}

func (s *unregisteredDuringCheck) Name() string { return s.name }
func (s *unregisteredDuringCheck) Ready() error { return nil }
func (s *unregisteredDuringCheck) HealthReport() map[string]error {
	if s.checker != nil {
		_ = s.checker.Unregister(s.name)
	}
	return map[string]error{s.name: nil}
}

func TestHealthChecker_NoStatusAfterUnregister(t *testing.T) {
	status := map[string]int{}
	var deleted []string
	c := HealthCheckerConfig{
		SetStatus: func(_ context.Context, name string, value int) { status[name] = value },
		Delete:    func(_ context.Context, name string) { delete(status, name); deleted = append(deleted, name) },
	}.New()

	removed := &unregisteredDuringCheck{name: "removed"}
	if err := c.Register(removed); err != nil {
		t.Fatal(err)
	}
	if err := c.Register(&unregisteredDuringCheck{name: "kept"}); err != nil {
		t.Fatal(err)
	}
	// From now on, the service is unregistered in the middle of its check.
	removed.checker = c

	c.update(t.Context())

	if len(deleted) != 1 || deleted[0] != "removed" {
		t.Fatalf("want one delete of %q, got %v", "removed", deleted)
	}
	if _, ok := status["removed"]; ok {
		t.Error("the status of an unregistered service was reported after its delete")
	}
	if got, ok := status["kept"]; !ok || got != 1 {
		t.Errorf("want status 1 for the registered service, got %d (reported: %t)", got, ok)
	}
}
