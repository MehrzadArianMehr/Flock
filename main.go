package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image/png"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const maxProject = 32 << 30
const maxFrame = 1 << 30
const defaultFrameTimeout = 2 * time.Hour
const longestFrameTimeout = 24 * time.Hour

type renderIdentity struct {
	Source  string `json:"source_sha256"`
	Blender string `json:"blender"`
	First   int    `json:"first_frame"`
	Last    int    `json:"last_frame"`
	Packed  bool   `json:"pack_resources"`
}

func checkManifest(path string, expected renderIdentity) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() > 4096 {
		return false, errors.New("invalid Flock job manifest")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	var actual renderIdentity
	if err := json.Unmarshal(data, &actual); err != nil {
		return false, fmt.Errorf("invalid Flock job manifest: %w", err)
	}
	if actual != expected {
		return false, errors.New("output folder belongs to a different render; choose a new folder")
	}
	return true, nil
}

func writeManifest(path string, identity renderIdentity) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".flock-job-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	writeErr := json.NewEncoder(f).Encode(identity)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		return errors.Join(writeErr, closeErr)
	}
	return os.Link(f.Name(), path)
}

func completePNG(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := png.DecodeConfig(f); err != nil {
		return err
	}
	const iend = "\x00\x00\x00\x00IEND\xae\x42\x60\x82"
	if _, err := f.Seek(-int64(len(iend)), io.SeekEnd); err != nil {
		return err
	}
	tail := make([]byte, len(iend))
	if _, err := io.ReadFull(f, tail); err != nil || string(tail) != iend {
		return errors.New("PNG has no complete end marker")
	}
	return nil
}

type header struct {
	Version        string `json:"version,omitempty"`
	Frame          int    `json:"frame,omitempty"`
	Size           int64  `json:"size,omitempty"`
	Digest         string `json:"sha256,omitempty"`
	Error          string `json:"error,omitempty"`
	TimeoutSeconds int64  `json:"timeout_seconds,omitempty"`
}

func writeHeader(w io.Writer, h header) error { return json.NewEncoder(w).Encode(h) }

func readHeader(r *bufio.Reader) (header, error) {
	var h header
	line, err := r.ReadSlice('\n')
	if err != nil {
		return h, err
	}
	return h, json.Unmarshal(line, &h)
}

func inspect(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, f)
	return n, hex.EncodeToString(hash.Sum(nil)), err
}

func receive(r io.Reader, path string, h header, limit int64) error {
	if h.Size <= 0 || h.Size > limit || len(h.Digest) != 64 {
		return errors.New("invalid payload header")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, writeErr := io.CopyN(io.MultiWriter(f, hash), r, h.Size)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil || hex.EncodeToString(hash.Sum(nil)) != h.Digest {
		_ = os.Remove(path)
		return errors.New("incomplete or invalid payload")
	}
	return nil
}

func send(w io.Writer, path string, size int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.CopyN(w, f, size)
	return err
}

func blenderPath(explicit string) (string, error) {
	if explicit != "" {
		return exec.LookPath(explicit)
	}
	if value := os.Getenv("FLOCK_BLENDER"); value != "" {
		return exec.LookPath(value)
	}
	if path, err := exec.LookPath("blender"); err == nil {
		return path, nil
	}
	return exec.LookPath("/Applications/Blender.app/Contents/MacOS/Blender")
}

func version(ctx context.Context, blender string) (string, error) {
	data, err := exec.CommandContext(ctx, blender, "--version").Output()
	if err != nil {
		return "", err
	}
	first, _, _ := strings.Cut(string(data), "\n")
	if !strings.HasPrefix(first, "Blender ") {
		return "", errors.New("renderer did not report a Blender version")
	}
	return strings.TrimSpace(first), nil
}

func renderFrame(ctx context.Context, blender, project, work string, frame int) (string, error) {
	if frame < 1 || frame > 999999 {
		return "", errors.New("frame is outside the supported range")
	}
	output := filepath.Join(work, "frame_####")
	image := filepath.Join(work, fmt.Sprintf("frame_%04d.png", frame))
	cmd := exec.CommandContext(ctx, blender, "-b", "--disable-autoexec", project,
		"-o", output, "-F", "PNG", "-f", strconv.Itoa(frame))
	var logs tail
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("Blender frame %d exceeded its frame timeout", frame)
		}
		return "", fmt.Errorf("Blender frame %d: %w\n%s", frame, err, logs.data)
	}
	if err := completePNG(image); err != nil {
		return "", fmt.Errorf("Blender did not produce a valid PNG for frame %d: %w\n%s", frame, err, logs.data)
	}
	return image, nil
}

