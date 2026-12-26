package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// An event tells a person, or the app with --json, what happened.
type event struct {
	Event   string   `json:"event"`
	Worker  string   `json:"worker,omitempty"`
	Version string   `json:"version,omitempty"`
	First   int      `json:"first"`
	Last    int      `json:"last"`
	Total   int      `json:"total,omitempty"`
	Done    int      `json:"done,omitempty"`
	Files   []string `json:"files,omitempty"`
	Seconds float64  `json:"seconds,omitempty"`
	Message string   `json:"message,omitempty"`
}

type reporter struct{ asJSON bool }

func (r reporter) tell(e event) {
	if r.asJSON {
		_ = json.NewEncoder(os.Stdout).Encode(e)
		return
	}
	frames := fmt.Sprintf("Frame %d", e.First)
	if e.Last != e.First {
		frames = fmt.Sprintf("Frames %d to %d", e.First, e.Last)
	}
	switch e.Event {
	case "job":
		fmt.Printf("%d frames to render, %d already there\n", e.Total-e.Done, e.Done)
	case "ready":
		fmt.Printf("%s is ready with %s\n", e.Worker, e.Version)
	case "unavailable":
		fmt.Fprintf(os.Stderr, "%s can't help: %s\n", e.Worker, e.Message)
	case "saved":
		fmt.Printf("%s saved from %s in %.1f s\n", frames, e.Worker, e.Seconds)
	case "failed":
		fmt.Fprintf(os.Stderr, "%s failed on %s: %s\n", frames, e.Worker, e.Message)
	case "warning":
		fmt.Fprintln(os.Stderr, e.Message)
	}
}

type identity struct {
	Protocol int               `json:"flock"`
	Source   string            `json:"source_sha256"`
	Renderer string            `json:"renderer"`
	Options  map[string]string `json:"options,omitempty"`
	Format   string            `json:"format,omitempty"`
	// Only for renderers whose picture depends on the whole range.
	First int `json:"first,omitempty"`
	Last  int `json:"last,omitempty"`
}

const manifestName = ".flock-job.json"
const recordName = ".flock-frames.jsonl"

func checkManifest(path string, expected identity) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return false, errors.New("invalid Flock job file in the output folder")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	var actual identity
	if err := json.Unmarshal(data, &actual); err != nil {
		return false, fmt.Errorf("invalid Flock job file in the output folder: %w", err)
	}
	if len(actual.Options) == 0 {
		actual.Options = nil
	}
	if len(expected.Options) == 0 {
		expected.Options = nil
	}
	if !reflect.DeepEqual(actual, expected) {
		return false, errors.New("the output folder belongs to a different render, or the project has changed since; choose a new folder")
	}
	return true, nil
}

func writeManifest(path string, id identity) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".flock-new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := errors.Join(json.NewEncoder(f).Encode(id), f.Close()); err != nil {
		return err
	}
	return publish(f.Name(), path)
}

type record struct {
	Frame int              `json:"frame"`
	Files map[string]int64 `json:"files"`
}

// finished reads which frames an earlier run saved, and checks that their
// files are still whole.
func finished(output string) (map[int]bool, error) {
	done := map[int]bool{}
	data, err := os.ReadFile(filepath.Join(output, recordName))
	if errors.Is(err, os.ErrNotExist) {
		return done, nil
	}
	if err != nil {
		return nil, err
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		var entry record
		if json.Unmarshal(line, &entry) != nil || len(entry.Files) == 0 {
			continue // the last line of a run that was cut off
		}
		whole := true
		for name, size := range entry.Files {
			path := filepath.Join(output, filepath.FromSlash(name))
			info, err := os.Stat(path)
			if !filepath.IsLocal(filepath.FromSlash(name)) || err != nil || info.Size() != size || complete(path) != nil {
				whole = false
			}
		}
		done[entry.Frame] = whole
	}
	return done, nil
}

