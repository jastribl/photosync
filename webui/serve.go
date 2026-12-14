package webui

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jastribl/photosync/albumcache"
	"github.com/jastribl/photosync/albumdiff"
	"github.com/jastribl/photosync/managealbums"
	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/savedselections"
	"github.com/jastribl/photosync/suggest"
)

// ServePhotosync starts the app (cmd/photosync): folder choice,
// then sort -> name -> album diff -> label for one root dir, on
// 127.0.0.1:port — 8768 by default. cfg.RootDir may be empty: the
// app then starts on
// the folder-choice screen. The last-used folder is remembered in
// cache/preferences.json and offered there. The side tools are hosted in the same
// server — the album diff tool (albumdiff) under /albumdiff/
// as step 3 (never gated; its state survives step switches) and
// Manage Albums under /managealbums/ as a side tool —
// sharing the Photos client; neither needs a folder.
// Manage Albums shares the labelling step's album cache
// store, so albums it creates (auto-hidden) are labelling's list
// too.
//
// The server opens the page in the browser on startup (macOS)
// unless noOpen is set. The menu bar launcher passes --no-open
// and opens the page itself once the health check passes —
// without that, both opened it and Start produced two tabs
// (Dec 14, 2026). Terminal launches keep the auto-open.
func ServePhotosync(cfg suggest.Config, photosClient *photos.Client, port int, noOpen bool) error {
	s, err := NewServer(cfg)
	if err != nil {
		return err
	}
	s.photos = photosClient
	s.label = newLabelState(savedselections.NewStore(savedselections.DefaultPath), albumcache.NewStore(photosClient, albumcache.DefaultPath), photos.DefaultUsagePath)
	s.mountTools(albumdiff.NewServer(photosClient), managealbums.NewServer(photosClient, s.label.store))
	s.sort = newSortState()
	if root := s.currentRoot(); root != "" {
		s.rememberFolder(root)
	}
	return serve(s, port, "Photosync", noOpen)
}

// shouldOpenBrowser reports whether serve opens the page itself:
// macOS only (the `open` command), and never when the launcher
// asked it not to (--no-open) because it opens the page itself.
func shouldOpenBrowser(goos string, noOpen bool) bool {
	return goos == "darwin" && !noOpen
}

func serve(s *Server, port int, name string, noOpen bool) error {
	// Thumbnails live in a per-run temp dir; delete it on every exit,
	// including an interrupted run.
	defer s.Cleanup()
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return fmt.Errorf("cannot listen on 127.0.0.1:%d (is another web UI already running? use --port to pick another): %w", port, err)
	}
	url := "http://" + listener.Addr().String()
	fmt.Printf("%s running at %s\n", name, url)
	if name == "Labelui web UI" {
		fmt.Printf("Label albums at %s/label\n", url)
	}
	if name == "Photosync" {
		if root := s.currentRoot(); root != "" {
			fmt.Printf("Folder: %s\n", root)
		} else {
			fmt.Println("No folder given — choose one on the page.")
		}
	}
	if !s.hasFFmpeg {
		log.Println("ffmpeg not found: video previews are disabled; install it with: brew install ffmpeg")
	}
	fmt.Println("Open that page in your browser; press Ctrl-C here or use Quit in the page when done.")
	if shouldOpenBrowser(runtime.GOOS, noOpen) {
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
	// The rail Quit button (POST /api/shutdown) takes the same
	// graceful path as Ctrl-C/SIGTERM, so closing from the page
	// cleans up identically however the app was launched.
	quit := make(chan struct{})
	var quitOnce sync.Once
	s.shutdown = func() { quitOnce.Do(func() { close(quit) }) }
	select {
	case <-stop:
	case <-quit:
	}
	fmt.Println("\nStopping the web UI.")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		return server.Close()
	}
	return nil
}

// mountTools hosts the album diff step and Manage Albums inside
// the app, sharing the Photos client, preferences file, rail, and
// (for the diff) the one saved-selections store, so a save on any
// page is visible on the others. The pre-rename paths
// (/findmissing/, /createalbum/) redirect to the new ones so old
// bookmarks keep working.
func (s *Server) mountTools(diff *albumdiff.Server, create *managealbums.Server) {
	diff.SetPreferencesPath(s.prefsPath)
	// The diff page carries the same left rail as the app pages
	// (folder block, steps linking back, theme toggle), rendered
	// per request so the folder shown is the current one.
	diff.SetRailRenderer(func() string { return s.stepNav("diff") })
	diff.SetStockProvider(s.stockView)
	diff.SetSavedStore(s.label.savedStore)
	s.mountTool("/albumdiff", diff.Handler())
	create.SetPreferencesPath(s.prefsPath)
	create.SetRailRenderer(func() string { return s.stepNav("managealbums") })
	s.mountTool("/managealbums", create.Handler())
	for legacy, current := range map[string]string{"/findmissing": "/albumdiff", "/createalbum": "/managealbums"} {
		s.mux.HandleFunc("GET "+legacy+"/", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, current+strings.TrimPrefix(r.URL.Path, legacy), http.StatusFound)
		})
		s.mux.HandleFunc("GET "+legacy, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, current+"/", http.StatusFound)
		})
	}
}
