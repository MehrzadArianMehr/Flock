package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

const protocol = 2
const flockVersion = "0.2.1"
const defaultFrameTimeout = 2 * time.Hour
const longestFrameTimeout = 24 * time.Hour
const maxChunk = 1000
const workPrefix = "flock-worker-"

// A message is one line of JSON between the computer that hands out frames
// and one that renders them. A payload of Size bytes may follow it.
type message struct {
	Protocol int    `json:"protocol,omitempty"`
	Version  string `json:"version,omitempty"`
	Error    string `json:"error,omitempty"`

	// The job.
	Renderer string            `json:"renderer,omitempty"`
	Options  map[string]string `json:"options,omitempty"`
	Format   string            `json:"format,omitempty"`
	Project  string            `json:"project,omitempty"`
	JobFirst int               `json:"job_first,omitempty"`
	JobLast  int               `json:"job_last,omitempty"`

	// Frames to render.
	First   int   `json:"first,omitempty"`
	Last    int   `json:"last,omitempty"`
	Timeout int64 `json:"timeout_seconds,omitempty"`

	// A file, or the end of the files.
	Name   string `json:"name,omitempty"`
	Frame  int    `json:"frame,omitempty"`
	Size   int64  `json:"size,omitempty"`
	Digest string `json:"sha256,omitempty"`
	Done   bool   `json:"done,omitempty"`
	// Seconds from the first saved frame to the last.
	Span float64 `json:"span,omitempty"`
}

func write(w io.Writer, m message) error { return json.NewEncoder(w).Encode(m) }

func read(r *bufio.Reader) (message, error) {
	var m message
	line, err := r.ReadSlice('\n')
	if err != nil {
		if len(line) > 0 && errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return m, err
	}
	return m, json.Unmarshal(line, &m)
}

// The useful end of a renderer's log, without collecting megabytes.
type tail struct{ data []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.data = append(t.data, p...)
	if len(t.data) > 4096 {
		t.data = append(t.data[:0], t.data[len(t.data)-4096:]...)
	}
	return len(p), nil
}

func (t *tail) String() string { return string(t.data) }

type job struct {
	renderer renderer
	program  string
	project  string
	message
}

func (j job) scene(frame int) string {
	if j.renderer.Kind == kindStill && j.JobFirst != j.JobLast {
		return sceneFor(j.project, frame)
	}
	if j.renderer.Kind == kindStill {
		if own := sceneFor(j.project, frame); exists(own) {
			return own
		}
	}
	return j.project
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// workspace is the Maya project a scene belongs to: the nearest folder above
// it that holds workspace.mel.
func workspace(scene string) string {
	for folder := filepath.Dir(scene); ; folder = filepath.Dir(folder) {
		if exists(filepath.Join(folder, "workspace.mel")) {
			return folder
		}
		if folder == filepath.Dir(folder) {
			return ""
		}
	}
}

// render runs the renderer once, for frames first to last, with an empty
// folder for its pictures.
func (j job) render(ctx context.Context, work string, first, last int) error {
	out := filepath.Join(work, "out")
	if err := os.RemoveAll(out); err != nil {
		return err
	}
	if err := os.Mkdir(out, 0o700); err != nil {
		return err
	}
	scene := j.scene(first)
	values := map[string]string{
		"project": scene, "out": out, "stem": filepath.Join(out, "frame_"),
		"first": strconv.Itoa(first), "last": strconv.Itoa(last), "count": strconv.Itoa(last - first + 1),
		"jobfirst": strconv.Itoa(j.JobFirst), "joblast": strconv.Itoa(j.JobLast),
		"ext": j.Format, "format": j.Format, "workspace": "", "script": "",
	}
	if code := j.renderer.Codes[j.Format]; code != "" {
		values["format"] = code
	}
	if j.renderer.uses("workspace") {
		values["workspace"] = workspace(scene)
	}
	if j.renderer.Script != "" {
		values["script"] = filepath.Join(work, "flock_render.py")
		if err := os.WriteFile(values["script"], []byte(j.renderer.Script), 0o600); err != nil {
			return err
		}
	}
	for key, value := range j.Options {
		values[key] = value
	}
	args, err := j.renderer.arguments(values)
	if err != nil {
		return err
	}
	cmd := command(ctx, j.program, args...)
	// Some renderers write beside the project or in the current folder.
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(j.program)+string(os.PathListSeparator)+os.Getenv("PATH"))
	var log tail
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%s took longer than the time limit", j.renderer.Name)
		}
		return fmt.Errorf("%s stopped: %w\n%s", j.renderer.Name, err, log.String())
	}
	if j.renderer.Kind == kindProject {
		return nil
	}
	if _, err := collect(out, j.renderer.Kind, first, last); err != nil {
		return fmt.Errorf("%w\n%s", err, log.String())
	}
	return nil
}

