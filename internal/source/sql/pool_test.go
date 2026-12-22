package sql

import (
	"context"
	"database/sql/driver"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type fakeConnector struct{ open atomic.Int32 }

func (c *fakeConnector) Connect(context.Context) (driver.Conn, error) {
	c.open.Add(1)
	return fakeConn{c}, nil
}
func (*fakeConnector) Driver() driver.Driver { return nil }

type fakeConn struct{ connector *fakeConnector }

var errUnused = errors.New("the test does not use this")

func (fakeConn) Prepare(string) (driver.Stmt, error) { return nil, errUnused }
func (fakeConn) Begin() (driver.Tx, error)           { return nil, errUnused }
func (c fakeConn) Close() error {
	c.connector.open.Add(-1)
	return nil
}

func TestIdleConnectionsCloseByThemselves(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		connector := new(fakeConnector)
		db := OpenPool(connector)
		defer db.Close()
		for range MaxConnections {
			conn, err := db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if open := connector.open.Load(); open != 1 {
			t.Fatalf("%d connections for one at a time", open)
		}
		time.Sleep(IdleTimeout + time.Minute)
		synctest.Wait()
		if open := connector.open.Load(); open != 0 {
			t.Errorf("%d connections are still open", open)
		}
	})
}
