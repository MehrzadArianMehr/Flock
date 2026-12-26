package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The tests drive the real flock-render with stand-ins for the renderers.
// A stand-in is this test program under the renderer's name. It accepts only
// the arguments that the renderer's manual describes, and names its pictures
// the way that renderer does.
var flockBinary, standIns string

func TestMain(m *testing.M) {
	name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	if act, ok := acts[name]; ok {
		os.Exit(act(os.Args[1:]))
	}
	folder, err := os.MkdirTemp("", "flock-test-*")
	if err != nil {
		panic(err)
	}
	flockBinary, standIns = filepath.Join(folder, "flock-render"), folder
	if out, err := exec.Command("go", "build", "-o", flockBinary, ".").CombinedOutput(); err != nil {
		panic(string(out))
	}
	self, _ := os.Executable()
	for name := range acts {
		if err := os.Link(self, filepath.Join(folder, name)); err != nil {
			data, _ := os.ReadFile(self)
			if err := os.WriteFile(filepath.Join(folder, name), data, 0o755); err != nil {
				panic(err)
			}
		}
	}
	code := m.Run()
	os.RemoveAll(folder)
	os.Exit(code)
}

func paint(path string) {
	var data bytes.Buffer
	switch filepath.Ext(path) {
	case ".png":
		_ = png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	case ".exr":
		data.WriteString("\x76\x2f\x31\x01picture")
	case ".tif":
		data.WriteString("II*\x00picture")
	default:
		data.WriteString("picture " + path)
	}
	if err := os.WriteFile(path, data.Bytes(), 0o644); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}

// take reads flags with a fixed number of values and gives back the rest.
func take(args []string, counts map[string]int) (map[string][]string, []string) {
	flags, rest := map[string][]string{}, []string{}
	for i := 0; i < len(args); i++ {
		n, known := counts[args[i]]
		if !known {
			if strings.HasPrefix(args[i], "-") {
				fmt.Println("unknown argument", args[i])
				os.Exit(9)
			}
			rest = append(rest, args[i])
			continue
		}
		if i+n >= len(args) {
			fmt.Println("missing value for", args[i])
			os.Exit(9)
		}
		flags[args[i]] = args[i+1 : i+1+n]
		i += n
	}
	return flags, rest
}

func one(flags map[string][]string, key string) string {
	if len(flags[key]) == 0 {
		fmt.Println("needs", key)
		os.Exit(9)
	}
	return flags[key][0]
}

func number(text string) int {
	n, err := strconv.Atoi(text)
	if err != nil {
		fmt.Println("not a number:", text)
		os.Exit(9)
	}
	return n
}

// each paints every frame, unless the project's text says that one breaks.
func each(project string, first, last int, name func(int) string) int {
	text, err := os.ReadFile(project)
	if err != nil {
		fmt.Println("no project:", err)
		return 3
	}
	if strings.Contains(string(text), "needs texture") {
		if _, err := os.Stat(filepath.Join(filepath.Dir(project), "tex", "wood.txt")); err != nil {
			fmt.Println("missing texture")
			return 4
		}
	}
	for frame := first; frame <= last; frame++ {
		if strings.Contains(string(text), fmt.Sprintf("breaks at %d.", frame)) {
			fmt.Println("this frame can't be rendered")
			return 5
		}
		if strings.Contains(string(text), "sleeps") {
			// After Effects leaves its render engine without a parent, in a
			// group of its own.
			_ = exec.Command("perl", "-e", "use POSIX; exit if fork; setsid; close STDOUT; close STDERR; sleep 47", "47.5-apart", name(frame)).Run()
			child := exec.Command("sleep", "47.5")
			_ = child.Run()
		}
		paint(name(frame))
	}
	return 0
}

func pad(frame int) string { return fmt.Sprintf("%04d", frame) }