type chunk struct{ first, last, tries int }

func (c chunk) frames() int { return c.last - c.first + 1 }

func chunks(frames []int, size int) []chunk {
	var list []chunk
	for _, frame := range frames {
		if n := len(list); n > 0 && list[n-1].last == frame-1 && list[n-1].frames() < size {
			list[n-1].last = frame
		} else {
			list = append(list, chunk{first: frame, last: frame})
		}
	}
	return list
}

type worker struct {
	name     string
	in       io.WriteCloser
	out      *bufio.Reader
	cmd      *exec.Cmd
	log      tail
	failures int
	size     int     // frames for its next launch
	span     float64 // seconds between the first and last frame of the last one
}

var sshTarget = regexp.MustCompile(`^([A-Za-z0-9_.-]+@)?[A-Za-z0-9][A-Za-z0-9_.-]*$`)

const thisComputer = "This computer"

func isLocal(name string) bool { return strings.HasPrefix(name, thisComputer) }

// dial starts a worker and asks whether it has the renderer.
func dial(ctx context.Context, name string, r renderer, program string) (*worker, string, error) {
	var cmd *exec.Cmd
	if isLocal(name) {
		exe, err := os.Executable()
		if err != nil {
			return nil, "", err
		}
		cmd = exec.CommandContext(ctx, exe, "worker", "--local", "--program", program)
	} else {
		if !sshTarget.MatchString(name) {
			return nil, "", fmt.Errorf("%q isn't a computer's SSH name", name)
		}
		cmd = exec.CommandContext(ctx, "ssh", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
			"-o", "ConnectTimeout=8", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2",
			"--", name, "flock-render worker")
	}
	w := &worker{name: name, cmd: cmd}
	var err error
	if w.in, err = cmd.StdinPipe(); err != nil {
		return nil, "", err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, "", err
	}
	w.out = bufio.NewReaderSize(out, 64<<10)
	cmd.Stderr = &w.log
	// A worker that loses its input stops its renderer and leaves by itself.
	cmd.Cancel = w.in.Close
	cmd.WaitDelay = 10 * time.Second
	if err := cmd.Start(); err != nil {
		return nil, "", err
	}
	version, err := w.greet(r)
	if err != nil {
		w.close()
		if text := strings.TrimSpace(w.log.String()); text != "" {
			err = fmt.Errorf("%w: %s", err, text)
		}
		return nil, "", err
	}
	return w, version, nil
}

func (w *worker) greet(r renderer) (string, error) {
	hello, err := read(w.out)
	if err != nil {
		return "", errors.New("Flock didn't answer there")
	}
	if hello.Protocol != protocol {
		return "", errors.New("it has another version of flock-render; install the same one")
	}
	if err := write(w.in, message{Protocol: protocol, Renderer: r.ID}); err != nil {
		return "", err
	}
	answer, err := read(w.out)
	if err != nil {
		return "", err
	}
	if answer.Error != "" {
		return "", errors.New(answer.Error)
	}
	return answer.Version, nil
}

func (w *worker) prepare(task message, archive string) error {
	if isLocal(w.name) {
		task.Size, task.Digest = 0, ""
	}
	if err := write(w.in, task); err != nil {
		return err
	}
	if !isLocal(w.name) {
		if err := send(w.in, archive, task.Size); err != nil {
			return err
		}
	}
	answer, err := read(w.out)
	if err == nil && answer.Error != "" {
		err = errors.New(answer.Error)
	}
	return err
}

func (w *worker) close() {
	_ = w.in.Close()
	_ = w.cmd.Wait()
}

// A renderer's failure leaves the worker usable; a broken connection doesn't.
type rendererError struct{ error }

