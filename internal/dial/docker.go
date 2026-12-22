package dial

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/logattr"
)

const (
	dockerCommand = "docker"
	dockerPort    = "port"
	dockerInspect = "inspect"
	endOfFlags    = "--"

	containerIPsFormat = "{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}"
	dockerExitGrace    = time.Second

	// knownAddressShare leaves time for a second attempt: connecting to the
	// address of a container that is gone can hang instead of being refused.
	knownAddressShare = 2
)

var loopback = netip.AddrFrom4([4]byte{127, 0, 0, 1})

type dockerRunner func(ctx context.Context, args ...string) ([]byte, error)

func runDocker(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, dockerCommand, args...) //nolint:gosec // argv, never a shell string
	cmd.WaitDelay = dockerExitGrace
	return cmd.Output()
}

type containerDialer struct {
	docker  config.Docker
	timeout time.Duration
	run     dockerRunner
	log     *slog.Logger

	mu        sync.Mutex
	reachable map[uint16]netip.AddrPort
}

func newContainerDialer(docker config.Docker, timeout time.Duration, run dockerRunner, log *slog.Logger) *containerDialer {
	return &containerDialer{
		docker:    docker,
		timeout:   timeout,
		run:       run,
		log:       log,
		reachable: map[uint16]netip.AddrPort{},
	}
}

func (d *containerDialer) Close() error { return nil }

func (d *containerDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	asked, err := parseTarget(network, address)
	if err != nil {
		return nil, err
	}
	port := asked.port
	if d.docker.Port != 0 {
		port = d.docker.Port
	}
	ctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()

	if known, ok := d.known(port); ok {
		conn, err := d.connectKnown(ctx, known, asked)
		if err == nil {
			return conn, nil
		}
		d.forget(port, known)
		d.log.Debug("container moved, resolving it again", logContainer, d.docker.Container, logAddress, known, logattr.Error(err))
	}
	resolved, err := d.resolve(ctx, port)
	if err != nil {
		return nil, err
	}
	conn, err := d.connect(ctx, resolved, asked)
	if err != nil {
		return nil, err
	}
	d.remember(port, resolved)
	return conn, nil
}

func (d *containerDialer) known(port uint16) (netip.AddrPort, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	address, ok := d.reachable[port]
	return address, ok
}

func (d *containerDialer) remember(port uint16, address netip.AddrPort) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reachable[port] = address
}

func (d *containerDialer) forget(port uint16, address netip.AddrPort) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.reachable[port] == address {
		delete(d.reachable, port)
	}
}

func (d *containerDialer) connectKnown(ctx context.Context, address netip.AddrPort, asked target) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, d.timeout/knownAddressShare)
	defer cancel()
	return d.connect(ctx, address, asked)
}

func (d *containerDialer) connect(ctx context.Context, address netip.AddrPort, asked target) (net.Conn, error) {
	var dialer net.Dialer
	conn, err := dialer.DialTCP(ctx, NetworkTCP, netip.AddrPort{}, address)
	if err != nil {
		return nil, fmt.Errorf("connect to container %q: %w", d.docker.Container, err)
	}
	return containerConn{TCPConn: conn, asked: asked}, nil
}

func (d *containerDialer) resolve(ctx context.Context, port uint16) (netip.AddrPort, error) {
	published, err := d.run(ctx, dockerPort, endOfFlags, d.docker.Container, strconv.FormatUint(uint64(port), 10)+"/"+NetworkTCP)
	if err == nil {
		if address, ok := publishedAddress(string(published)); ok {
			return address, nil
		}
	} else if _, exited := errors.AsType[*exec.ExitError](err); !exited || ctx.Err() != nil {
		return netip.AddrPort{}, d.commandError(ctx, "published port", err)
	}

	ips, err := d.run(ctx, dockerInspect, "-f", containerIPsFormat, endOfFlags, d.docker.Container)
	if err != nil {
		return netip.AddrPort{}, d.commandError(ctx, "IP address", err)
	}
	for field := range strings.FieldsSeq(string(ips)) {
		if ip, err := netip.ParseAddr(field); err == nil {
			return netip.AddrPortFrom(ip, port), nil
		}
	}
	return netip.AddrPort{}, fmt.Errorf("container %q: port %d is not published and the container has no network IP", d.docker.Container, port)
}

func (d *containerDialer) commandError(ctx context.Context, attempt string, err error) error {
	attempt = fmt.Sprintf("find the %s of container %q", attempt, d.docker.Container)
	if ctx.Err() != nil {
		return fmt.Errorf("%s: %w", attempt, ctx.Err())
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return fmt.Errorf("%s: docker: %s: %w", attempt, strings.TrimSpace(string(exit.Stderr)), err)
	}
	return fmt.Errorf("%s: run docker (is it installed and on PATH?): %w", attempt, err)
}

func publishedAddress(output string) (netip.AddrPort, bool) {
	for line := range strings.Lines(output) {
		line = strings.TrimSpace(line)
		colon := strings.LastIndexByte(line, ':')
		if colon < 0 {
			continue
		}
		port, err := strconv.ParseUint(line[colon+1:], 10, 16)
		if err != nil {
			continue
		}
		ip, err := netip.ParseAddr(strings.Trim(line[:colon], "[]"))
		if err != nil {
			continue
		}
		if ip.IsUnspecified() {
			ip = loopback
		}
		return netip.AddrPortFrom(ip, uint16(port)), true
	}
	return netip.AddrPort{}, false
}

type containerConn struct {
	*net.TCPConn
	asked target
}

func (c containerConn) RemoteAddr() net.Addr { return c.asked }
