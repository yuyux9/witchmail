package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web
var webFS embed.FS

type Target struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Mode     string `json:"mode"` // ssh | local
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password"`
	KeyPath  string `json:"keyPath"`
	Dir      string `json:"dir"`
	UseSudo  bool   `json:"useSudo"`
}

type Store struct {
	mu      sync.Mutex
	Path    string
	Targets []Target `json:"targets"`
}

func loadStore(path string) *Store {
	s := &Store{Path: path}
	data, err := os.ReadFile(path)
	if err == nil {
		_ = json.Unmarshal(data, s)
	}
	if s.Targets == nil {
		s.Targets = []Target{}
	}
	return s
}

func (s *Store) save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, _ := json.MarshalIndent(s, "", "  ")
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(s.Path, data, 0o600)
}

func (s *Store) find(id string) (Target, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.Targets {
		if t.ID == id {
			return t, true
		}
	}
	return Target{}, false
}

func (s *Store) upsert(t Target) Target {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.ID == "" {
		t.ID = newID(8)
	}
	for i := range s.Targets {
		if s.Targets[i].ID == t.ID {
			// keep stored secrets when the edit form leaves them empty
			if t.Password == "" {
				t.Password = s.Targets[i].Password
			}
			s.Targets[i] = t
			return t
		}
	}
	s.Targets = append(s.Targets, t)
	return t
}

func (s *Store) delete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.Targets[:0]
	for _, t := range s.Targets {
		if t.ID != id {
			out = append(out, t)
		}
	}
	s.Targets = out
}

func randomToken(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return strconv.Itoa(int(time.Now().UnixNano()))
	}
	return hex.EncodeToString(buf)
}

func newID(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

type Job struct {
	ID     string   `json:"id"`
	mu     sync.Mutex
	Lines  []string `json:"lines"`
	Status string   `json:"status"` // running | done | failed
	Error  string   `json:"error"`
	Result any      `json:"result"`
}

func (j *Job) log(line string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Lines = append(j.Lines, line)
	if len(j.Lines) > 4000 {
		j.Lines = j.Lines[len(j.Lines)-2000:]
	}
}

func (j *Job) setResult(v any) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Result = v
}

func (j *Job) done(err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err != nil {
		j.Status = "failed"
		j.Error = err.Error()
	} else {
		j.Status = "done"
	}
}

type Jobs struct {
	mu sync.Mutex
	m  map[string]*Job
}

func newJobs() *Jobs { return &Jobs{m: map[string]*Job{}} }

func (js *Jobs) create() *Job {
	js.mu.Lock()
	defer js.mu.Unlock()
	j := &Job{ID: newID(6), Status: "running"}
	js.m[ j.ID ] = j
	return j
}

func (js *Jobs) get(id string) (*Job, bool) {
	js.mu.Lock()
	defer js.mu.Unlock()
	j, ok := js.m[id]
	return j, ok
}

type App struct {
	store     *Store
	jobs      *Jobs
	downloads string
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v any) error {
	return json.NewDecoder(r.Body).Decode(v)
}

func (a *App) handleTargets(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		a.store.mu.Lock()
		targets := append([]Target{}, a.store.Targets...)
		a.store.mu.Unlock()
		for i := range targets {
			targets[i].Password = ""
		}
		writeJSON(w, http.StatusOK, targets)
	case http.MethodPost:
		var t Target
		if err := readJSON(r, &t); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if t.Mode == "" {
			t.Mode = "ssh"
		}
		saved := a.store.upsert(t)
		_ = a.store.save()
		writeJSON(w, http.StatusOK, saved)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (a *App) handleTargetByID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/targets/")
	if id == "" {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodDelete:
		a.store.delete(id)
		_ = a.store.save()
		writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (a *App) handleTest(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/targets/test/")
	t, ok := a.store.find(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "target not found"})
		return
	}
	j := a.jobs.create()
	go func() {
		j.log("$ uname -a")
		runner, err := newRunner(t)
		if err != nil {
			j.log("connection failed: " + err.Error())
			j.done(err)
			return
		}
		defer runner.Close()
		err = runner.RunStream(context.Background(), "uname -a; echo '---'; command -v docker && docker --version; echo '---'; (docker compose version || docker-compose --version) 2>&1 || true; echo '---'; whoami; pwd", func(line string) { j.log(line) })
		j.done(err)
	}()
	writeJSON(w, http.StatusOK, map[string]string{"job": j.ID})
}