func (w *worker) render(c chunk, output string, limit time.Duration) ([]record, error) {
	if err := write(w.in, message{First: c.first, Last: c.last, Timeout: int64(limit/time.Second) * int64(c.frames())}); err != nil {
		return nil, err
	}
	work, err := os.MkdirTemp(output, ".flock-new-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	type arrival struct {
		path, name string
		frame      int
		size       int64
	}
	var arrived []arrival
	for {
		m, err := read(w.out)
		if err != nil {
			return nil, err
		}
		if m.Error != "" {
			return nil, rendererError{errors.New(m.Error)}
		}
		if m.Done {
			w.span = m.Span
			break
		}
		name := filepath.FromSlash(m.Name)
		if !filepath.IsLocal(name) || strings.HasPrefix(filepath.Base(name), ".") || m.Frame < c.first || m.Frame > c.last {
			return nil, fmt.Errorf("%s sent a file that wasn't asked for: %s", w.name, m.Name)
		}
		path := filepath.Join(work, strconv.Itoa(len(arrived))+filepath.Ext(name))
		if err := receive(w.out, path, m, maxPicture); err != nil {
			return nil, err
		}
		if err := complete(path); err != nil {
			return nil, rendererError{fmt.Errorf("%s: %w", m.Name, err)}
		}
		arrived = append(arrived, arrival{path, name, m.Frame, m.Size})
	}
	saved := map[int]*record{}
	for _, a := range arrived {
		to := filepath.Join(output, a.name)
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return nil, err
		}
		_ = os.Chmod(a.path, 0o644)
		if err := publish(a.path, to); err != nil {
			return nil, err
		}
		if saved[a.frame] == nil {
			saved[a.frame] = &record{Frame: a.frame, Files: map[string]int64{}}
		}
		saved[a.frame].Files[filepath.ToSlash(a.name)] = a.size
	}
	list := make([]record, 0, len(saved))
	for frame := c.first; frame <= c.last; frame++ {
		if saved[frame] != nil {
			list = append(list, *saved[frame])
		}
	}
	return list, nil
}

func frameRange(value string) (int, int, error) {
	a, b, ok := strings.Cut(value, ":")
	if !ok {
		b = a
	}
	first, firstErr := strconv.Atoi(a)
	last, lastErr := strconv.Atoi(b)
	if firstErr != nil || lastErr != nil || first < 0 || last < first || last > 999999 || last-first > 49999 {
		return 0, 0, errors.New("frames must be N or START:END (up to 50,000 frames)")
	}
	return first, last, nil
}

// settings collects --set key=value.
type settings map[string]string

func (s settings) String() string { return "" }
func (s settings) Set(value string) error {
	key, value, ok := strings.Cut(value, "=")
	if !ok {
		return errors.New("use --set key=value")
	}
	s[key] = value
	return nil
}

func names(list string) ([]string, error) {
	var hosts []string
	for _, name := range strings.Split(list, ",") {
		name = strings.TrimSpace(name)
		if name == "" || slices.Contains(hosts, name) {
			continue
		}
		if !sshTarget.MatchString(name) {
			return nil, fmt.Errorf("%q isn't a computer's SSH name", name)
		}
		hosts = append(hosts, name)
	}
	return hosts, nil
}