// Keep the useful end of Blender's console log without accumulating megabytes.
type tail struct{ data []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.data = append(t.data, p...)
	if len(t.data) > 4096 {
		t.data = append(t.data[:0], t.data[len(t.data)-4096:]...)
	}
	return len(p), nil
}

func serve(ctx context.Context, blender string, r *bufio.Reader, w io.Writer) error {
	build, err := version(ctx, blender)
	if err != nil {
		return err
	}
	if err := writeHeader(w, header{Version: build}); err != nil {
		return err
	}
	projectHeader, err := readHeader(r)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "flock-worker-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	project := filepath.Join(dir, "project.blend")
	if err := receive(r, project, projectHeader, maxProject); err != nil {
		return err
	}
	if err := writeHeader(w, header{Version: build}); err != nil {
		return err
	}
	for {
		request, err := readHeader(r)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		timeout := defaultFrameTimeout
		if request.TimeoutSeconds != 0 {
			if request.TimeoutSeconds < 1 || request.TimeoutSeconds > int64(longestFrameTimeout/time.Second) {
				if err := writeHeader(w, header{Frame: request.Frame, Error: "frame timeout must be between 1 second and 24 hours"}); err != nil {
					return err
				}
				continue
			}
			timeout = time.Duration(request.TimeoutSeconds) * time.Second
		}
		frameContext, cancel := context.WithTimeout(ctx, timeout)
		rendered, err := renderFrame(frameContext, blender, project, dir, request.Frame)
		cancel()
		if err == nil {
			var size int64
			var digest string
			size, digest, err = inspect(rendered)
			if err == nil && size <= maxFrame {
				if err := writeHeader(w, header{Frame: request.Frame, Size: size, Digest: digest}); err != nil {
					return err
				}
				if err := send(w, rendered, size); err != nil {
					return err
				}
				_ = os.Remove(rendered)
				continue
			}
			if err == nil {
				err = errors.New("render exceeds the frame size limit")
			}
		}
		if err := writeHeader(w, header{Frame: request.Frame, Error: err.Error()}); err != nil {
			return err
		}
	}
}

type worker struct {
	name string
	in   io.WriteCloser
	out  *bufio.Reader
	cmd  *exec.Cmd
}

var sshTarget = regexp.MustCompile(`^([A-Za-z0-9_.-]+@)?[A-Za-z0-9][A-Za-z0-9_.-]*$`)

