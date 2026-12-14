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

	"github.com/jastribl/photosync/albumcache"
	"github.com/jastribl/photosync/createalbumui"
	"github.com/jastribl/photosync/findmissing"
	"github.com/jastribl/photosync/photos"
	"github.com/jastribl/photosync/savedselections"
	"github.com/jastribl/photosync/suggest"
)

// ServePhotosync starts the end-to-end app (cmd/photosync): folder
// choice, then sort -> name -> album diff -> label for one
// root dir, on
// 127.0.0.1:port — 8768 by default, next to the backup tools
// (8765 suggestnames, 8766 findmissing, 8767 labelui) so it can run
// alongside them. cfg.RootDir may be empty: the app then starts on
// the folder-choice screen. The last-used folder is remembered in
// cache/preferences.json and offered there. The side tools are hosted in the same
// server — the album diff tool (findmissing) under /findmissing/
// as step 3 (never gated; its state survives step switches) and
// Manage Albums under /createalbum/ as a side tool —
// sharing the Photos client; neither needs a folder.
// Manage Albums shares the labelling step's album cache
// store, so albums it creates (auto-hidden) are labelling's list
// too.
func ServePhotosync(cfg suggest.Config, photosClient *photos.Client, port int) error {
	s, err := NewServer(cfg)
	if err != nil {
		return err
	}
	s.photos = photosClient
	s.endToEnd = true
	diff := findmissing.NewServer(photosClient)
	diff.SetPreferencesPath(s.prefsPath)
	// The diff page carries the same left rail as the app pages
	// (folder block, steps linking back, theme toggle), rendered
	// per request so the folder shown is the current one.
	diff.SetRailRenderer(func() string { return s.stepNav("diff") })
	diff.SetQuotasURL("/quotas")
	diff.SetStockProvider(s.stockView)
	s.label = newLabelState(savedselections.NewStore(savedselections.DefaultPath), albumcache.NewStore(photosClient, albumcache.DefaultPath), photos.DefaultUsagePath)
	// One saved-selections store for label, sort, and the mounted
	// diff tool, so a save on any page is visible on the others.
	diff.SetSavedStore(s.label.savedStore)
	s.mountTool("/findmissing", diff.Handler())
	create := createalbumui.NewServer(photosClient, s.label.store)
	create.SetPreferencesPath(s.prefsPath)
	create.SetRailRenderer(func() string { return s.stepNav("createalbum") })
	create.SetQuotasURL("/quotas")
	s.mountTool("/createalbum", create.Handler())
	s.sort = newSortState()
	if root := s.currentRoot(); root != "" {
		s.rememberFolder(root)
	}
	return serve(s, port, "Photosync")
}

func serve(s *Server, port int, name string) error {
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
