// Command findmissing: which of a set of pictures are missing from an
// album. It opens two Picker sessions in turn — first the album, then
// the pictures to compare — and shows the diff in a web page.
//
// The two sessions are the point: a Picker session returns a flat list
// of picked items with no record of where each came from, so one
// session cannot separate "the album" from "my pictures". The album
// pick is how the app learns exactly what is in an album at all — the
// Library API cannot list it, since user-added photos in an album are
// invisible to the app (verified Nov 2026), and the shared-album API
// is gone. In the Picker, albums are not shown directly: the user
// searches for the album title (or opens it under Collections) and
// selects its photos.
//
// The diff itself is by lowercase filename plus creation time (see
// Diff): Picker IDs are session-scoped, so the same photo gets a
// different ID in each session and cannot be matched on ID.
//
// The picked items' base URLs are what the page shows thumbnails with,
// so the sessions are deliberately not deleted after the fetch —
// deleting a session revokes access to its picked items.
package findmissing

import (
	_ "embed"
	"encoding/json"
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

	"github.com/jastribl/photosync/photos"
)

//go:embed static/index.html
var indexHTML []byte

//go:embed static/app.js
var appJS []byte

//go:embed static/style.css
var styleCSS []byte

// DefaultPort is the port the web UI listens on. suggestnames uses
// 8765, so this one uses 8766 — the two can run at once.
const DefaultPort = 8766

// pickState is one side of the diff: the Picker session for it, and
// the items fetched from it once the user has picked.
type pickState struct {
	sessionID string
	pickerURI string
	fetching  bool
	done      bool
	items     []*photos.MediaItem
}

// Server is the findmissing web UI: two Picker sessions and the diff
// between what they picked.
type Server struct {
	client *photos.Client
	mux    *http.ServeMux

	mu        sync.Mutex
	albumName string
	album     pickState
	pictures  pickState
}

// NewServer builds the web UI around an already-authenticated Photos
// client.
func NewServer(client *photos.Client) *Server {
	s := &Server{client: client, mux: http.NewServeMux()}
	s.routes()
	return s
}

// Handler returns the server's HTTP handler.
func (s *Server) Handler() http.Handler { return s.mux }

func (s *Server) routes() {
	s.mux.HandleFunc("GET /", s.handleIndex)
	s.mux.HandleFunc("GET /app.js", s.handleJS)
	s.mux.HandleFunc("GET /style.css", s.handleCSS)
	s.mux.HandleFunc("GET /api/state", s.handleState)
	s.mux.HandleFunc("POST /api/album/start", s.handleAlbumStart)
	s.mux.HandleFunc("GET /api/album/status", s.handleAlbumStatus)
	s.mux.HandleFunc("POST /api/pictures/start", s.handlePicturesStart)
	s.mux.HandleFunc("GET /api/pictures/status", s.handlePicturesStatus)
	s.mux.HandleFunc("POST /api/reset", s.handleReset)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(indexHTML)
}

func (s *Server) handleJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Write(appJS)
}

func (s *Server) handleCSS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Write(styleCSS)
}

// itemJSON is one photo in the diff, as the page shows it.
type itemJSON struct {
	Filename string `json:"filename"`
	Taken    string `json:"taken"`
	Thumb    string `json:"thumb"`
	IsVideo  bool   `json:"isVideo"`
}

type stateJSON struct {
	// Step is album (pick the album), pictures (pick the pictures to
	// compare), or done (both picked, diff shown). It is derived from
	// what has been picked, not stored, so it cannot go stale.
	Step           string     `json:"step"`
	AlbumName      string     `json:"albumName"`
	AlbumPicker    string     `json:"albumPicker"`
	AlbumDone      bool       `json:"albumDone"`
	AlbumCount     int        `json:"albumCount"`
	PicturesPicker string     `json:"picturesPicker"`
	PicturesDone   bool       `json:"picturesDone"`
	PicturesCount  int        `json:"picturesCount"`
	Missing        []itemJSON `json:"missing,omitempty"`
	Present        []itemJSON `json:"present,omitempty"`
}

// thumbURL is the thumbnail URL for a picked item: the base URL sized
// to 400px wide. Videos get no thumbnail — their base URL is a video,
// not an image — so the page shows a video tile instead. An item with
// no base URL gets none either.
func thumbURL(item *photos.MediaItem) string {
	if item.BaseURL == "" || strings.HasPrefix(item.MimeType, "video/") {
		return ""
	}
	return item.BaseURL + "=w400"
}