func connect(ctx context.Context, name, blender, project string, expected header) (*worker, error) {
	var cmd *exec.Cmd
	if strings.HasPrefix(name, "local#") {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		cmd = exec.CommandContext(ctx, exe, "worker", "--blender", blender)
	} else {
		if !sshTarget.MatchString(name) {
			return nil, fmt.Errorf("invalid SSH host: %s", name)
		}
		cmd = exec.CommandContext(ctx, "ssh", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
			"-o", "ConnectTimeout=8", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2",
			"--", name, "flock-render worker")
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	w := &worker{name: name, in: in, out: bufio.NewReaderSize(out, 32<<10), cmd: cmd}
	if err := w.prepare(project, expected); err != nil {
		_ = w.cmd.Process.Kill()
		w.close()
		return nil, err
	}
	return w, nil
}

func (w *worker) close() {
	_ = w.in.Close()
	_ = w.cmd.Wait()
}

func (w *worker) prepare(project string, expected header) error {
	hello, err := readHeader(w.out)
	if err != nil {
		return err
	}
	if hello.Version != expected.Version {
		return fmt.Errorf("version mismatch: %s, wanted %s", hello.Version, expected.Version)
	}
	if err := writeHeader(w.in, expected); err != nil {
		return err
	}
	if err := send(w.in, project, expected.Size); err != nil {
		return err
	}
	ack, err := readHeader(w.out)
	if err == nil && ack.Version != expected.Version {
		err = errors.New("worker did not acknowledge the project")
	}
	return err
}

func (w *worker) frame(frame int, output string, timeout time.Duration) error {
	if err := writeHeader(w.in, header{Frame: frame, TimeoutSeconds: int64(timeout / time.Second)}); err != nil {
		return err
	}
	reply, err := readHeader(w.out)
	if err != nil {
		return err
	}
	if reply.Frame != frame {
		return errors.New("worker replied with a different frame number")
	}
	if reply.Error != "" {
		return errors.New(reply.Error)
	}
	f, err := os.CreateTemp(output, ".flock-frame-*")
	if err != nil {
		return err
	}
	path := f.Name()
	_ = f.Close()
	_ = os.Remove(path)
	defer os.Remove(path)
	if err := receive(w.out, path, reply, maxFrame); err != nil {
		return err
	}
	if err := completePNG(path); err != nil {
		return err
	}
	// Link is atomic and never replaces a frame from an earlier render.
	return os.Link(path, filepath.Join(output, fmt.Sprintf("frame_%04d.png", frame)))
}

func frameRange(value string) (int, int, error) {
	a, b, ok := strings.Cut(value, ":")
	if !ok {
		b = a
	}
	first, firstErr := strconv.Atoi(a)
	last, lastErr := strconv.Atoi(b)
	if firstErr != nil || lastErr != nil || first < 1 || last < first || last > 999999 || last-first > 49999 {
		return 0, 0, errors.New("frames must be N or START:END (up to 50,000 frames)")
	}
	return first, last, nil
}

func pack(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("pack", flag.ContinueOnError)
	project := flags.String("project", "", "source .blend file")
	output := flags.String("output", "", "new packed .blend file")
	binary := flags.String("blender", "", "Blender executable")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if filepath.Ext(*project) != ".blend" || filepath.Ext(*output) != ".blend" {
		return errors.New("provide --project SOURCE.blend and --output NEW.blend")
	}
	if _, err := os.Lstat(*output); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return fmt.Errorf("output already exists: %s", *output)
		}
		return err
	}
	blender, err := blenderPath(*binary)
	if err != nil {
		return err
	}
	parent, err := filepath.Abs(filepath.Dir(*output))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	work, err := os.MkdirTemp(parent, ".flock-pack-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	staged := filepath.Join(work, "project.blend")
	const script = "import bpy,sys; bpy.ops.file.pack_all(); bpy.ops.wm.save_as_mainfile(filepath=sys.argv[-1], copy=True)"
	cmd := exec.CommandContext(ctx, blender, "-b", "--disable-autoexec", *project,
		"--python-exit-code", "1", "--python-expr", script, "--", staged)
	var logs tail
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("Blender could not pack the set: %w\n%s", err, logs.data)
	}
	if err := os.Link(staged, *output); err != nil {
		return fmt.Errorf("could not publish the packed set: %w", err)
	}
	fmt.Printf("Packed resources into %s\n", *output)
	return nil
}

