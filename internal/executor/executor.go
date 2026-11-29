// Package executor defines how workers run commands on nodes. The SSH
// executor is the only one today; WinRM and agent executors (D-035) will
// implement the same interface.
package executor

import (
	"context"
	"io"

	"github.com/samkirsch10/command-control/internal/workerapi"
)

// Executor opens sessions to nodes.
type Executor interface {
	// Connect opens a connection to node. learned is called when a host key
	// is accepted on first use.
	Connect(ctx context.Context, node workerapi.Node, learned func(publicKey string)) (Conn, error)
}

// Conn is a connection to one node; Run may be called repeatedly.
type Conn interface {
	// Run runs a shell command. It returns the exit code; err is set if the
	// command couldn't be run or was interrupted. Cancelling ctx stops it.
	Run(ctx context.Context, cmd string, stdin io.Reader, stdout, stderr io.Writer) (exitCode int, err error)
	Close() error
}
