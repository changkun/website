// Copyright 2020 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

// Main serves changkun.de: the embedded static site, the folders of WWW_DIR,
// and, when configured, the library under /library/ and the owner's news under
// /news/. It also serves the sites WWW_SITES lists, such as golang.design, each
// from a folder of its own.
//
// With a command as its first argument it runs the command instead:
//
//	website figures -idea <idea.md> -out <folder>
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"changkun.de/x/website/internal/blog"
	"changkun.de/x/website/internal/ideas"
	"changkun.de/x/website/internal/library"
	"changkun.de/x/website/internal/news"
	"changkun.de/x/website/internal/offline"
	"changkun.de/x/website/internal/owner"
	"changkun.de/x/website/internal/speech"
)

func main() {
	l := log.New(os.Stdout, "", log.LstdFlags|log.Lshortfile)

	ctx, stop := notifyShutdown(context.Background())
	defer stop()

	// Subcommands run a pipeline once and return, from the same binary
	// that serves the site: speak makes the blog's audio, figures tries
	// the ideas pipeline's figures step on one idea.
	if len(os.Args) > 1 {
		var err error
		switch cmd := os.Args[1]; cmd {
		case "speak":
			err = speak(ctx, os.Args[2:], os.Stdout, l)
		case "figures":
			err = figures(ctx, os.Args[2:], l)
		default:
			err = fmt.Errorf("unknown command %q", cmd)
		}
		if err != nil {
			l.Fatalf("%s: %v", os.Args[1], err)
		}
		return
	}

	if err := run(ctx, os.Getenv("WEBSITE_ADDR"), l); err != nil {
		l.Fatalf("changkun.de stopped: %v", err)
	}
	l.Println("goodbye!")
}

// run serves on addr until ctx is done. An empty addr means 0.0.0.0:80.
func run(ctx context.Context, addr string, l *log.Logger) error {
	if addr == "" {
		addr = "0.0.0.0:80"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return serve(ctx, ln, l)
}

// notifyShutdown returns a context cancelled by SIGINT or SIGTERM. The handler
// is removed after the first signal, so a second one kills the process.
func notifyShutdown(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		stop()
	}()
	return ctx, stop
}

// serve serves on ln until ctx is done, then drains in-flight requests.
func serve(ctx context.Context, ln net.Listener, l *log.Logger) error {
	// One login, at /login, serves the library and the blog's editor.
	own := owner.New(filepath.Join(cmp.Or(os.Getenv("LIBRARY_DIR"), "/data"), "state", "session.key"), l)
	lib, err := library.New(l, own)
	if err != nil {
		ln.Close()
		return err
	}
	lib.Run(ctx)
	nws, err := news.New(l, own)
	if err != nil {
		ln.Close()
		return err
	}
	nws.Run(ctx)
	svc := ideas.New(l)
	ed := &blog.Editor{Owner: own.Is, Login: "/login"}
	if svc != nil {
		ed.Publisher = svc
	}
	site, err := withWWW(l, FileServer(fsys), ed)
	if err != nil {
		ln.Close()
		return err
	}
	// The sites are answered before the routes, which are changkun.de's.
	r := http.NewServeMux()
	h, err := withSites(l, r)
	if err != nil {
		ln.Close()
		return err
	}

	r.Handle("/", site)
	r.Handle(library.Prefix, library.Handler(lib))
	r.Handle(news.Prefix, news.Handler(nws))
	// What a reader saves to read a book without a connection.
	r.Handle(offline.Prefix, offline.Handler(os.Getenv("WWW_DIR"), fsys, l))
	// The audio of the blog's pages, made apart from the checkout.
	audio := cmp.Or(os.Getenv("AUDIO_DIR"), "/data/audio")
	r.Handle(speech.Prefix, speech.Handler(audio))
	startSpeech(ctx, l, audio)
	r.Handle("/login", own.Handler())
	r.Handle("/logout", own.Handler())
	s := &http.Server{
		Handler:           logging(l)(edgeCache(h)),
		ErrorLog:          l,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      2 * time.Minute, // publishing a post waits on GitHub
		IdleTimeout:       time.Minute,
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		l.Println("changkun.de is shutting down...")

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		s.SetKeepAlivesEnabled(false)
		if err := s.Shutdown(ctx); err != nil {
			l.Printf("cannot gracefully shutdown changkun.de: %v", err)
		}
	}()

	l.Printf("changkun.de is serving on %s...", ln.Addr())
	err = s.Serve(ln)
	<-done
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// logging logs the client IP, method, and path of every request.
func logging(logger *log.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				logger.Println(readIP(r), r.Method, r.URL.Path)
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// readIP returns the client IP from X-Forwarded-For, X-Real-Ip, or the remote
// address, in that order, or "unknown".
func readIP(r *http.Request) string {
	forwarded, _, _ := strings.Cut(r.Header.Get("X-Forwarded-For"), ",")
	if clientIP := strings.TrimSpace(forwarded); clientIP != "" {
		return clientIP
	}
	if clientIP := strings.TrimSpace(r.Header.Get("X-Real-Ip")); clientIP != "" {
		return clientIP
	}
	ip, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		return "unknown"
	}
	return ip
}