func toItemJSON(item *photos.MediaItem) itemJSON {
	return itemJSON{
		Filename: item.Filename,
		Taken:    item.MediaMetadata.CreationTime,
		Thumb:    thumbURL(item),
		IsVideo:  strings.HasPrefix(item.MimeType, "video/"),
	}
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := stateJSON{
		AlbumName:      s.albumName,
		AlbumPicker:    s.album.pickerURI,
		AlbumDone:      s.album.done,
		AlbumCount:     len(s.album.items),
		PicturesPicker: s.pictures.pickerURI,
		PicturesDone:   s.pictures.done,
		PicturesCount:  len(s.pictures.items),
	}
	st.Step = "album"
	if s.album.done {
		st.Step = "pictures"
	}
	if s.album.done && s.pictures.done {
		st.Step = "done"
		missing, present := Diff(s.album.items, s.pictures.items)
		for _, item := range missing {
			st.Missing = append(st.Missing, toItemJSON(item))
		}
		for _, item := range present {
			st.Present = append(st.Present, toItemJSON(item))
		}
	}
	writeJSON(w, st)
}

// startRequest is the body of the album start call: the album's name,
// typed by the user, which is only a label for the page — the session
// itself never says which album was picked.
type startRequest struct {
	Name string `json:"name"`
}

func (s *Server) handleAlbumStart(w http.ResponseWriter, r *http.Request) {
	var req startRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "could not read the album name", http.StatusBadRequest)
		return
	}
	session, err := s.client.NewPickerSession()
	if err != nil {
		http.Error(w, fmt.Sprintf("could not create a Picker session: %v", err), http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	// Re-picking the album invalidates the pictures too: the diff is
	// between this album and those pictures.
	s.albumName = req.Name
	s.album = pickState{sessionID: session.ID, pickerURI: session.PickerURI + "/autoclose"}
	s.pictures = pickState{}
	s.mu.Unlock()
	writeJSON(w, map[string]string{"pickerUri": session.PickerURI + "/autoclose"})
}

func (s *Server) handlePicturesStart(w http.ResponseWriter, r *http.Request) {
	session, err := s.client.NewPickerSession()
	if err != nil {
		http.Error(w, fmt.Sprintf("could not create a Picker session: %v", err), http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	s.pictures = pickState{sessionID: session.ID, pickerURI: session.PickerURI + "/autoclose"}
	s.mu.Unlock()
	writeJSON(w, map[string]string{"pickerUri": session.PickerURI + "/autoclose"})
}

// pollStep checks one pick's session: if the user has picked, it
// fetches the picked items once and records them. It is called from
// the status endpoints, which the page polls every few seconds. The
// fetch runs outside the lock (it takes a while for a big pick), and
// the fetching flag keeps two concurrent polls from fetching twice.
func (s *Server) pollStep(st *pickState) (done bool, count int, err error) {
	s.mu.Lock()
	if st.done {
		defer s.mu.Unlock()
		return true, len(st.items), nil
	}
	if st.fetching || st.sessionID == "" {
		defer s.mu.Unlock()
		return false, 0, nil
	}
	sessionID := st.sessionID
	s.mu.Unlock()

	info, err := s.client.GetSessionInfo(sessionID)
	if err != nil {
		return false, 0, err
	}
	if !info.MediaItemsSet {
		return false, 0, nil
	}

	s.mu.Lock()
	if st.done {
		defer s.mu.Unlock()
		return true, len(st.items), nil
	}
	st.fetching = true
	s.mu.Unlock()

	items, err := s.client.GetAllMediaItemsForSessionID(sessionID)

	s.mu.Lock()
	defer s.mu.Unlock()
	if st.sessionID != sessionID {
		// The user restarted this step while the fetch was running,
		// so the fetched items belong to the old session — drop them
		// and leave the new step's state untouched.
		return false, 0, nil
	}
	st.fetching = false
	if err != nil {
		return false, 0, err
	}
	st.items = items
	st.done = true
	return true, len(items), nil
}

func (s *Server) handleAlbumStatus(w http.ResponseWriter, r *http.Request) {
	done, count, err := s.pollStep(&s.album)
	if err != nil {
		http.Error(w, fmt.Sprintf("could not check the Picker session: %v", err), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"done": done, "count": count})
}

func (s *Server) handlePicturesStatus(w http.ResponseWriter, r *http.Request) {
	done, count, err := s.pollStep(&s.pictures)
	if err != nil {
		http.Error(w, fmt.Sprintf("could not check the Picker session: %v", err), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"done": done, "count": count})
}

func (s *Server) handleReset(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.albumName = ""
	s.album = pickState{}
	s.pictures = pickState{}
	s.mu.Unlock()
	writeJSON(w, map[string]bool{"ok": true})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("could not write JSON response: %v", err)
	}
}

// Serve starts the web UI and blocks until the user stops it with
// Ctrl-C. It listens on 127.0.0.1:port — 8766 by default, so the URL is
// the same every run and can be bookmarked (never 8080, which the
// Photos OAuth callback uses) — prints the URL, and opens it in the
// browser on macOS (best-effort; elsewhere it just prints the URL). If
// the port is already in use it says so plainly instead of silently
// picking another one: use --port to pick a different port.
func Serve(client *photos.Client, port int) error {
	s := NewServer(client)
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return fmt.Errorf("cannot listen on 127.0.0.1:%d (is another findmissing web UI already running? use --port to pick another): %w", port, err)
	}
	url := "http://" + listener.Addr().String()
	fmt.Printf("Findmissing web UI running at %s\n", url)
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