// serve renders what the other side asks for. Only a worker that Flock starts
// on the same computer (local) opens the project where it lies.
func serve(ctx context.Context, program string, local bool, r *bufio.Reader, w io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := write(w, message{Protocol: protocol, Version: "Flock " + flockVersion}); err != nil {
		return err
	}
	ask, err := read(r)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return err
	}
	refuse := func(err error) error { return write(w, message{Error: err.Error()}) }
	if ask.Protocol != protocol {
		return refuse(errors.New("this computer has another version of Flock"))
	}
	kind, err := pick(ask.Renderer, "")
	if err != nil {
		return refuse(err)
	}
	path, err := kind.find(program)
	if err != nil {
		return refuse(err)
	}
	version, err := kind.version(ctx, path)
	if err != nil {
		return refuse(err)
	}
	if err := write(w, message{Version: version}); err != nil {
		return err
	}
	task, err := read(r)
	if errors.Is(err, io.EOF) {
		return nil // only asked whether this computer is ready
	}
	if err != nil {
		return err
	}
	if task.Options, err = kind.options(task.Options, task.Format); err != nil {
		return refuse(err)
	}
	if task.Format, err = kind.format(task.Format); err != nil {
		return refuse(err)
	}
	work, err := os.MkdirTemp("", workPrefix+"*")
	if err != nil {
		return refuse(err)
	}
	defer os.RemoveAll(work)
	// macOS keeps temporary folders behind a link, which some renderers
	// don't follow.
	if real, err := filepath.EvalSymlinks(work); err == nil {
		work = real
	}
	current := job{renderer: kind, program: path, project: task.Project, message: task}
	if !local {
		if !filepath.IsLocal(filepath.FromSlash(task.Project)) {
			return refuse(errors.New("the project's name leads outside its folder"))
		}
		archive, folder := filepath.Join(work, "project.tar"), filepath.Join(work, "project")
		if err := receive(r, archive, task, maxProject); err != nil {
			return err
		}
		if err := unpackFiles(archive, folder); err != nil {
			return refuse(err)
		}
		_ = os.Remove(archive)
		current.project = filepath.Join(folder, filepath.FromSlash(task.Project))
	}
	if err := write(w, message{Version: version}); err != nil {
		return err
	}

	// Reading goes on while a frame renders: when the other side goes away,
	// the renderer must not keep running for nobody.
	requests := make(chan message)
	go func() {
		defer cancel()
		defer close(requests)
		for {
			m, err := read(r)
			if err != nil {
				return
			}
			select {
			case requests <- m:
			case <-ctx.Done():
				return
			}
		}
	}()
	for {
		m, open := <-requests
		if !open {
			return nil
		}
		if err := current.answer(ctx, work, m, w); err != nil {
			return err
		}
	}
}

func (j job) answer(ctx context.Context, work string, m message, w io.Writer) error {
	limit := time.Duration(m.Timeout) * time.Second
	if m.First < 0 || m.Last < m.First || m.Last-m.First >= maxChunk && j.renderer.Kind != kindProject || limit < time.Second || limit > longestFrameTimeout*maxChunk {
		return write(w, message{Error: "invalid request for frames"})
	}
	timed, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	if err := j.render(timed, work, m.First, m.Last); err != nil {
		return write(w, message{Error: err.Error()})
	}
	if j.renderer.Kind == kindProject {
		return write(w, message{Done: true})
	}
	out := filepath.Join(work, "out")
	pictures, err := collect(out, j.renderer.Kind, m.First, m.Last)
	if err != nil {
		return write(w, message{Error: err.Error()})
	}
	span := timespan(pictures)
	for _, p := range pictures {
		size, digest, err := inspect(p.path)
		if err == nil && size > maxPicture {
			err = errors.New("a picture is larger than 4 GB")
		}
		if err != nil {
			return write(w, message{Error: err.Error()})
		}
		if err := write(w, message{Name: filepath.ToSlash(p.name), Frame: p.frame, Size: size, Digest: digest}); err != nil {
			return err
		}
		if err := send(w, p.path, size); err != nil {
			return err
		}
	}
	return write(w, message{Done: true, Span: span})
}

// timespan is how long the renderer took from the first saved picture to the
// last. The time before that went mostly into starting up.
func timespan(pictures []picture) float64 {
	var first, last time.Time
	for _, p := range pictures {
		info, err := os.Stat(p.path)
		if err != nil {
			return 0
		}
		at := info.ModTime()
		if first.IsZero() || at.Before(first) {
			first = at
		}
		if at.After(last) {
			last = at
		}
	}
	return last.Sub(first).Seconds()
}
