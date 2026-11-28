//go:build integration

package integration_test

import (
	"context"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"sweetshop/internal/application"
	postgres "sweetshop/internal/repository/postgres"
)

// Drop the actual server's COMMIT response after it reaches the socket. The
// transaction is durable but pgx observes EOF, exercising receipt reconciliation
// without production failure hooks or a pretend successful transaction.
type catalogAckConn struct {
	net.Conn
	armed, drop atomic.Bool
	losses      *atomic.Int32
}

func (c *catalogAckConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 && c.drop.CompareAndSwap(true, false) {
		c.losses.Add(1)
		_ = c.Conn.Close()
		return 0, io.ErrUnexpectedEOF
	}
	return n, err
}

type catalogAckTracer struct{ table string }

func (t catalogAckTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	c, ok := conn.PgConn().Conn().(*catalogAckConn)
	if !ok {
		return ctx
	}
	if strings.Contains(data.SQL, "INSERT INTO "+t.table+"(") {
		c.armed.Store(true)
	}
	if strings.EqualFold(strings.TrimSpace(data.SQL), "commit") && c.armed.CompareAndSwap(true, false) {
		c.drop.Store(true)
	}
	return ctx
}
func (catalogAckTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestCatalogImportLostCommitAcknowledgement(t *testing.T) {
	for _, table := range []string{"product_import_sources", "manufacturer_import_sources"} {
		t.Run(table, func(t *testing.T) {
			d := catalogDatabase(t)
			ds := catalogFixture()
			ds.Candidates = ds.Candidates[:1]
			var losses atomic.Int32
			config := d.pool.Config()
			config.ConnConfig.Tracer = catalogAckTracer{table: table}
			config.ConnConfig.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
				conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
				if err != nil {
					return nil, err
				}
				return &catalogAckConn{Conn: conn, losses: &losses}, nil
			}
			pool, err := pgxpool.NewWithConfig(d.ctx, config)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			a := application.NewCatalogImporter(postgres.New(pool))
			p, err := a.Plan(d.ctx, ds)
			if err != nil {
				t.Fatal(err)
			}
			if err := a.Apply(d.ctx, ds, p.Hash, p.Target, catalogActor()); err != nil {
				t.Fatal("durable commit was not reconciled", err)
			}
			if losses.Load() != 1 || d.number(t, `SELECT count(*) FROM product_import_sources`) != 1 || d.number(t, `SELECT count(*) FROM manufacturer_import_sources`) != 1 || d.number(t, `SELECT count(*) FROM staff_audit_events WHERE action='product.import'`) != 1 {
				t.Fatal("lost acknowledgement duplicated or lost writes", losses.Load())
			}
			before := d.catalogDigest(t)
			d.applyCatalog(t, ds)
			if before != d.catalogDigest(t) {
				t.Fatal("lost-ack rerun mutated committed operation")
			}
		})
	}
}
