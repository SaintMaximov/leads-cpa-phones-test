package postgres_test

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/postgres"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/stretchr/testify/require"
)

func TestOpenReturnsWhenStartupPingIsCanceled(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()
	deadline := time.Now().Add(5 * time.Second)
	require.NoError(t, listener.SetDeadline(deadline))

	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		dsn := "postgres://test@" + listener.Addr().String() + "/test?sslmode=disable"
		pool, err := postgres.Open(ctx, dsn, 1, 3*time.Second)
		if pool != nil {
			pool.Close()
		}
		done <- err
	}()

	conn, err := listener.Accept()
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	require.NoError(t, conn.SetDeadline(deadline))
	backend := pgproto3.NewBackend(conn, conn)
	_, err = backend.ReceiveStartupMessage()
	require.NoError(t, err)
	backend.Send(&pgproto3.AuthenticationOk{})
	backend.Send(&pgproto3.BackendKeyData{ProcessID: 1, SecretKey: []byte{0, 0, 0, 1}})
	backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	require.NoError(t, backend.Flush())
	msg, err := backend.Receive()
	require.NoError(t, err)
	require.IsType(t, &pgproto3.Query{}, msg)

	// Do not answer the ping or accept the driver's separate cancel request.
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("Open waited for the unresponsive server during pool cleanup")
	}
}