func (a *App) handleJob(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/jobs/")
	j, ok := a.jobs.get(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "job not found"})
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"id":     j.ID,
		"status": j.Status,
		"lines":  j.Lines,
		"error":  j.Error,
		"result": j.Result,
	})
}

func (a *App) handleDownload(w http.ResponseWriter, r *http.Request) {
	name := path.Base(strings.TrimPrefix(r.URL.Path, "/api/downloads/"))
	if name == "" || name == "." || strings.Contains(name, "..") {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, filepath.Join(a.downloads, name))
}

type deployRequest struct {
	TargetID string `json:"targetId"`
	Tool     string `json:"tool"`

	Variant  string `json:"variant"` // classic | spider

	Dir string `json:"dir"`

	Interface string `json:"interface"`
	LocalIP   string `json:"localIp"`
	WebPort   int    `json:"webPort"`
	Login     string `json:"login"`
	Password  string `json:"password"`

	UsePrebuilt bool `json:"usePrebuilt"`
	FarmPass    string `json:"farmPass"`
}

func (a *App) handleDeploy(w http.ResponseWriter, r *http.Request) {
	var req deployRequest
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	t, ok := a.store.find(req.TargetID)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "target not found"})
		return
	}

	j := a.jobs.create()
	go func() {
		runner, err := newRunner(t)
		if err != nil {
			j.log("connection failed: " + err.Error())
			j.done(err)
			return
		}
		defer runner.Close()

		var runErr error
		switch req.Tool {
		case "packmate":
			runErr = deployPackmate(context.Background(), runner, t, req, j)
		case "farm":
			runErr = deployFarm(context.Background(), runner, t, req, j)
		case "foxy":
			runErr = deployFoxy(context.Background(), runner, t, req, j)
		default:
			runErr = fmt.Errorf("unknown tool %q", req.Tool)
		}
		j.done(runErr)
	}()

	writeJSON(w, http.StatusOK, map[string]string{"job": j.ID})
}

func (a *App) handleScan(w http.ResponseWriter, r *http.Request) {
	var req deployRequest
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	t, ok := a.store.find(req.TargetID)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "target not found"})
		return
	}
	j := a.jobs.create()
	go func() {
		runner, err := newRunner(t)
		if err != nil {
			j.log("connection failed: " + err.Error())
			j.done(err)
			return
		}
		defer runner.Close()

		services, err := scanServices(context.Background(), runner, req.Dir, j)
		if err == nil {
			j.setResult(services)
		}
		j.done(err)
	}()

	writeJSON(w, http.StatusOK, map[string]string{"job": j.ID})
}

func (a *App) handleArchive(w http.ResponseWriter, r *http.Request) {
	var req deployRequest
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	t, ok := a.store.find(req.TargetID)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "target not found"})
		return
	}
	j := a.jobs.create()
	go func() {
		runner, err := newRunner(t)
		if err != nil {
			j.log("connection failed: " + err.Error())
			j.done(err)
			return
		}
		defer runner.Close()

		download, err := archiveServices(context.Background(), runner, req.Dir, a.downloads, j)
		if err == nil {
			j.setResult(map[string]string{"download": download, "url": "/api/downloads/" + download})
		}
		j.done(err)
	}()

	writeJSON(w, http.StatusOK, map[string]string{"job": j.ID})
}

func main() {
	listen := flag.String("listen", "127.0.0.1:7777", "listen address")
	dataDir := flag.String("data", "data", "state directory")
	flag.Parse()

	_ = os.MkdirAll(*dataDir, 0o755)
	downloads := filepath.Join(*dataDir, "downloads")
	_ = os.MkdirAll(downloads, 0o755)

	app := &App{
		store:     loadStore(filepath.Join(*dataDir, "targets.json")),
		jobs:      newJobs(),
		downloads: downloads,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/targets", app.handleTargets)
	mux.HandleFunc("/api/targets/", app.handleTargetByID)
	mux.HandleFunc("/api/targets/test/", app.handleTest)
	mux.HandleFunc("/api/jobs/", app.handleJob)
	mux.HandleFunc("/api/downloads/", app.handleDownload)
	mux.HandleFunc("/api/deploy", app.handleDeploy)
	mux.HandleFunc("/api/services/scan", app.handleScan)
	mux.HandleFunc("/api/services/archive", app.handleArchive)

	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		log.Fatal(err)
	}
	mux.Handle("/", http.FileServer(http.FS(sub)))

	fmt.Printf("witchmail listening on http://%s\n", *listen)
	if err := http.ListenAndServe(*listen, mux); err != nil {
		log.Fatal(err)
	}
}
