package dial

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"slices"
	"strings"

	"github.com/skeema/knownhosts"
	"golang.org/x/crypto/ssh"
	xknownhosts "golang.org/x/crypto/ssh/knownhosts"
)

const certificateSuffix = "-cert-v01@openssh.com"

type knownHosts struct {
	path string
	db   *knownhosts.HostKeyDB
}

func readKnownHosts(path string) (knownHosts, error) {
	db, err := knownhosts.NewDB(path)
	if errors.Is(err, fs.ErrNotExist) {
		db, err = knownhosts.NewDB()
	}
	if err != nil {
		return knownHosts{}, fmt.Errorf("read known hosts from %s: %w", path, err)
	}
	return knownHosts{path: path, db: db}, nil
}

// algorithms prefers the recorded key types and still accepts the others, so
// that a server with a new type of key fails as changed and not as incompatible.
func (k knownHosts) algorithms(address string) []string {
	algorithms := k.db.HostKeyAlgorithms(address)
	for _, algorithm := range ssh.SupportedAlgorithms().HostKeys {
		if !strings.HasSuffix(algorithm, certificateSuffix) && !slices.Contains(algorithms, algorithm) {
			algorithms = append(algorithms, algorithm)
		}
	}
	return algorithms
}

func (k knownHosts) check(address string, remote net.Addr, key ssh.PublicKey) error {
	err := k.db.HostKeyCallback()(address, remote, key)
	if err == nil {
		return nil
	}
	presented := describeKey(key)
	if mismatch, ok := errors.AsType[*xknownhosts.KeyError](err); ok {
		if len(mismatch.Want) == 0 {
			return fmt.Errorf("host key of %s is unknown: it presented %s, which is not in %s; verify the fingerprint, then add the key with ssh-keyscan: %w",
				address, presented, k.path, err)
		}
		expected := make([]string, len(mismatch.Want))
		for i, known := range mismatch.Want {
			expected[i] = fmt.Sprintf("%s (line %d)", describeKey(known.Key), known.Line)
		}
		return fmt.Errorf("host key of %s has CHANGED: it presented %s, but %s has %s; the connection may be intercepted, so replace the entry only after verifying the new fingerprint: %w",
			address, presented, k.path, strings.Join(expected, ", "), err)
	}
	return fmt.Errorf("host key of %s is refused: it presented %s, checked against %s: %w", address, presented, k.path, err)
}

func describeKey(key ssh.PublicKey) string {
	return key.Type() + " " + ssh.FingerprintSHA256(key)
}