var acts = map[string]func([]string) int{
	"blender": func(args []string) int {
		if slices.Equal(args, []string{"--version"}) {
			fmt.Println("Blender 4.5.14 LTS")
			return 0
		}
		f, rest := take(args, map[string]int{"-b": 0, "--disable-autoexec": 0, "-S": 1, "-E": 1, "-o": 1, "-F": 1, "-x": 1, "-s": 1, "-e": 1, "-j": 1, "-a": 0})
		ext := map[string]string{"PNG": "png", "OPEN_EXR": "exr", "JPEG": "jpg", "TIFF": "tif"}[one(f, "-F")]
		return each(rest[0], number(one(f, "-s")), number(one(f, "-e")), func(n int) string {
			return strings.Replace(one(f, "-o"), "####", pad(n), 1) + "." + ext
		})
	},
	"aerender": func(args []string) int {
		if slices.Equal(args, []string{"-version"}) {
			fmt.Println("aerender version 24.3x50")
			return 0
		}
		f, _ := take(args, map[string]int{"-project": 1, "-comp": 1, "-RStemplate": 1, "-OMtemplate": 1, "-s": 1, "-e": 1, "-output": 1})
		if one(f, "-comp") != "Main Comp" || one(f, "-OMtemplate") == "" {
			return 9
		}
		return each(one(f, "-project"), number(one(f, "-s")), number(one(f, "-e")), func(n int) string {
			return strings.Replace(one(f, "-output"), "[####]", pad(n), 1)
		})
	},
	"Commandline": func(args []string) int {
		f, _ := take(args, map[string]int{"-nogui": 0, "-render": 1, "-take": 1, "-frame": 3, "-oimage": 1, "-oformat": 1})
		return each(one(f, "-render"), number(f["-frame"][0]), number(f["-frame"][1]), func(n int) string {
			return one(f, "-oimage") + pad(n) + "." + strings.ToLower(one(f, "-oformat"))
		})
	},
	"Render": func(args []string) int {
		f, rest := take(args, map[string]int{"-r": 1, "-proj": 1, "-cam": 1, "-s": 1, "-e": 1, "-b": 1, "-pad": 1, "-fnc": 1, "-rd": 1, "-im": 1, "-of": 1})
		if f["-proj"] != nil {
			if _, err := os.Stat(filepath.Join(one(f, "-proj"), "workspace.mel")); err != nil {
				return 9
			}
		}
		return each(rest[0], number(one(f, "-s")), number(one(f, "-e")), func(n int) string {
			return filepath.Join(one(f, "-rd"), one(f, "-im")+"."+pad(n)+"."+one(f, "-of"))
		})
	},
	"hrender": func(args []string) int {
		f, rest := take(args, map[string]int{"-e": 0, "-f": 2, "-d": 1, "-o": 1})
		return each(rest[0], number(f["-f"][0]), number(f["-f"][1]), func(n int) string {
			return strings.Replace(one(f, "-o"), "$F4", pad(n), 1)
		})
	},
	"husk": func(args []string) int {
		if slices.Equal(args, []string{"--version"}) {
			fmt.Println("husk 21.0.440")
			return 0
		}
		f, _ := take(args, map[string]int{"--frame": 1, "--frame-count": 1, "--renderer": 1, "--camera": 1, "--settings": 1, "--output": 1, "--usd-input": 1})
		first := number(one(f, "--frame"))
		return each(one(f, "--usd-input"), first, first+number(one(f, "--frame-count"))-1, func(n int) string {
			return strings.Replace(one(f, "--output"), "$F4", pad(n), 1)
		})
	},
	"nuke": func(args []string) int {
		if slices.Equal(args, []string{"--version"}) {
			fmt.Println("15.1v3")
			return 0
		}
		if len(args) != 7 || args[0] != "-t" {
			return 9
		}
		if script, err := os.ReadFile(args[1]); err != nil || !strings.Contains(string(script), "nuke.execute(") {
			return 9
		}
		return each(args[2], number(args[5]), number(args[6]), func(n int) string { return fmt.Sprintf(args[4], n) })
	},
	"NatronRenderer": func(args []string) int {
		if len(args) != 5 || args[0] != "-w" {
			return 9
		}
		a, b, _ := strings.Cut(args[3], "-")
		return each(args[4], number(a), number(b), func(n int) string { return strings.Replace(args[2], "####", pad(n), 1) })
	},
	"vray": func(args []string) int {
		if slices.Equal(args, []string{"-version"}) {
			fmt.Println("V-Ray 7.00.02")
			return 0
		}
		set := map[string]string{}
		for _, arg := range args {
			key, value, _ := strings.Cut(arg, "=")
			set[key] = value
		}
		if set["-display"] != "0" {
			return 9
		}
		a, b, _ := strings.Cut(set["-frames"], "-")
		ext := filepath.Ext(set["-imgFile"])
		return each(set["-sceneFile"], number(a), number(b), func(n int) string {
			return strings.TrimSuffix(set["-imgFile"], ext) + "." + pad(n) + ext
		})
	},
	"kick": func(args []string) int {
		if slices.Equal(args, []string{"-av"}) {
			fmt.Println("Arnold 7.4.2.0")
			return 0
		}
		f, _ := take(args, map[string]int{"-i": 1, "-o": 1, "-dw": 0, "-dp": 0, "-nostdin": 0, "-c": 1})
		return each(one(f, "-i"), 1, 1, func(int) string { return one(f, "-o") })
	},
	"redshiftCmdLine": func(args []string) int {
		f, rest := take(args, map[string]int{"-oip": 1})
		if code := each(rest[0], 1, 1, func(int) string { return filepath.Join(one(f, "-oip"), "beauty.exr") }); code != 0 {
			return code
		}
		paint(filepath.Join(one(f, "-oip"), "depth.exr")) // a second pass
		return 0
	},
	"mitsuba": func(args []string) int {
		f, rest := take(args, map[string]int{"-m": 1, "-o": 1})
		return each(rest[0], 1, 1, func(int) string { return one(f, "-o") })
	},
	"povray": func(args []string) int {
		if slices.Equal(args, []string{"--version"}) {
			fmt.Fprintln(os.Stderr, "POV-Ray 3.7.0.10")
			return 0
		}
		find := func(key string) string {
			for _, arg := range args {
				if value, ok := strings.CutPrefix(arg, key); ok {
					return value
				}
			}
			fmt.Println("needs", key)
			os.Exit(9)
			return ""
		}
		if find("+KFI") != "3" || find("+KFF") != "9" {
			return 9
		}
		ext := filepath.Ext(find("+O"))
		return each(find("+I"), number(find("+SF")), number(find("+EF")), func(n int) string {
			return strings.TrimSuffix(find("+O"), ext) + strconv.Itoa(n) + ext
		})
	},
	"luxcoreconsole": func(args []string) int {
		f, _ := take(args, map[string]int{"-D": 2, "-o": 1})
		return each(one(f, "-o"), 1, 1, func(int) string { return f["-D"][1] })
	},
	"FusionRenderNode": func(args []string) int {
		f, rest := take(args, map[string]int{"-render": 0, "-start": 1, "-end": 1, "-quit": 0})
		return each(rest[0], number(one(f, "-start")), number(one(f, "-end")), func(n int) string {
			return filepath.Join(filepath.Dir(rest[0]), "saver"+pad(n)+".png")
		})
	},
	"UnrealEditor-Cmd": func(args []string) int {
		if args[1] != "Stage" || args[2] != "-game" || !slices.Contains(args, "-MoviePipelineConfig=/Game/Q.Q") {
			return 9
		}
		return each(args[0], 1, 1, func(int) string { return filepath.Join(filepath.Dir(args[0]), "unreal.png") })
	},
	"ssh": func(args []string) int {
		// Stands in for the other computer: a host called "gone" doesn't answer.
		if args[len(args)-2] == "gone" {
			fmt.Fprintln(os.Stderr, "ssh: connect to host gone port 22: Operation timed out")
			return 255
		}
		cmd := exec.Command("sh", "-c", args[len(args)-1])
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if cmd.Run() != nil {
			return 1
		}
		return 0
	},
}

