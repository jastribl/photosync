package webui

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/jastribl/photosync/suggest"
)

// Serve starts the web UI for cfg and blocks until the user stops it
// with Ctrl-C. It listens on 127.0.0.1:port — 8765 by default, so the
// URL is the same every run and can be bookmarked (never 8080, which
// the Photos OAuth callback uses) — prints the URL, and opens it in
// the browser on macOS (best-effort; elsewhere it just prints the
// URL). If the port is already in use (another copy running, most
// likely), it says so plainly instead of silently picking another
// one: use --port to pick a different port.
func Serve(cfg suggest.Config, port int) error {
	s, err := NewServer(cfg)
	if err != nil {
		return err
	}
	// Thumbnails live in a per-run temp dir; delete it on every exit,
	// including an interrupted run, so nothing lingers afterwards.
	defer s.Cleanup()
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return fmt.Errorf("cannot listen on 127.0.0.1:%d (is another suggestnames web UI already running? use --port to pick another): %w", port, err)
	}
	url := "http://" + listener.Addr().String()
	fmt.Printf("Suggestnames web UI running at %s\n", url)
	if !s.hasFFmpeg {
		// One line, once: videos still list in their clusters, but
		// there is no poster or player without ffmpeg.
		log.Println("ffmpeg not found: video previews are disabled; install it with: brew install ffmpeg")
	}
	fmt.Println("Open that page in your browser, and press Ctrl-C here when done.")
	if runtime.GOOS == "darwin" {
		// Best-effort: the server works fine if the browser open
		// fails and the user pastes the URL by hand.
		_ = exec.Command("open", url).Start()
	}

	server := &http.Server{Handler: s.Handler()}
	go func() {
		_ = server.Serve(listener)
	}()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	fmt.Println("\nStopping the web UI.")
	return server.Close()
}
