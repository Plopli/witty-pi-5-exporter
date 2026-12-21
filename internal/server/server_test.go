package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Plopli/witty-pi-5-exporter/internal/collector"
	"github.com/Plopli/witty-pi-5-exporter/internal/promtext"
	"github.com/Plopli/witty-pi-5-exporter/internal/wp5rpc"
)

type errOpener struct{ err error }

func (o errOpener) Open(context.Context) (collector.Session, error) {
	return nil, o.err
}

func TestServerRoutesAndMethods(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	coll := collector.NewWithOpener(errOpener{
		err: &wp5rpc.ClientError{Kind: wp5rpc.ErrConnect, Err: errors.New("socket missing")},
	}, collector.Options{Logger: logger})

	srv := New(":0", coll, "0.1.0", logger)

	t.Run("metrics always returns 200 even when wp5d is down", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		rec := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != promtext.ContentType {
			t.Fatalf("Content-Type = %q, want %q", ct, promtext.ContentType)
		}
		if !strings.Contains(rec.Body.String(), "wp5_up 0\n") {
			t.Fatalf("expected wp5_up 0 in body:\n%s", rec.Body.String())
		}
	})

	t.Run("metrics rejects POST with 405", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/metrics", nil)
		rec := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", rec.Code)
		}
	})

	t.Run("healthz returns ok", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		rec := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
			t.Fatalf("got code=%d body=%q, want 200 ok\\n", rec.Code, rec.Body.String())
		}
	})

	t.Run("landing page links to metrics and healthz", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `href="/metrics"`) || !strings.Contains(body, `href="/healthz"`) || !strings.Contains(body, "0.1.0") {
			t.Fatalf("unexpected landing page:\n%s", body)
		}
	})

	t.Run("unknown path returns 404", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/nope", nil)
		rec := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}
