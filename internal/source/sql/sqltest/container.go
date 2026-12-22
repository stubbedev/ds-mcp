//go:build integration

package sqltest

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/stubbedev/ds-mcp/internal/dial"
)

const (
	startTimeout = 55 * time.Second
	stopTimeout  = 10 * time.Second
	pollInterval = 50 * time.Millisecond
)

// AwkwardPassword breaks everything that forgets to escape it.
const AwkwardPassword = `p@ss:w/rd%41#1? &='"\` //nolint:gosec // a password for throwaway containers

type Image struct {
	Name   string
	Port   string
	Memory int64
	Env    map[string]string
	Args   []string
	Ready  string
	// Times is how often the server says that it is ready.
	Times int
}

func (i Image) exposed() string { return i.Port + "/" + dial.NetworkTCP }

// Server finds its address again after a restart, when docker may publish another port.
type Server struct {
	container *testcontainers.DockerContainer
	image     Image
	address   atomic.Pointer[string]
}

func Start(t *testing.T, image Image) *Server {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), startTimeout)
	defer cancel()
	options := []testcontainers.ContainerCustomizer{
		testcontainers.WithExposedPorts(image.exposed()),
		testcontainers.WithEnv(image.Env),
		testcontainers.WithCmd(image.Args...),
		testcontainers.WithHostConfigModifier(func(host *container.HostConfig) {
			host.Memory = image.Memory
			host.MemorySwap = image.Memory
		}),
		testcontainers.WithWaitStrategyAndDeadline(startTimeout, wait.ForLog(image.Ready).WithOccurrence(image.Times)),
	}
	c, err := testcontainers.Run(ctx, image.Name, options...)
	testcontainers.CleanupContainer(t, c)
	if err != nil {
		t.Fatalf("start %s: %v", image.Name, err)
	}
	s := &Server{container: c, image: image}
	s.locate(ctx, t)
	return s
}

func (s *Server) locate(ctx context.Context, t *testing.T) {
	t.Helper()
	address, err := s.container.PortEndpoint(ctx, s.image.exposed(), "")
	if err != nil {
		t.Fatal(err)
	}
	s.address.Store(&address)
}

func (s *Server) Address() string { return *s.address.Load() }

// Restart stops and starts the server and waits until answers returns no error.
func (s *Server) Restart(t *testing.T, answers func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), startTimeout)
	defer cancel()
	grace := stopTimeout
	if err := s.container.Stop(ctx, &grace); err != nil {
		t.Fatal(err)
	}
	if err := s.container.Start(ctx); err != nil {
		t.Fatal(err)
	}
	s.locate(ctx, t)
	Eventually(t, func() bool { return answers(ctx) == nil })
}

func Eventually(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(startTimeout / 2)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatal("it did not happen in time")
		}
		time.Sleep(pollInterval)
	}
}