func render(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("render", flag.ContinueOnError)
	project := flags.String("project", "", "packed .blend file")
	output := flags.String("output", "", "output folder")
	frames := flags.String("frames", "1", "frame number or inclusive range")
	binary := flags.String("blender", "", "Blender executable")
	hosts := flags.String("ssh", "", "comma-separated preconfigured SSH hosts")
	noLocal := flags.Bool("no-local", false, "don't use the coordinator to render")
	localWorkers := flags.Int("local-workers", 1, "local renderer processes, up to 4")
	autoPack := flags.Bool("pack", false, "pack Blender resources into a temporary copy before dispatch")
	resume := flags.Bool("resume", false, "skip completed frames from the same render")
	frameTimeout := flags.Duration("frame-timeout", defaultFrameTimeout, "maximum Blender runtime per frame on a worker")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if filepath.Ext(*project) != ".blend" || *output == "" {
		return errors.New("provide --project FILE.blend and --output DIR")
	}
	if *localWorkers < 1 || *localWorkers > 4 {
		return errors.New("--local-workers must be 1 to 4")
	}
	if *frameTimeout < time.Second || *frameTimeout > longestFrameTimeout || *frameTimeout%time.Second != 0 {
		return errors.New("--frame-timeout must be a whole number of seconds between 1s and 24h")
	}
	first, last, err := frameRange(*frames)
	if err != nil {
		return err
	}
	blender, err := blenderPath(*binary)
	if err != nil {
		return err
	}
	build, err := version(ctx, blender)
	if err != nil {
		return err
	}
	size, digest, err := inspect(*project)
	if err != nil {
		return err
	}
	if size <= 0 || size > maxProject {
		return errors.New("invalid project size")
	}
	if err := os.MkdirAll(*output, 0755); err != nil {
		return err
	}
	identity := renderIdentity{Source: digest, Blender: build, First: first, Last: last, Packed: *autoPack}
	manifest := filepath.Join(*output, ".flock-job.json")
	recorded, err := checkManifest(manifest, identity)
	if err != nil {
		return err
	}
	queue := make([]int, 0, last-first+1)
	for frame := first; frame <= last; frame++ {
		dest := filepath.Join(*output, fmt.Sprintf("frame_%04d.png", frame))
		if info, err := os.Lstat(dest); err == nil {
			if !*resume || !recorded {
				return fmt.Errorf("output already exists: %s", dest)
			}
			if !info.Mode().IsRegular() || completePNG(dest) != nil {
				return fmt.Errorf("cannot resume over an incomplete or non-regular file: %s", dest)
			}
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		queue = append(queue, frame)
	}
	if len(queue) == 0 {
		fmt.Println("All requested frames are already present.")
		return nil
	}
	if *autoPack {
		dir, err := os.MkdirTemp("", "flock-dispatch-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		packed := filepath.Join(dir, "packed.blend")
		if err := pack(ctx, []string{"--blender", blender, "--project", *project, "--output", packed}); err != nil {
			return err
		}
		*project = packed
		size, digest, err = inspect(*project)
		if err != nil {
			return err
		}
		if size <= 0 || size > maxProject {
			return errors.New("invalid packed project size")
		}
	}
	var names []string
	if !*noLocal {
		for i := 1; i <= *localWorkers; i++ {
			names = append(names, fmt.Sprintf("local#%d", i))
		}
	}
	for _, name := range strings.Split(*hosts, ",") {
		if name = strings.TrimSpace(name); name != "" {
			if !sshTarget.MatchString(name) {
				return fmt.Errorf("invalid SSH host: %s", name)
			}
			names = append(names, name)
		}
	}
	var active []*worker
	for _, name := range names {
		node, err := connect(ctx, name, blender, *project, header{Version: build, Size: size, Digest: digest})
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s unavailable: %v\n", name, err)
			continue
		}
		active = append(active, node)
		defer node.close()
	}
	if len(active) > 0 && !recorded {
		if err := writeManifest(manifest, identity); err != nil {
			return fmt.Errorf("could not record the job: %w", err)
		}
	}
	type result struct {
		worker *worker
		frame  int
		err    error
	}
	results := make(chan result, len(active))
	running := 0
	dispatched := func() {
		for len(active) > 0 && len(queue) > 0 {
			node, frame := active[0], queue[0]
			active, queue = active[1:], queue[1:]
			running++
			go func() { results <- result{node, frame, node.frame(frame, *output, *frameTimeout)} }()
		}
	}
	dispatched()
	for running > 0 {
		reply := <-results
		running--
		if reply.err != nil {
			fmt.Fprintf(os.Stderr, "%s failed frame %d: %v\n", reply.worker.name, reply.frame, reply.err)
			queue = append(queue, reply.frame)
		} else {
			active = append(active, reply.worker)
			fmt.Printf("Frame %d saved from %s\n", reply.frame, reply.worker.name)
		}
		dispatched()
	}
	if len(queue) != 0 {
		return fmt.Errorf("%d frame(s) remain unfinished; finished frames were kept", len(queue))
	}
	return nil
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("use flock-render render --project FILE.blend --output DIR --frames 1:5")
	}
	switch args[0] {
	case "pack":
		return pack(ctx, args[1:])
	case "render":
		return render(ctx, args[1:])
	case "worker":
		flags := flag.NewFlagSet("worker", flag.ContinueOnError)
		binary := flags.String("blender", "", "Blender executable")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		blender, err := blenderPath(*binary)
		if err != nil {
			return err
		}
		return serve(ctx, blender, bufio.NewReaderSize(os.Stdin, 16<<10), os.Stdout)
	case "version":
		fmt.Println("Flock render preview 0.1.1")
		return nil
	default:
		return fmt.Errorf("unknown command: %s", args[0])
	}
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
