package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/scm2342/nixda/internal/api"
)

// MetricsHandler is the HTTP handler of the Prometheus endpoint (09 §2.5; a TCP listener, not the Unix socket).
func (d *Daemon) MetricsHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write(d.Metrics())
	})
	return mux
}

// Handler returns the HTTP handler of the API (plans/08 §3).
func (d *Daemon) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/acquire", func(w http.ResponseWriter, r *http.Request) {
		var req api.AcquireRequest
		if !decode(w, r, &req) {
			return
		}
		if req.DrvPath == "" || req.System == "" {
			http.Error(w, "drvPath and system are necessary", http.StatusBadRequest)
			return
		}
		reply(w, d.Acquire(req))
	})
	mux.HandleFunc("POST /v1/leases/{id}/renew", func(w http.ResponseWriter, r *http.Request) {
		// A hook of an older version sends no body.
		var req api.RenewRequest
		if r.ContentLength != 0 && !decode(w, r, &req) {
			return
		}
		switch err := d.Renew(r.PathValue("id"), req); {
		case errors.Is(err, ErrWorkerLost):
			http.Error(w, err.Error(), http.StatusGone)
			return
		case err != nil:
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		reply(w, struct{}{})
	})
	mux.HandleFunc("POST /v1/leases/{id}/release", func(w http.ResponseWriter, r *http.Request) {
		var req api.ReleaseRequest
		if !decode(w, r, &req) {
			return
		}
		if req.Outcome != api.Success && req.Outcome != api.Failure {
			http.Error(w, "outcome must be success or failure", http.StatusBadRequest)
			return
		}
		reply(w, d.Release(r.Context(), r.PathValue("id"), req.Outcome))
	})
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, d.Status())
	})
	mux.HandleFunc("GET /v1/metrics", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, api.Text{Text: string(d.Metrics())})
	})
	mux.HandleFunc("GET /v1/workers/{id}/journal", func(w http.ResponseWriter, r *http.Request) {
		lines, _ := strconv.Atoi(r.URL.Query().Get("lines"))
		j, err := d.WorkerJournal(r.Context(), r.PathValue("id"), lines)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		reply(w, api.Text{Text: j})
	})
	mux.HandleFunc("POST /v1/workers/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req api.WorkerAction
		if !decode(w, r, &req) {
			return
		}
		if err := d.WorkerAction(r.PathValue("id"), req.Action); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		reply(w, struct{}{})
	})
	return mux
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// Serve listens on the Unix socket of the configuration (mode 0660) until ctx ends.
func (d *Daemon) Serve(ctx context.Context) error {
	path := d.cfg.Socket
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o660); err != nil {
		ln.Close()
		return err
	}
	srv := &http.Server{Handler: d.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	d.log.Info("listening", "socket", path)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve %s: %w", path, err)
	}
	return nil
}

// trimErr shortens the output of a command for a log line.
func trimErr(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}
