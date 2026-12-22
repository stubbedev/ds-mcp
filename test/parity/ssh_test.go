//go:build parity

package parity

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"maps"
	"net/http"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestSSH(t *testing.T) {
	t.Parallel()
	server := startStub(t, answering(contentJSON, `{"ok":true}`))
	bastion := startSSH(t)
	dir := t.TempDir()
	address := knownhosts.Normalize(bastion.Addr().String())
	writeFile(t, filepath.Join(dir, "known_hosts"), knownhosts.Line([]string{address}, bastion.hostKey)+"\n")
	writeFile(t, filepath.Join(dir, "wrong_hosts"), knownhosts.Line([]string{address}, otherKey(t))+"\n")
	writeFile(t, filepath.Join(dir, "no_hosts"), "")
	const passphrase = "open sesame"
	block, err := ssh.MarshalPrivateKeyWithPassphrase(bastion.clientKey, "", []byte(passphrase))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "id_client"), string(pem.EncodeToMemory(block)))

	through := func(extra object) object {
		tunnel := object{"host": loopback, "port": bastion.port(), "user": sshUser}
		maps.Copy(tunnel, extra)
		return object{"engine": engineQdrant, "dsn": server.URL, "ssh": tunnel}
	}
	password := object{"password": sshPassword}
	config := writeJSON(t, filepath.Join(dir, configFile), sources(object{
		"password":       through(with(password, "known_hosts_file", "known_hosts")),
		"identity":       through(object{"identity_file": "id_client", "passphrase": passphrase, "known_hosts_file": "known_hosts"}),
		"insecure":       through(with(password, "insecure_ignore_host_key", true)),
		"changed_key":    through(with(password, "known_hosts_file", "wrong_hosts")),
		"unknown_host":   through(with(password, "known_hosts_file", "no_hosts")),
		"wrong_password": through(object{"password": "nope", "known_hosts_file": "known_hosts"}),
	}))
	s := startStdio(t, serve(flagConfig, config), nil)
	root := rest(http.MethodGet, "/", nil)
	works := func(name, source string) check {
		return s.expects(name, toolQuery, onSource(source, root), `{"ok":true}`)
	}
	runChecks(
		t,
		works("password login and a known host", "password"),
		works("encrypted identity file", "identity"),
		works("host key check turned off", "insecure"),
		s.refuses("a changed host key", toolQuery, onSource("changed_key", root)),
		s.refuses("an unknown host", toolQuery, onSource("unknown_host", root)),
		s.refuses("a wrong password", toolQuery, onSource("wrong_password", root)),
		check{name: "list_sources marks tunnelled sources remote", run: func() error {
			text, err := s.succeed(toolListSources, object{})
			if err != nil {
				return err
			}
			return everySource(text, "remote", true)
		}},
		check{name: "a dropped tunnel is replaced", issue: issueReconnect, run: func() error {
			if err := s.expect(toolQuery, onSource("password", root), `{"ok":true}`); err != nil {
				return setupFailure(err)
			}
			bastion.cut()
			return s.expect(toolQuery, onSource("password", root), `{"ok":true}`)
		}},
		works("the source keeps working after a drop", "password").forIssue(issueReconnect),
	)
}

func otherKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func everySource(listing, field string, want any) error {
	decoded, err := decode(listing)
	if err != nil {
		return err
	}
	for _, source := range decoded.(object)["sources"].([]any) {
		if got := source.(object)[field]; got != want {
			return mismatchf("%s is %v, want %v: %s", field, got, want, listing)
		}
	}
	return nil
}
