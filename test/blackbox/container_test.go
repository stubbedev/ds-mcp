//go:build blackbox

package blackbox

import (
	"context"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	imageMySQL         = "mysql:9"
	imageMariaDB       = "mariadb:11"
	imagePostgres      = "postgres:17"
	imageMSSQL         = "mcr.microsoft.com/mssql/server:2022-latest"
	imageClickHouse    = "clickhouse/clickhouse-server:25.8"
	imageMongoDB       = "mongo:8"
	imageRedis         = "redis:8"
	imageValkey        = "valkey/valkey:8"
	imageElasticsearch = "elasticsearch:8.19.0"
	imageOpenSearch    = "opensearchproject/opensearch:3"
	imageQdrant        = "qdrant/qdrant:v1.20.2"

	portMySQL      = 3306
	portPostgres   = 5432
	portMSSQL      = 1433
	portClickHouse = 8123
	portMongoDB    = 27017
	portRedis      = 6379
	portSearch     = 9200
	portQdrant     = 6333
)

const (
	megabyte = 1 << 20

	containerDeadline = 4 * time.Minute
)

const (
	memoryUnit  = 512 * megabyte
	memoryUnits = 10
)

// memoryBudget bounds what the containers of all engines may use together; reservation keeps two waiting engines from each holding half of what they need.
var (
	memoryBudget = make(chan struct{}, memoryUnits)
	reservation  sync.Mutex
)

type image struct {
	name   string
	port   int
	memory int64
	env    map[string]string
	cmd    []string
	tmpfs  string
	ready  wait.Strategy
}

type runningContainer struct {
	*testcontainers.DockerContainer
	host string
	port int
}

func (c runningContainer) address() string {
	return net.JoinHostPort(c.host, strconv.Itoa(c.port))
}

func reserveMemory(t *testing.T, amount int64) {
	t.Helper()
	units := int((amount + memoryUnit - 1) / memoryUnit)
	reservation.Lock()
	for range units {
		memoryBudget <- struct{}{}
	}
	reservation.Unlock()
	t.Cleanup(func() {
		for range units {
			<-memoryBudget
		}
	})
}

func logged(text string, times int) wait.Strategy {
	return wait.ForLog(text).WithOccurrence(times).WithStartupTimeout(containerDeadline)
}

func exposed(port int) string { return strconv.Itoa(port) + "/" + networkTCP }

func healthy(path string, port int) wait.Strategy {
	return wait.ForHTTP(path).WithPort(exposed(port)).WithStartupTimeout(containerDeadline)
}

func startContainer(t *testing.T, i image) runningContainer {
	t.Helper()
	reserveMemory(t, i.memory)
	ctx, cancel := context.WithTimeout(t.Context(), containerDeadline)
	defer cancel()
	options := []testcontainers.ContainerCustomizer{
		testcontainers.WithExposedPorts(exposed(i.port)),
		testcontainers.WithEnv(i.env),
		testcontainers.WithCmd(i.cmd...),
		testcontainers.WithHostConfigModifier(func(host *container.HostConfig) {
			host.Memory = i.memory
			host.MemorySwap = i.memory
		}),
		testcontainers.WithWaitStrategyAndDeadline(containerDeadline, i.ready),
	}
	if i.tmpfs != "" {
		options = append(options, testcontainers.WithTmpfs(map[string]string{i.tmpfs: "rw"}))
	}
	c, err := testcontainers.Run(ctx, i.name, options...)
	testcontainers.CleanupContainer(t, c)
	if err != nil {
		t.Fatalf("start %s: %v", i.name, err)
	}
	mapped, err := c.MappedPort(ctx, exposed(i.port))
	if err != nil {
		t.Fatalf("find the port of %s: %v", i.name, err)
	}
	return runningContainer{DockerContainer: c, host: loopback, port: int(mapped.Num())}
}

func (c runningContainer) exec(t *testing.T, command ...string) int {
	t.Helper()
	code, _, err := c.Exec(t.Context(), command)
	if err != nil {
		t.Fatalf("run %q in the container: %v", command, err)
	}
	return code
}