func render(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("render", flag.ContinueOnError)
	project := flags.String("project", "", "project or scene file")
	output := flags.String("output", "", "folder for the frames")
	frames := flags.String("frames", "", "frame number or inclusive range, such as 1:240")
	id := flags.String("renderer", "", "renderer, if the file's extension doesn't tell")
	program := flags.String("program", "", "the renderer's executable on this computer")
	flags.StringVar(program, "blender", "", "same as --program")
	format := flags.String("format", "", "picture format, such as png or exr")
	given := settings{}
	flags.Var(given, "set", "an option of the renderer, as key=value; repeat for more")
	size := flags.Int("chunk", 0, "frames each launch of the renderer takes")
	folder := flags.String("folder", "", "folder to send to other computers together with the project")
	hosts := flags.String("ssh", "", "comma-separated SSH hosts that help")
	noLocal := flags.Bool("no-local", false, "don't render on this computer")
	localWorkers := flags.Int("local-workers", 1, "renderers to run at once on this computer, up to 4")
	packed := flags.Bool("pack", false, "Blender: send other computers a copy with its resources packed")
	resume := flags.Bool("resume", false, "go on with the same render and skip its finished frames")
	limit := flags.Duration("frame-timeout", defaultFrameTimeout, "longest time one frame may take")
	asJSON := flags.Bool("json", false, "print events as JSON lines")
	if err := flags.Parse(args); err != nil {
		return err
	}
	report := reporter{*asJSON}
	if *project == "" || *output == "" || flags.NArg() > 0 {
		return errors.New("provide --project FILE and --output FOLDER")
	}
	if *localWorkers < 1 || *localWorkers > 4 {
		return errors.New("--local-workers must be 1 to 4")
	}
	if *limit < time.Second || *limit > longestFrameTimeout || *limit%time.Second != 0 {
		return errors.New("--frame-timeout must be a whole number of seconds between 1s and 24h")
	}
	if *size < 0 || *size > maxChunk {
		return fmt.Errorf("--chunk must be 1 to %d", maxChunk)
	}
	kind, err := pick(*id, *project)
	if err != nil {
		return err
	}
	if *project, err = filepath.Abs(*project); err != nil {
		return err
	}
	if *output, err = filepath.Abs(*output); err != nil {
		return err
	}
	if *format, err = kind.format(strings.ToLower(*format)); err != nil {
		return err
	}
	options, err := kind.options(given, *format)
	if err != nil {
		return err
	}
	remotes, err := names(*hosts)
	if err != nil {
		return err
	}
	if *noLocal && len(remotes) == 0 {
		return errors.New("--no-local needs --ssh")
	}
	if *packed && kind.ID != "blender" {
		return errors.New("--pack is for Blender; for other renderers send the project's folder with --folder")
	}
	if kind.Kind == kindProject && len(remotes) > 0 {
		return fmt.Errorf("%s saves where its project says, so Flock runs it on this computer only", kind.Name)
	}
	if *frames == "" {
		*frames = "1"
		if parts := numbered.FindStringSubmatch(filepath.Base(*project)); kind.Kind == kindStill && parts != nil {
			*frames = strings.TrimLeft(parts[2], "0")
			if *frames == "" {
				*frames = "0"
			}
		}
	}
	first, last, err := frameRange(*frames)
	if err != nil {
		return err
	}
	// Without --chunk, each launch gets as many frames as fit its worker.
	fits := *size == 0 && kind.Kind == kindRange
	if *size == 0 {
		*size = max(kind.Chunk, 1)
	}
	if kind.Kind == kindStill {
		*size = 1
	}

	// The files that hold this job's scenes.
	scenes := []string{*project}
	if kind.Kind == kindStill && (last > first || exists(sceneFor(*project, first))) {
		scenes = nil
		for frame := first; frame <= last; frame++ {
			scene := sceneFor(*project, frame)
			if last > first && scene == *project && numbered.FindString(filepath.Base(scene)) == "" {
				return fmt.Errorf("%s renders one file per frame: number them, such as shot.0001.%s", kind.Name, kind.Files[0])
			}
			if !exists(scene) {
				return fmt.Errorf("there is no %s for frame %d", filepath.Base(scene), frame)
			}
			scenes = append(scenes, scene)
		}
	}
	source, err := fingerprint(scenes)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*output, 0o755); err != nil {
		return err
	}
	mine := identity{Protocol: protocol, Source: source, Options: options, Format: *format}
	if kind.uses("jobfirst") {
		mine.First, mine.Last = first, last
	}

	// Ask this computer's renderer first: it sets the version for all.
	var local string
	if !*noLocal {
		if local, err = kind.find(*program); err != nil {
			return err
		}
		if mine.Renderer, err = kind.version(ctx, local); err != nil {
			return err
		}
	}
	type member struct {
		worker  *worker
		version string
	}
	var team []member
	defer func() {
		for _, m := range team {
			m.worker.close()
		}
	}()
	join := func(name string) {
		w, version, err := dial(ctx, name, kind, local)
		if err == nil && mine.Renderer != "" && version != mine.Renderer {
			w.close()
			err = fmt.Errorf("it has %s, and this render needs %s", version, mine.Renderer)
		}
		if err != nil {
			report.tell(event{Event: "unavailable", Worker: name, Message: err.Error()})
			return
		}
		mine.Renderer = version
		team = append(team, member{w, version})
	}

	manifest := filepath.Join(*output, manifestName)
	for _, name := range remotes {
		join(name)
	}
	if local != "" {
		count := *localWorkers
		if kind.Kind == kindProject {
			count = 1
		}
		for i := 1; i <= count; i++ {
			name := thisComputer
			if count > 1 {
				name = fmt.Sprintf("%s %d", thisComputer, i)
			}
			join(name)
		}
	}
	if len(team) == 0 {
		return errors.New("no computer is ready to render")
	}
	recorded := false
	if kind.Kind != kindProject {
		if recorded, err = checkManifest(manifest, mine); err != nil {
			return err
		}
	}
	done := map[int]bool{}
	if recorded {
		if done, err = finished(*output); err != nil {
			return err
		}
	}
	var waiting []int
	for frame := first; frame <= last && kind.Kind != kindProject; frame++ {
		if done[frame] && *resume {
			continue
		}
		path := filepath.Join(*output, frameName(frame, "."+*format))
		if _, err := os.Lstat(path); err == nil {
			// Saved in the moment before a run was cut off.
			if *resume && recorded && complete(path) == nil {
				done[frame] = true
				continue
			}
			if *resume && recorded {
				return fmt.Errorf("%s is damaged or was changed; move it away, then resume", path)
			}
			return fmt.Errorf("%s already exists; go on with --resume, or choose a new folder", path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if done[frame] {
			return fmt.Errorf("frame %d is already in the folder; go on with --resume, or choose a new folder", frame)
		}
		waiting = append(waiting, frame)
	}
	queue := chunks(waiting, *size)
	if fits {
		queue = chunks(waiting, len(waiting))
	}
	total := last - first + 1
	if kind.Kind == kindProject {
		queue = []chunk{{first: first, last: last}}
	}
	report.tell(event{Event: "job", First: first, Last: last, Total: total, Done: total - countFrames(queue)})
	if len(queue) == 0 {
		return nil
	}

	// Other computers get a copy of the project; this one opens it in place.
	task := message{Options: options, Format: *format, Project: *project, JobFirst: first, JobLast: last}
	archive, away := "", task
	if slices.ContainsFunc(team, func(m member) bool { return !isLocal(m.worker.name) }) {
		temporary, err := os.MkdirTemp("", "flock-send-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(temporary)
		archive = filepath.Join(temporary, "project.tar")
		if away, err = bundle(ctx, task, scenes, *folder, *output, archive, local, *packed, report); err != nil {
			return err
		}
	}
	active := make([]*worker, 0, len(team))
	for _, m := range team {
		mission := task
		if !isLocal(m.worker.name) {
			mission = away
		}
		if err := m.worker.prepare(mission, archive); err != nil {
			report.tell(event{Event: "unavailable", Worker: m.worker.name, Message: err.Error()})
			continue
		}
		report.tell(event{Event: "ready", Worker: m.worker.name, Version: m.version})
		if fits {
			m.worker.size = *size
		}
		active = append(active, m.worker)
	}
	if len(active) == 0 {
		return errors.New("no computer could take the project")
	}
	if !recorded && kind.Kind != kindProject {
		if err := writeManifest(manifest, mine); err != nil {
			return fmt.Errorf("could not record the job: %w", err)
		}
	}
	unfinished, err := hand(ctx, queue, active, *output, *limit, kind.Kind == kindProject, report)
	if err != nil {
		return err
	}
	if after, err := fingerprint(scenes); err != nil || after != source {
		report.tell(event{Event: "warning", Message: "The project was saved again during the render. Later frames may show the newer version."})
	}
	if unfinished > 0 {
		return fmt.Errorf("%d of %d frames are missing; the finished ones were kept, and --resume goes on from there", unfinished, total)
	}
	return nil
}

func countFrames(queue []chunk) (n int) {
	for _, c := range queue {
		n += c.frames()
	}
	return n
}

// A launch should render for at least launchTime seconds, and for startTimes as
// long as the renderer needs to start. A renderer that takes minutes to open
// must not be opened for every frame. Longer launches lose more when stopped.
const launchTime, startTimes = 30.0, 4.0

// share cuts the first frames off a run for one worker. Near the end it leaves
// some for the others, so that all of them finish at about the same time.
func (w *worker) share(c chunk, left, workers int) (mine, rest chunk) {
	size := w.size
	if workers > 1 {
		size = min(size, (left+workers*2-1)/(workers*2))
	}
	if w.size == 0 || c.frames() <= size {
		return c, chunk{first: 1, last: 0}
	}
	return chunk{first: c.first, last: c.first + size - 1}, chunk{first: c.first + size, last: c.last}
}

// learn sets the size of the next launch from how long this one took.
func (w *worker) learn(frames int, seconds float64) {
	switch {
	case w.size == 0 || frames == 1 && w.size > 1:
		// The size is fixed, or this was a leftover frame.
	case frames == 1:
		// One frame doesn't tell whether starting or rendering took the time.
		if seconds <= launchTime {
			w.size = 4
		} else if seconds <= 20*launchTime {
			w.size = 2
		}
	default:
		each := seconds / float64(frames)
		if w.span > 0 {
			each = min(each, w.span/float64(frames-1))
		}
		start := seconds - each*float64(frames)
		fit := int(max(launchTime, startTimes*start) / max(each, 0.001))
		w.size = max(1, min(fit, frames*4, 100))
	}
}

// hand gives frames to whoever is free until none are left. A failed group is
// tried again frame by frame, so one bad frame doesn't take others with it.
func hand(ctx context.Context, queue []chunk, active []*worker, output string, limit time.Duration, whole bool, report reporter) (int, error) {
	var log *os.File
	if !whole {
		var err error
		if log, err = os.OpenFile(filepath.Join(output, recordName), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err != nil {
			return 0, err
		}
		defer log.Close()
		// End a line that an earlier run may have left half written.
		if _, err := log.WriteString("\n"); err != nil {
			return 0, err
		}
	}
	type result struct {
		worker  *worker
		chunk   chunk
		saved   []record
		seconds float64
		err     error
	}
	results := make(chan result, len(active))
	running, lost := 0, 0
	give := func() {
		for len(active) > 0 && len(queue) > 0 && ctx.Err() == nil {
			w, c := active[0], queue[0]
			left, workers := countFrames(queue), len(active)+running
			active, queue = active[1:], queue[1:]
			running++
			if mine, rest := w.share(c, left, workers); rest.frames() > 0 {
				c, queue = mine, append([]chunk{rest}, queue...)
			}
			report.tell(event{Event: "started", Worker: w.name, First: c.first, Last: c.last})
			go func() {
				start := time.Now()
				saved, err := w.render(c, output, limit)
				results <- result{w, c, saved, time.Since(start).Seconds(), err}
			}()
		}
	}
	give()
	for running > 0 {
		r := <-results
		running--
		c := r.chunk
		if r.err == nil {
			r.worker.failures = 0
			r.worker.learn(c.frames(), r.seconds)
			active = append(active, r.worker)
			var files []string
			for _, entry := range r.saved {
				line, err := json.Marshal(entry)
				if err == nil {
					_, err = log.Write(append(line, '\n'))
				}
				if err != nil {
					return 0, err
				}
				for name := range entry.Files {
					files = append(files, name)
				}
			}
			slices.Sort(files)
			report.tell(event{Event: "saved", Worker: r.worker.name, First: c.first, Last: c.last, Files: files, Seconds: r.seconds})
			give()
			continue
		}
		if ctx.Err() != nil {
			lost += c.frames()
			continue
		}
		report.tell(event{Event: "failed", Worker: r.worker.name, First: c.first, Last: c.last, Message: r.err.Error()})
		var fault rendererError
		if !errors.As(r.err, &fault) {
			report.tell(event{Event: "unavailable", Worker: r.worker.name, Message: "the connection ended"})
			queue = append(queue, c)
			give()
			continue
		}
		switch {
		case whole:
			lost += c.frames()
		case c.frames() > 1:
			for frame := c.first; frame <= c.last; frame++ {
				queue = append(queue, chunk{first: frame, last: frame})
			}
		case c.tries < 1:
			c.tries++
			queue = append(queue, c)
		default:
			lost++
		}
		if r.worker.failures++; r.worker.failures >= 3 {
			report.tell(event{Event: "unavailable", Worker: r.worker.name, Message: "it failed three times in a row"})
		} else {
			active = append(active, r.worker)
		}
		give()
	}
	if ctx.Err() != nil {
		return 0, fmt.Errorf("stopped; %d frames are missing, and --resume goes on from there", lost+countFrames(queue))
	}
	return lost + countFrames(queue), nil
}

func fingerprint(paths []string) (string, error) {
	hash := sha256.New()
	for _, path := range paths {
		size, digest, err := inspect(path)
		if err != nil {
			return "", err
		}
		if size == 0 {
			return "", fmt.Errorf("%s is empty", path)
		}
		if len(paths) == 1 {
			return digest, nil
		}
		fmt.Fprintf(hash, "%s %s\n", filepath.Base(path), digest)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// bundle puts what other computers need into one archive: the whole folder,
// a packed Blender file, or just the scenes.
func bundle(ctx context.Context, task message, scenes []string, folder, output, archive, blender string, packed bool, report reporter) (message, error) {
	base := filepath.Dir(task.Project)
	var list []string
	switch {
	case packed:
		if folder != "" {
			return task, errors.New("use --pack or --folder, not both")
		}
		if blender == "" {
			kind, err := pick("blender", "")
			if err != nil {
				return task, err
			}
			if blender, err = kind.find(""); err != nil {
				return task, err
			}
		}
		base = filepath.Dir(archive)
		list = []string{"packed.blend"}
		if err := packBlend(ctx, blender, task.Project, filepath.Join(base, list[0])); err != nil {
			return task, err
		}
		task.Project = filepath.Join(base, list[0])
	case folder != "":
		var err error
		if base, err = filepath.Abs(folder); err != nil {
			return task, err
		}
		var links []string
		if list, links, err = filesIn(base, output); err != nil {
			return task, err
		}
		if len(links) > 0 {
			report.tell(event{Event: "warning", Message: fmt.Sprintf("%d links in the folder aren't sent, such as %s", len(links), links[0])})
		}
	default:
		for _, scene := range scenes {
			list = append(list, filepath.Base(scene))
		}
	}
	name, err := filepath.Rel(base, task.Project)
	if err != nil || !filepath.IsLocal(name) {
		return task, errors.New("the project isn't inside --folder")
	}
	if err := packFiles(base, list, archive); err != nil {
		return task, err
	}
	task.Project = filepath.ToSlash(name)
	if task.Size, task.Digest, err = inspect(archive); err != nil {
		return task, err
	}
	if task.Size > maxProject {
		return task, errors.New("the project is larger than 64 GB")
	}
	return task, nil
}
