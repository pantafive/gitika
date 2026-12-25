// Package loopback receives the answer of a browser sign-in on this computer, as RFC 8252 has desktop apps do.
package loopback

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"
)

const (
	headerTimeout = 10 * time.Second
	// closeTimeout is how long the page still being sent holds the listener open.
	closeTimeout = 5 * time.Second
)

// Handle takes the parameters of the answer the listener at address got and returns the page the browser ends on.
type Handle func(ctx context.Context, address string, answer url.Values) []byte

// Listen returns the address of a listener that hands over one answer, the first that carries state. It closes once it
// has the answer or ctx ends.
func Listen(ctx context.Context, state string, handle Handle) (string, error) {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("listening for the browser: %w", err)
	}
	address := "http://" + listener.Addr().String()
	ctx, done := context.WithCancel(ctx)
	server := &http.Server{
		Handler:           &receiver{ctx: ctx, address: address, state: state, handle: handle, done: done},
		ReadHeaderTimeout: headerTimeout,
	}
	go func() {
		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			done()
		}
	}()
	go func() {
		<-ctx.Done()
		closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
		defer cancel()
		if server.Shutdown(closing) != nil {
			_ = server.Close()
		}
	}()
	return address, nil
}

type receiver struct {
	ctx        context.Context //nolint:containedctx // the sign-in outlives the request that answers it
	address    string
	state      string
	handle     Handle
	done       context.CancelFunc
	isAnswered atomic.Bool
}

func (r *receiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	answer := req.URL.Query()
	isAnswer := req.Method == http.MethodGet && req.URL.Path == "/" &&
		subtle.ConstantTimeCompare([]byte(answer.Get("state")), []byte(r.state)) == 1
	if !isAnswer || !r.isAnswered.CompareAndSwap(false, true) {
		http.NotFound(w, req)
		return
	}
	defer r.done()
	page := r.handle(r.ctx, r.address, answer)
	header := w.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Cache-Control", "no-store")
	header.Set("Connection", "close")
	_, _ = w.Write(page)
}