func flock(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(flockBinary, args...)
	cmd.Env = append(os.Environ(), "PATH="+standIns+":/usr/bin:/bin", "FLOCK_RENDERERS="+filepath.Join(t.TempDir(), "none.json"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func project(t *testing.T, name, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "my project {1}", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func pictures(t *testing.T, folder string) []string {
	t.Helper()
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	var list []string
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".") {
			list = append(list, entry.Name())
		} else if strings.HasPrefix(entry.Name(), ".flock-new") {
			t.Errorf("left behind: %s", entry.Name())
		}
	}
	return list
}

func expect(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

func series(ext string, first, last int) (list []string) {
	for n := first; n <= last; n++ {
		list = append(list, frameName(n, ext))
	}
	return list
}

func TestEveryRenderer(t *testing.T) {
	for _, c := range []struct {
		file, ext string
		more      []string
	}{
		{"a.blend", ".png", nil},
		{"a.blend", ".exr", []string{"--format", "exr", "--set", "scene=Shot 2", "--set", "engine=CYCLES", "--chunk", "4"}},
		{"a.aep", ".tif", []string{"--set", "comp=Main Comp"}},
		{"a.aepx", ".png", []string{"--format", "png", "--set", "comp=Main Comp", "--set", "module=My PNG", "--set", "settings=Best Settings"}},
		{"a.c4d", ".png", []string{"--set", "take=Take 1"}},
		{"a.ma", ".exr", []string{"--format", "exr", "--set", "engine=arnold", "--set", "camera=cam1"}},
		{"a.hip", ".exr", []string{"--set", "node=/out/karma1"}},
		{"a.usd", ".exr", []string{"--set", "camera=/cam"}},
		{"a.nk", ".exr", nil},
		{"a.ntp", ".png", []string{"--set", "node=Write1"}},
		{"a.vrscene", ".exr", nil},
		{"a.pov", ".png", []string{"--set", "width=640"}},
	} {
		t.Run(c.file+c.ext, func(t *testing.T) {
			t.Parallel()
			path, out := project(t, c.file, "scene"), filepath.Join(t.TempDir(), "frames")
			if text, err := flock(t, append([]string{"render", "--project", path, "--output", out, "--frames", "3:9"}, c.more...)...); err != nil {
				t.Fatal(err, text)
			}
			expect(t, pictures(t, out), series(c.ext, 3, 9))
		})
	}
}

func TestOneFilePerFrame(t *testing.T) {
	for _, c := range []struct{ ext, saved string }{{"ass", ".exr"}, {"xml", ".exr"}, {"cfg", ".png"}} {
		t.Run(c.ext, func(t *testing.T) {
			t.Parallel()
			path := project(t, "shot.0002."+c.ext, "scene")
			for _, n := range []string{"3", "4"} {
				if err := os.WriteFile(filepath.Join(filepath.Dir(path), "shot.000"+n+"."+c.ext), []byte("scene"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			out := t.TempDir()
			if text, err := flock(t, "render", "--project", path, "--output", out, "--frames", "2:4", "--ssh", "mini"); err != nil {
				t.Fatal(err, text)
			}
			expect(t, pictures(t, out), series(c.saved, 2, 4))
			one := t.TempDir()
			if text, err := flock(t, "render", "--project", path, "--output", one); err != nil {
				t.Fatal(err, text)
			}
			expect(t, pictures(t, one), series(c.saved, 2, 2))
			if text, err := flock(t, "render", "--project", path, "--output", t.TempDir(), "--frames", "2:5"); err == nil || !strings.Contains(text, "for frame 5") {
				t.Fatal("a missing scene wasn't noticed:", text)
			}
		})
	}
}

func TestSeveralPassesKeepTheirNames(t *testing.T) {
	out := t.TempDir()
	args := []string{"render", "--project", project(t, "a.rs", "scene"), "--output", out}
	if text, err := flock(t, args...); err != nil {
		t.Fatal(err, text)
	}
	expect(t, pictures(t, out), []string{"beauty_0001.exr", "depth_0001.exr"})
	if text, err := flock(t, append(args, "--resume")...); err != nil || !strings.Contains(text, "0 frames to render, 1 already there") {
		t.Fatal(err, text)
	}
	if text, err := flock(t, args...); err == nil || !strings.Contains(text, "already in the folder") {
		t.Fatal("rendered over finished frames:", text)
	}
}

func TestProjectsThatSaveThemselves(t *testing.T) {
	path := project(t, "a.comp", "scene")
	if text, err := flock(t, "render", "--project", path, "--output", t.TempDir(), "--frames", "1:3"); err != nil {
		t.Fatal(err, text)
	}
	expect(t, pictures(t, filepath.Dir(path)), []string{"a.comp", "saver0001.png", "saver0002.png", "saver0003.png"})
	if _, err := flock(t, "render", "--project", path, "--output", t.TempDir(), "--ssh", "mini"); err == nil {
		t.Fatal("sent a project away that saves for itself")
	}
	if text, err := flock(t, "render", "--project", project(t, "a.uproject", "scene"), "--output", t.TempDir(), "--set", "map=Stage", "--set", "config=/Game/Q.Q"); err != nil {
		t.Fatal(err, text)
	}
}

func TestOtherComputers(t *testing.T) {
	path := project(t, "a.c4d", "needs texture")
	folder := filepath.Dir(path)
	if err := os.Mkdir(filepath.Join(folder, "tex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "tex", "wood.txt"), []byte("wood"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The output lies inside the folder that is sent.
	out := filepath.Join(folder, "frames")
	args := []string{"render", "--project", path, "--frames", "0:7", "--chunk", "2", "--ssh", "mini,gone", "--no-local"}
	text, err := flock(t, append(args, "--output", out, "--folder", folder)...)
	if err != nil {
		t.Fatal(err, text)
	}
	expect(t, pictures(t, out), series(".png", 0, 7))
	if !strings.Contains(text, "gone can't help") {
		t.Fatal("said nothing about the computer that is off:", text)
	}
	if text, err := flock(t, append(args, "--output", t.TempDir())...); err == nil || !strings.Contains(text, "missing texture") {
		t.Fatal("rendered without the texture:", text)
	}
	if text, err := flock(t, append(args, "--output", t.TempDir(), "--folder", t.TempDir())...); err == nil || !strings.Contains(text, "isn't inside") {
		t.Fatal("took a folder without the project:", text)
	}
}

func TestOneBadFrameAndResume(t *testing.T) {
	path, out := project(t, "a.nk", "breaks at 5."), t.TempDir()
	args := []string{"render", "--project", path, "--output", out, "--frames", "1:9"}
	text, err := flock(t, args...)
	if err == nil || !strings.Contains(text, "1 of 9 frames are missing") || !strings.Contains(text, "can't be rendered") {
		t.Fatal(err, text)
	}
	expect(t, pictures(t, out), append(series(".exr", 1, 4), series(".exr", 6, 9)...))
	if text, err := flock(t, args...); err == nil || !strings.Contains(text, "--resume") {
		t.Fatal("rendered over finished frames:", text)
	}
	// A longer range may go on in the same folder.
	args[len(args)-1] = "6:12"
	if text, err := flock(t, append(args, "--resume")...); err != nil || !strings.Contains(text, "3 frames to render, 4 already there") {
		t.Fatal(err, text)
	}
	if err := os.WriteFile(filepath.Join(out, "frame_0002.exr"), []byte("no"), 0o644); err != nil {
		t.Fatal(err)
	}
	args[len(args)-1] = "1:3"
	if text, err := flock(t, append(args, "--resume")...); err == nil || !strings.Contains(text, "damaged") {
		t.Fatal("trusted a damaged frame:", text)
	}
	if err := os.WriteFile(path, []byte("another scene"), 0o644); err != nil {
		t.Fatal(err)
	}
	if text, err := flock(t, append(args, "--resume")...); err == nil || !strings.Contains(text, "different render") {
		t.Fatal("mixed two versions of the project:", text)
	}
}

func leftovers(t *testing.T) []string {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "flock-*"))
	if err != nil {
		t.Fatal(err)
	}
	return left
}

func TestStoppingLeavesNothingRunning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip()
	}
	path := project(t, "a.blend", "sleeps")
	t.Setenv("TMPDIR", t.TempDir())
	for _, sign := range []os.Signal{syscall.SIGINT, syscall.SIGKILL} {
		cmd := exec.Command(flockBinary, "render", "--project", path, "--output", t.TempDir())
		cmd.Env = append(os.Environ(), "PATH="+standIns+":/usr/bin:/bin")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		running := func() bool { return exec.Command("pgrep", "-f", "^sleep 47.5$|^[^ ]*perl[^ ]* .*47.5-apart").Run() == nil }
		wait := func(want bool) {
			t.Helper()
			for i := 0; i < 100 && running() != want; i++ {
				time.Sleep(100 * time.Millisecond)
			}
			if running() != want {
				t.Fatalf("after %v: renderer running is %v, want %v", sign, !want, want)
			}
		}
		wait(true)
		_ = cmd.Process.Signal(sign)
		_ = cmd.Wait()
		wait(false)
		for i := 0; i < 50 && len(leftovers(t)) > 0; i++ {
			time.Sleep(100 * time.Millisecond)
		}
		if left := leftovers(t); len(left) > 0 {
			t.Fatalf("after %v: left behind %v", sign, left)
		}
	}
	text, err := flock(t, "render", "--project", path, "--output", t.TempDir(), "--frame-timeout", "1s")
	if err == nil || !strings.Contains(text, "longer than the time limit") {
		t.Fatal(err, text)
	}
}

func TestQuestionsBeforeRendering(t *testing.T) {
	for _, c := range []struct {
		file, want string
		more       []string
	}{
		{"a.aep", "needs Composition", nil},
		{"a.aep", "needs Output module", []string{"--set", "comp=Main Comp", "--format", "png"}},
		{"a.hip", "needs Render node", nil},
		{"a.blend", "no option called comp", []string{"--set", "comp=x"}},
		{"a.blend", "start with a dash", []string{"--set", "scene=--python"}},
		{"a.blend", "can save", []string{"--format", "gif"}},
		{"a.blend", "SSH name", []string{"--ssh", "-oProxyCommand=x"}},
		{"a.blend", "frames must be", []string{"--frames", "5:2"}},
		{"a.prproj", "no renderer opens .prproj", nil},
		{"a.max", "isn't installed here", nil},
		{"a.blend", "doesn't open", []string{"--renderer", "maya"}},
	} {
		text, err := flock(t, append([]string{"render", "--project", project(t, c.file, "x"), "--output", t.TempDir()}, c.more...)...)
		if err == nil || !strings.Contains(text, c.want) {
			t.Errorf("%s %v: want %q, got %q", c.file, c.more, c.want, text)
		}
	}
}

func TestOwnRenderer(t *testing.T) {
	own := filepath.Join(t.TempDir(), "renderers.json")
	text := `[{"id":"mine","name":"Mine","files":["mine"],"kind":"range","chunk":3,"formats":["png"],"command":["Commandline"],
	 "args":[["-render","{project}","-frame","{first}","{last}","1","-oimage","{stem}","-oformat","{ext}"]]}]`
	if err := os.WriteFile(own, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	cmd := exec.Command(flockBinary, "render", "--project", project(t, "a.mine", "x"), "--output", out, "--frames", "1:4", "--local-workers", "2")
	cmd.Env = append(os.Environ(), "PATH="+standIns+":/usr/bin:/bin", "FLOCK_RENDERERS="+own)
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(data))
	}
	expect(t, pictures(t, out), series(".png", 1, 4))
}

func TestInfo(t *testing.T) {
	nk := "Root {\n first_frame 1001\n last_frame 1048\n}\nRead {\n name Read1\n}\nWrite {\n file /x/a.exr\n name Final\n}\nWrite {\n name Proxy\n}\n"
	ma := "select -ne :defaultRenderGlobals;\n\tsetAttr \".fs\" 10;\n\tsetAttr -k on \".ef\" 34.6;\n"
	for _, c := range []struct{ file, text, want string }{
		{"a.nk", nk, `{"renderer":"nuke","first":1001,"last":1048,"choices":{"node":["Final","Proxy"]}}`},
		{"a.ma", ma, `{"renderer":"maya","first":10,"last":35}`},
		{"shot.0007.ass", "", `{"renderer":"arnold","first":7,"last":7}`},
		{"a.aep", "", `{"renderer":"aftereffects"}`},
	} {
		text, err := flock(t, "info", "--project", project(t, c.file, c.text))
		if err != nil || strings.TrimSpace(text) != c.want {
			t.Errorf("%s: %v %s", c.file, err, text)
		}
	}
}

func TestEventsForTheApp(t *testing.T) {
	text, err := flock(t, "render", "--json", "--project", project(t, "a.blend", "x"), "--output", t.TempDir(), "--frames", "1:2")
	if err != nil {
		t.Fatal(err, text)
	}
	var kinds []string
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		var e event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err, line)
		}
		kinds = append(kinds, e.Event)
	}
	expect(t, kinds, []string{"job", "ready", "started", "saved", "started", "saved"})
	if text, err := flock(t, "check", "--renderer", "blender", "--ssh", "mini"); err != nil || !strings.Contains(text, "mini is ready with Blender 4.5.14") {
		t.Fatal(err, text)
	}
}

