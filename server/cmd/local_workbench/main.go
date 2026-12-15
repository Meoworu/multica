package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/localworkbench"
)

func run(ctx context.Context, args []string, input io.Reader, output io.Writer) error {
	if os.Getenv("MULTICA_LOCAL_MODE") != "1" {
		return errors.New("local mode is disabled")
	}
	if len(args) == 1 && args[0] == "auth" {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		connection, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
		if err != nil {
			return err
		}
		defer connection.Close(ctx)
		code, err := localworkbench.IssueCode(ctx, connection)
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(map[string]string{"email": localworkbench.OwnerEmail, "code": code})
	}
	if len(args) == 2 && args[0] == "relay" {
		var target string
		switch args[1] {
		case "api":
			target = "127.0.0.1:8080"
		case "web":
			target = "frontend:3000"
		default:
			return errors.New("unknown relay destination")
		}
		connection, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", target)
		if err != nil {
			return err
		}
		defer connection.Close()
		done := make(chan struct{})
		go func() {
			io.Copy(connection, input)
			if tcp, ok := connection.(*net.TCPConn); ok {
				tcp.CloseWrite()
			}
			close(done)
		}()
		_, err = io.Copy(output, connection)
		return err
	}
	return errors.New("unsupported local operation")
}

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdin, os.Stdout); err != nil {
		// Do not leak database URLs, query text or credentials to diagnostics.
		os.Stderr.WriteString("Local operation failed; check service readiness or retry sign-in after one minute.\n")
		os.Exit(1)
	}
}
