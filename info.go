package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// What a project file tells about itself.
type facts struct {
	Renderer string              `json:"renderer"`
	First    *int                `json:"first,omitempty"`
	Last     *int                `json:"last,omitempty"`
	Choices  map[string][]string `json:"choices,omitempty"` // for options, by key
}

const blendFacts = `import bpy, json
s = bpy.context.scene
print("FLOCK" + json.dumps({"first": s.frame_start, "last": s.frame_end,
  "choices": {"scene": [x.name for x in bpy.data.scenes], "engine": [s.render.engine]}}))`

func info(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("info", flag.ContinueOnError)
	project := flags.String("project", "", "project or scene file")
	id := flags.String("renderer", "", "renderer, if the file's extension doesn't tell")
	program := flags.String("program", "", "the renderer's executable")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *project == "" {
		return errors.New("provide --project FILE")
	}
	kind, err := pick(*id, *project)
	if err != nil {
		return err
	}
	if !exists(*project) {
		return fmt.Errorf("%s isn't there", *project)
	}
	found := facts{Renderer: kind.ID}
	switch {
	case kind.ID == "blender":
		path, err := kind.find(*program)
		if err != nil {
			break
		}
		limited, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		data, err := command(limited, path, "-b", "--disable-autoexec", *project, "--python-expr", blendFacts).Output()
		if err != nil {
			return fmt.Errorf("Blender couldn't open the project: %w", err)
		}
		if _, after, ok := strings.Cut(string(data), "FLOCK{"); ok {
			line, _, _ := strings.Cut("{"+after, "\n")
			if err := json.Unmarshal([]byte(line), &found); err != nil {
				return err
			}
		}
	case kind.ID == "nuke":
		err = scan(*project, found.nuke())
	case strings.EqualFold(filepath.Ext(*project), ".ma"):
		err = scan(*project, found.maya)
	case kind.Kind == kindStill:
		err = found.sequence(*project)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(found)
}

// scan reads the lines of a text project. Overlong ones hold data, not facts.
func scan(path string, each func(line string)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		line, long, err := r.ReadLine()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		each(string(line))
		for long && err == nil {
			_, long, err = r.ReadLine()
		}
	}
}

func (f *facts) nuke() func(string) {
	depth, write, name := 0, false, ""
	number := func(line, key string) *int {
		value, ok := strings.CutPrefix(line, key+" ")
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if !ok || err != nil || n < 0 {
			return nil
		}
		return &n
	}
	return func(line string) {
		if depth == 0 {
			write, name = strings.HasPrefix(line, "Write {"), ""
		}
		line = strings.TrimSpace(line)
		if depth == 1 {
			if n := number(line, "first_frame"); n != nil && f.First == nil {
				f.First = n
			}
			if n := number(line, "last_frame"); n != nil && f.Last == nil {
				f.Last = n
			}
			if value, ok := strings.CutPrefix(line, "name "); ok && write {
				name = value
			}
		}
		before := depth
		depth = max(0, depth+strings.Count(line, "{")-strings.Count(line, "}"))
		if before > 0 && depth == 0 && name != "" {
			if f.Choices == nil {
				f.Choices = map[string][]string{}
			}
			f.Choices["node"] = append(f.Choices["node"], name)
		}
	}
}

var mayaFrame = regexp.MustCompile(`^\s*setAttr(?: -\w+(?: on| off)?)* "\.(fs|ef)" (-?[\d.]+);`)

func (f *facts) maya(line string) {
	parts := mayaFrame.FindStringSubmatch(line)
	if parts == nil {
		return
	}
	value, err := strconv.ParseFloat(parts[2], 64)
	if err != nil || value < 0 {
		return
	}
	n := int(math.Round(value))
	if parts[1] == "fs" {
		f.First = &n
	} else {
		f.Last = &n
	}
}

// sequence finds the numbered files that belong together with this one.
func (f *facts) sequence(project string) error {
	mine := numbered.FindStringSubmatch(filepath.Base(project))
	if mine == nil {
		return nil
	}
	entries, err := os.ReadDir(filepath.Dir(project))
	if err != nil {
		return err
	}
	var frames []int
	for _, entry := range entries {
		parts := numbered.FindStringSubmatch(entry.Name())
		if parts == nil || parts[1] != mine[1] || parts[3] != mine[3] {
			continue
		}
		if n, err := strconv.Atoi(parts[2]); err == nil && filepath.Base(sceneFor(project, n)) == entry.Name() {
			frames = append(frames, n)
		}
	}
	if len(frames) > 0 {
		first, last := slices.Min(frames), slices.Max(frames)
		f.First, f.Last = &first, &last
	}
	return nil
}

// packBlend saves a copy of a Blender project with its resources inside.
func packBlend(ctx context.Context, blender, project, output string) error {
	if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return fmt.Errorf("output already exists: %s", output)
		}
		return err
	}
	output, err := filepath.Abs(output)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		return err
	}
	work, err := os.MkdirTemp(filepath.Dir(output), ".flock-pack-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	staged := filepath.Join(work, "project.blend")
	const script = "import bpy,sys; bpy.ops.file.pack_all(); bpy.ops.wm.save_as_mainfile(filepath=sys.argv[-1], copy=True)"
	cmd := command(ctx, blender, "-b", "--disable-autoexec", project,
		"--python-exit-code", "1", "--python-expr", script, "--", staged)
	var log tail
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("Blender could not pack the project: %w\n%s", err, log.String())
	}
	return publish(staged, output)
}