func TestUnpackingStaysInItsFolder(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(folder, "in"), 0o755); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(folder, "a.tar")
	if err := packFiles(filepath.Join(folder, "in"), []string{"../x"}, archive); err != nil {
		t.Fatal(err)
	}
	if err := unpackFiles(archive, filepath.Join(folder, "in")); err == nil {
		t.Fatal("a project wrote outside its folder")
	}
}

func TestDefinitions(t *testing.T) {
	names := regexp.MustCompile(`^[a-z]+$`)
	values := map[string]string{"project": "p", "out": "o", "stem": "s", "first": "1", "last": "2", "count": "2", "jobfirst": "1", "joblast": "2", "ext": "png", "format": "PNG", "workspace": "", "script": "x"}
	for _, r := range builtin {
		if err := r.check(); err != nil {
			t.Error(err)
		}
		if _, err := r.arguments(values); err != nil {
			t.Error(err)
		}
		for _, o := range r.Options {
			if !names.MatchString(o.Key) || values[o.Key] != "" || !r.uses(o.Key) && !r.uses(o.Key+"?") {
				t.Errorf("%s: option %s", r.ID, o.Key)
			}
		}
	}
}

func TestLaunchesFitTheirWorker(t *testing.T) {
	w := &worker{size: 1}
	w.learn(1, 6)
	if w.size != 4 {
		t.Fatalf("a quick frame should lead to 4, not %d", w.size)
	}
	w.learn(4, 8)
	if w.size != 15 {
		t.Fatalf("want 15 frames for half a minute, not %d", w.size)
	}
	mine, rest := w.share(chunk{first: 10, last: 40}, 31, 1)
	if mine.first != 10 || mine.last != 24 || rest.first != 25 || rest.last != 40 {
		t.Fatalf("wrong shares: %v and %v", mine, rest)
	}
	if mine, _ = w.share(chunk{first: 1, last: 6}, 6, 3); mine.frames() != 1 {
		t.Fatalf("the last frames should be shared, not %v", mine)
	}
	if mine, rest = w.share(chunk{first: 7, last: 7}, 1, 1); mine.frames() != 1 || rest.frames() != 0 {
		t.Fatalf("one frame stays one: %v and %v", mine, rest)
	}
	// After Effects on a Mac with many fonts: 225 seconds, nearly all of them
	// before the first frame.
	w.span = 1
	w.learn(6, 225)
	if w.size != 24 {
		t.Fatalf("a slow start calls for more frames, not %d", w.size)
	}
	if w.learn(1, 220); w.size != 24 {
		t.Fatalf("a leftover frame changed the size to %d", w.size)
	}
	w.span = 3700
	w.learn(15, 4000)
	if w.size != 1 {
		t.Fatalf("slow frames go one by one, not %d", w.size)
	}
	fixed := &worker{}
	fixed.learn(3, 1)
	if mine, rest = fixed.share(chunk{first: 1, last: 9}, 9, 2); mine.frames() != 9 || rest.frames() != 0 {
		t.Fatal("a chosen --chunk is kept")
	}
}
