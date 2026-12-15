package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/config"
)

// An open stream uses up the listener's shutdown budget. The background jobs
// still get their own, and the stream does not make the shutdown an error.
func TestServeUntilDoneWaitsForJobsAfterAStreamHeldTheListener(t *testing.T) {
	old := shutdownTimeout
	shutdownTimeout = 300 * time.Millisecond
	t.Cleanup(func() { shutdownTimeout = old })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	entered := make(chan struct{})
	server := &http.Server{Addr: addr, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		close(entered)
		<-r.Context().Done() // a live stream: ends when the server closes it
	})}

	jobs := &backgroundJobs{logger: slog.Default()}
	jobDone := make(chan struct{})
	jobs.wg.Add(1)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-ctx.Done()
		time.Sleep(shutdownTimeout + 200*time.Millisecond) // finishes after the listener's budget
		close(jobDone)
		jobs.wg.Done()
	}()

	result := make(chan error, 1)
	go func() { result <- serveUntilDone(ctx, cancel, server, config.Config{}, jobs) }()

	var resp *http.Response
	for i := 0; i < 100; i++ {
		if resp, err = http.Get("http://" + addr); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	<-entered
	cancel()

	if err := <-result; err != nil {
		t.Fatalf("serveUntilDone: %v", err)
	}
	select {
	case <-jobDone:
	default:
		t.Fatal("serveUntilDone returned before the background job finished")
	}
}
