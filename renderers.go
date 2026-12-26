package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// How a renderer takes its work.
const (
	kindRange   = "range"   // renders frames first to last of one project
	kindStill   = "still"   // renders one scene file into one picture
	kindProject = "project" // renders to wherever the project itself says
)

// A renderer is everything Flock knows about one program. People can add
// their own in renderers.json, with the same fields.
type renderer struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Files []string `json:"files"` // extensions of its project files
	Kind  string   `json:"kind"`
	// Each group is left out when it names an option that has no value.
	Args    [][]string        `json:"args"`
	Options []option          `json:"options,omitempty"`
	Formats []string          `json:"formats,omitempty"` // the first is the default
	Codes   map[string]string `json:"codes,omitempty"`   // the program's own name for a format
	Chunk   int               `json:"chunk,omitempty"`   // frames per launch
	Command []string          `json:"command,omitempty"` // names to look for on PATH
	// Where it is usually installed: patterns for darwin, windows and linux.
	Places  map[string][]string `json:"places,omitempty"`
	Version []string            `json:"version,omitempty"` // arguments that print the version
	Script  string              `json:"script,omitempty"`  // saved to a file and passed as {script}
	Note    string              `json:"note,omitempty"`
}

type option struct {
	Key      string            `json:"key"`
	Label    string            `json:"label"`
	Required bool              `json:"required,omitempty"`
	Hint     string            `json:"hint,omitempty"`
	Defaults map[string]string `json:"defaults,omitempty"` // by format; "" is for any
}

const nukeScript = `import nuke, sys
project, node, output, first, last = sys.argv[1:6]
nuke.scriptOpen(project)
if node:
    write = nuke.toNode(node)
else:
    found = [n for n in nuke.allNodes("Write") if not n["disable"].value()]
    if len(found) != 1:
        sys.exit("Name the Write node to render: " + ", ".join(n.name() for n in found))
    write = found[0]
if write is None:
    sys.exit("There is no node called " + node)
write["file"].setValue(output.replace("\\", "/"))
nuke.execute(write, int(first), int(last), 1)
`

var builtin = []renderer{
	{
		ID: "blender", Name: "Blender", Files: []string{"blend"}, Kind: kindRange, Chunk: 1,
		Args: [][]string{{"-b", "--disable-autoexec", "{project}"}, {"-S", "{scene}"}, {"-E", "{engine}"},
			{"-o", "{stem}####", "-F", "{format}", "-x", "1", "-s", "{first}", "-e", "{last}", "-j", "1", "-a"}},
		Options: []option{{Key: "scene", Label: "Scene", Hint: "The saved scene"}, {Key: "engine", Label: "Engine", Hint: "The project's engine"}},
		Formats: []string{"png", "exr", "jpg", "tif"},
		Codes:   map[string]string{"png": "PNG", "exr": "OPEN_EXR", "jpg": "JPEG", "tif": "TIFF"},
		Command: []string{"blender"}, Version: []string{"--version"},
		Places: map[string][]string{
			"darwin":  {"/Applications/Blender.app/Contents/MacOS/Blender", "/Applications/Blender*.app/Contents/MacOS/Blender"},
			"windows": {`C:\Program Files\Blender Foundation\Blender*\blender.exe`},
		},
	},
	{
		ID: "aftereffects", Name: "After Effects", Files: []string{"aep", "aepx"}, Kind: kindRange, Chunk: 10,
		Args: [][]string{{"-project", "{project}", "-comp", "{comp}"}, {"-RStemplate", "{settings}"},
			{"-OMtemplate", "{module}", "-s", "{first}", "-e", "{last}", "-output", "{stem}[####].{ext}"}},
		Options: []option{
			{Key: "comp", Label: "Composition", Required: true, Hint: "Its exact name"},
			{Key: "module", Label: "Output module", Required: true, Hint: "A template for this format",
				Defaults: map[string]string{"tif": "TIFF Sequence with Alpha", "psd": "Multi-Machine Sequence"}},
			{Key: "settings", Label: "Render settings", Hint: "The project's settings"},
		},
		Formats: []string{"tif", "psd", "png", "exr", "jpg"},
		Command: []string{"aerender"}, Version: []string{"-version"},
		Places: map[string][]string{
			"darwin":  {"/Applications/Adobe After Effects*/aerender"},
			"windows": {`C:\Program Files\Adobe\Adobe After Effects*\Support Files\aerender.exe`},
		},
	},
	{
		ID: "cinema4d", Name: "Cinema 4D", Files: []string{"c4d"}, Kind: kindRange, Chunk: 5,
		Args: [][]string{{"-nogui", "-render", "{project}"}, {"-take", "{take}"},
			{"-frame", "{first}", "{last}", "1", "-oimage", "{stem}", "-oformat", "{format}"}},
		Options: []option{{Key: "take", Label: "Take", Hint: "The current take"}},
		Formats: []string{"png", "exr", "jpg", "tif"},
		Codes:   map[string]string{"png": "PNG", "exr": "EXR", "jpg": "JPG", "tif": "TIFF"},
		Command: []string{"Commandline"},
		Places: map[string][]string{
			"darwin":  {"/Applications/Maxon Cinema 4D*/Commandline.app/Contents/MacOS/Commandline", "/Applications/MAXON/Cinema 4D*/Commandline.app/Contents/MacOS/Commandline"},
			"windows": {`C:\Program Files\Maxon Cinema 4D*\Commandline.exe`},
		},
	},
	{
		ID: "maya", Name: "Maya", Files: []string{"ma", "mb"}, Kind: kindRange, Chunk: 5,
		Args: [][]string{{"-r", "{engine}"}, {"-proj", "{workspace}"}, {"-cam", "{camera}"},
			{"-s", "{first}", "-e", "{last}", "-b", "1", "-pad", "4", "-fnc", "3", "-rd", "{out}", "-im", "frame", "-of", "{ext}", "{project}"}},
		Options: []option{
			{Key: "engine", Label: "Renderer", Hint: "file, arnold, redshift, vray…", Defaults: map[string]string{"": "file"}},
			{Key: "camera", Label: "Camera", Hint: "The scene's camera"},
		},
		Formats: []string{"png", "exr", "jpg", "tif"},
		Command: []string{"Render"},
		Places: map[string][]string{
			"darwin":  {"/Applications/Autodesk/maya*/Maya.app/Contents/bin/Render"},
			"windows": {`C:\Program Files\Autodesk\Maya*\bin\Render.exe`},
			"linux":   {"/usr/autodesk/maya*/bin/Render"},
		},
	},
	{
		ID: "3dsmax", Name: "3ds Max", Files: []string{"max"}, Kind: kindRange, Chunk: 5,
		Args:    [][]string{{"-outputName:{stem}.{ext}", "-frames:{first}-{last}"}, {"-camera:{camera}"}, {"{project}"}},
		Options: []option{{Key: "camera", Label: "Camera", Hint: "The active view"}},
		Formats: []string{"png", "exr", "jpg", "tif"}, Command: []string{"3dsmaxcmd"},
		Places: map[string][]string{"windows": {`C:\Program Files\Autodesk\3ds Max*\3dsmaxcmd.exe`}},
		Note:   "Runs on Windows only.",
	},
	{
		ID: "houdini", Name: "Houdini", Files: []string{"hip", "hipnc", "hiplc"}, Kind: kindRange, Chunk: 5,
		Args:    [][]string{{"-e", "-f", "{first}", "{last}", "-d", "{node}", "-o", "{stem}$F4.{ext}", "{project}"}},
		Options: []option{{Key: "node", Label: "Render node", Required: true, Hint: "/out/karma1"}},
		Formats: []string{"exr", "png", "jpg", "tif"}, Command: []string{"hrender"},
		Places: map[string][]string{
			"darwin":  {"/Applications/Houdini/Houdini*/Frameworks/Houdini.framework/Versions/Current/Resources/bin/hrender"},
			"windows": {`C:\Program Files\Side Effects Software\Houdini*\bin\hrender.exe`},
			"linux":   {"/opt/hfs*/bin/hrender"},
		},
	},
	{
		ID: "husk", Name: "Karma and USD", Files: []string{"usd", "usda", "usdc", "usdz"}, Kind: kindRange, Chunk: 5,
		Args: [][]string{{"--frame", "{first}", "--frame-count", "{count}"}, {"--renderer", "{engine}"}, {"--camera", "{camera}"}, {"--settings", "{settings}"},
			{"--output", "{stem}$F4.{ext}", "--usd-input", "{project}"}},
		Options: []option{
			{Key: "engine", Label: "Hydra renderer", Hint: "BRAY_HdKarma"}, {Key: "camera", Label: "Camera", Hint: "/cameras/main"},
			{Key: "settings", Label: "Render settings", Hint: "/Render/rendersettings"},
		},
		Formats: []string{"exr", "png", "jpg", "tif"}, Command: []string{"husk"}, Version: []string{"--version"},
		Places: map[string][]string{
			"darwin":  {"/Applications/Houdini/Houdini*/Frameworks/Houdini.framework/Versions/Current/Resources/bin/husk"},
			"windows": {`C:\Program Files\Side Effects Software\Houdini*\bin\husk.exe`},
			"linux":   {"/opt/hfs*/bin/husk"},
		},
	},
	{
		ID: "nuke", Name: "Nuke", Files: []string{"nk", "nknc"}, Kind: kindRange, Chunk: 10, Script: nukeScript,
		Args:    [][]string{{"-t", "{script}", "{project}", "{node?}", "{stem}%04d.{ext}", "{first}", "{last}"}},
		Options: []option{{Key: "node", Label: "Write node", Hint: "The only Write node"}},
		Formats: []string{"exr", "png", "jpg", "tif", "dpx"}, Command: []string{"nuke", "Nuke"}, Version: []string{"--version"},
		Places: map[string][]string{
			"darwin":  {"/Applications/Nuke*/Nuke*.app/Contents/MacOS/Nuke*"},
			"windows": {`C:\Program Files\Nuke*\Nuke*.exe`},
			"linux":   {"/usr/local/Nuke*/Nuke[0-9]*"},
		},
	},
	{
		ID: "natron", Name: "Natron", Files: []string{"ntp"}, Kind: kindRange, Chunk: 10,
		Args:    [][]string{{"-w", "{node}", "{stem}####.{ext}", "{first}-{last}", "{project}"}},
		Options: []option{{Key: "node", Label: "Write node", Required: true, Hint: "Write1"}},
		Formats: []string{"png", "exr", "jpg", "tif"}, Command: []string{"NatronRenderer"},
		Places: map[string][]string{
			"darwin":  {"/Applications/Natron*.app/Contents/MacOS/NatronRenderer"},
			"windows": {`C:\Program Files\INRIA\Natron*\bin\NatronRenderer.exe`, `C:\Program Files\Natron*\bin\NatronRenderer.exe`},
		},
	},
	{
		ID: "vray", Name: "V-Ray Standalone", Files: []string{"vrscene"}, Kind: kindRange, Chunk: 5,
		Args:    [][]string{{"-sceneFile={project}", "-imgFile={stem}.{ext}", "-frames={first}-{last}", "-display=0", "-autoClose=1"}, {"-camera={camera}"}},
		Options: []option{{Key: "camera", Label: "Camera", Hint: "The scene's camera"}},
		Formats: []string{"exr", "png", "jpg", "tif"}, Command: []string{"vray"}, Version: []string{"-version"},
		Places: map[string][]string{
			"darwin":  {"/Applications/ChaosGroup/V-Ray/*/bin/vray*", "/Applications/Autodesk/maya*/vray/bin/vray.bin"},
			"windows": {`C:\Program Files\Chaos Group\V-Ray\*\bin\vray.exe`, `C:\Program Files\Chaos\V-Ray\*\bin\vray.exe`},
		},
	},
	{
		ID: "arnold", Name: "Arnold", Files: []string{"ass"}, Kind: kindStill,
		Args:    [][]string{{"-i", "{project}", "-o", "{stem}.{ext}", "-dw", "-dp", "-nostdin"}, {"-c", "{camera}"}},
		Options: []option{{Key: "camera", Label: "Camera", Hint: "The scene's camera"}},
		Formats: []string{"exr", "png", "jpg", "tif"}, Command: []string{"kick"}, Version: []string{"-av"},
		Places: map[string][]string{
			"darwin":  {"/Applications/Autodesk/Arnold/mtoa/*/bin/kick", "/Applications/solidangle/mtoa/*/bin/kick"},
			"windows": {`C:\Program Files\Autodesk\Arnold\maya*\bin\kick.exe`},
		},
		Note: "One .ass file per frame.",
	},
	{
		ID: "redshift", Name: "Redshift", Files: []string{"rs"}, Kind: kindStill,
		Args: [][]string{{"{project}", "-oip", "{out}"}}, Command: []string{"redshiftCmdLine"},
		Places: map[string][]string{
			"darwin":  {"/Applications/redshift/bin/redshiftCmdLine"},
			"windows": {`C:\ProgramData\Redshift\bin\redshiftCmdLine.exe`},
			"linux":   {"/usr/redshift/bin/redshiftCmdLine"},
		},
		Note: "One .rs file per frame. Its picture format is set when you export it.",
	},
	{
		ID: "mitsuba", Name: "Mitsuba", Files: []string{"xml"}, Kind: kindStill,
		Args:    [][]string{{"-m", "{engine}"}, {"-o", "{stem}.{ext}", "{project}"}},
		Options: []option{{Key: "engine", Label: "Variant", Hint: "scalar_rgb"}},
		Formats: []string{"exr", "png"}, Command: []string{"mitsuba"},
	},
	{
		ID: "povray", Name: "POV-Ray", Files: []string{"pov"}, Kind: kindRange, Chunk: 5,
		Args: [][]string{{"+I{project}", "+O{stem}.{ext}", "+F{format}", "-D", "-P",
			"+KFI{jobfirst}", "+KFF{joblast}", "+SF{first}", "+EF{last}"}, {"+W{width}"}, {"+H{height}"}},
		Options: []option{{Key: "width", Label: "Width", Hint: "POV-Ray's own"}, {Key: "height", Label: "Height", Hint: "POV-Ray's own"}},
		Formats: []string{"png", "exr", "jpg"}, Codes: map[string]string{"png": "N", "exr": "E", "jpg": "J"},
		Command: []string{"povray"}, Version: []string{"--version"},
	},
	{
		ID: "luxcore", Name: "LuxCore", Files: []string{"cfg"}, Kind: kindStill,
		Args: [][]string{{"-D", "film.outputs.0.type", "RGB_IMAGEPIPELINE", "-D", "film.outputs.0.filename", "{stem}.{ext}"},
			{"-D", "batch.halttime", "{seconds}"}, {"-o", "{project}"}},
		Options: []option{{Key: "seconds", Label: "Seconds per frame", Hint: "The project's limit"}},
		Formats: []string{"png", "exr", "jpg"}, Command: []string{"luxcoreconsole"},
	},
	{
		ID: "fusion", Name: "Fusion Studio", Files: []string{"comp"}, Kind: kindProject,
		Args:    [][]string{{"{project}", "-render", "-start", "{first}", "-end", "{last}", "-quit"}},
		Command: []string{"FusionRenderNode"},
		Places: map[string][]string{
			"darwin":  {"/Applications/Blackmagic Fusion * Render Node/Fusion Render Node.app/Contents/MacOS/Fusion Render Node"},
			"windows": {`C:\Program Files\Blackmagic Design\Fusion Render Node *\FusionRenderNode.exe`},
			"linux":   {"/opt/BlackmagicDesign/FusionRenderNode*/FusionRenderNode"},
		},
		Note: "Saves where the Savers in the comp say.",
	},
	{
		ID: "unreal", Name: "Unreal Engine", Files: []string{"uproject"}, Kind: kindProject,
		Args: [][]string{{"{project}", "{map}", "-game"}, {"-LevelSequence={sequence}"},
			{"-MoviePipelineConfig={config}", "-windowed", "-resx=1280", "-resy=720", "-log", "-notexturestreaming", "-unattended"}},
		Options: []option{
			{Key: "map", Label: "Map", Required: true, Hint: "MyMap"},
			{Key: "config", Label: "Queue or preset", Required: true, Hint: "/Game/Cinematics/Queue.Queue"},
			{Key: "sequence", Label: "Level sequence", Hint: "/Game/Shots/Shot.Shot"},
		},
		Command: []string{"UnrealEditor-Cmd"},
		Places: map[string][]string{
			"darwin":  {"/Users/Shared/Epic Games/UE_*/Engine/Binaries/Mac/UnrealEditor-Cmd", "/Users/Shared/Epic Games/UE_*/Engine/Binaries/Mac/UnrealEditor.app/Contents/MacOS/UnrealEditor"},
			"windows": {`C:\Program Files\Epic Games\UE_*\Engine\Binaries\Win64\UnrealEditor-Cmd.exe`},
		},
		Note: "The frame range and folder come from the Movie Render Queue.",
	},
}

func customPath() string {
	if path := os.Getenv("FLOCK_RENDERERS"); path != "" {
		return path
	}
	folder, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(folder, "Flock", "renderers.json")
}

var identifier = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
var extension = regexp.MustCompile(`^[a-z0-9]{1,16}$`)

func (r renderer) check() error {
	switch {
	case !identifier.MatchString(r.ID):
		return fmt.Errorf("%q can't be a renderer's id: use small letters, digits, - and _", r.ID)
	case r.Name == "" || len(r.Files) == 0 || len(r.Args) == 0:
		return fmt.Errorf("%s needs a name, files and args", r.ID)
	case r.Kind != kindRange && r.Kind != kindStill && r.Kind != kindProject:
		return fmt.Errorf("%s: kind must be range, still or project", r.ID)
	}
	for _, ext := range append(slices.Clone(r.Files), r.Formats...) {
		if !extension.MatchString(ext) {
			return fmt.Errorf("%s: %q isn't a file extension", r.ID, ext)
		}
	}
	return nil
}

// All renderers: the built-in ones, then the user's. The user's win.
func renderers() ([]renderer, error) {
	list := slices.Clone(builtin)
	data, err := os.ReadFile(customPath())
	if errors.Is(err, os.ErrNotExist) || customPath() == "" {
		return list, nil
	}
	if err != nil {
		return nil, err
	}
	var own []renderer
	if err := json.Unmarshal(data, &own); err != nil {
		return nil, fmt.Errorf("%s: %w", customPath(), err)
	}
	for _, r := range own {
		if err := r.check(); err != nil {
			return nil, fmt.Errorf("%s: %w", customPath(), err)
		}
		if at := slices.IndexFunc(list, func(x renderer) bool { return x.ID == r.ID }); at >= 0 {
			list[at] = r
		} else {
			list = append(list, r)
		}
	}
	return list, nil
}

// pick finds a renderer by its id or, without one, by the project's extension.
func pick(id, project string) (renderer, error) {
	list, err := renderers()
	if err != nil {
		return renderer{}, err
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(project), "."))
	// Later definitions are the user's own, so they are asked first.
	for i := len(list) - 1; i >= 0; i-- {
		r := list[i]
		if id != "" && r.ID == id || id == "" && slices.Contains(r.Files, ext) {
			if project != "" && !slices.Contains(r.Files, ext) {
				return renderer{}, fmt.Errorf("%s doesn't open .%s files", r.Name, ext)
			}
			return r, nil
		}
	}
	if id != "" {
		return renderer{}, fmt.Errorf("unknown renderer: %s", id)
	}
	return renderer{}, fmt.Errorf("no renderer opens .%s files; see flock-render renderers", ext)
}

var digits = regexp.MustCompile(`\d+`)

// newest orders paths so that a later version comes first.
func newest(a, b string) bool {
	x, y := digits.FindAllString(a, -1), digits.FindAllString(b, -1)
	for i := 0; i < len(x) && i < len(y); i++ {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return m > n
		}
	}
	if len(x) != len(y) {
		return len(x) > len(y)
	}
	return len(a) < len(b)
}

func (r renderer) find(explicit string) (string, error) {
	if explicit == "" {
		explicit = os.Getenv("FLOCK_" + strings.ToUpper(strings.ReplaceAll(r.ID, "-", "_")))
	}
	if explicit != "" {
		path, err := exec.LookPath(explicit)
		if err != nil {
			return "", err
		}
		return filepath.Abs(path)
	}
	for _, name := range r.Command {
		if path, err := exec.LookPath(name); err == nil {
			return filepath.Abs(path)
		}
	}
	for _, pattern := range r.Places[runtime.GOOS] {
		found, _ := filepath.Glob(pattern)
		sort.SliceStable(found, func(i, j int) bool { return newest(found[i], found[j]) })
		for _, path := range found {
			if path, err := exec.LookPath(path); err == nil {
				return path, nil
			}
		}
	}
	return "", fmt.Errorf("%s isn't installed here, or Flock can't find it; pass --program PATH", r.Name)
}

var versionNumber = regexp.MustCompile(`\d+(\.\d+)+[A-Za-z0-9]*`)
var pathVersion = regexp.MustCompile(`\d{2,4}(\.\d+)*`)

// version is what must match between computers, so that every frame looks
// the same. Without a number from the program, its folder's name serves.
func (r renderer) version(ctx context.Context, program string) (string, error) {
	if len(r.Version) > 0 {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		cmd := command(ctx, program, r.Version...)
		data, err := cmd.CombinedOutput()
		if number := versionNumber.FindString(string(data)); number != "" {
			return r.Name + " " + number, nil
		}
		if err != nil {
			return "", fmt.Errorf("%s doesn't start: %w\n%s", r.Name, err, strings.TrimSpace(string(data[max(0, len(data)-1000):])))
		}
	}
	if number := pathVersion.FindString(program); number != "" {
		return r.Name + " " + number, nil
	}
	return r.Name, nil
}

// options checks what the user set against what the renderer knows, and
// fills in the defaults for the format.
func (r renderer) options(given map[string]string, format string) (map[string]string, error) {
	all := map[string]string{}
	for key := range given {
		if !slices.ContainsFunc(r.Options, func(o option) bool { return o.Key == key }) {
			return nil, fmt.Errorf("%s has no option called %s", r.Name, key)
		}
	}
	for _, o := range r.Options {
		value := given[o.Key]
		if value == "" {
			value = o.Defaults[format]
		}
		if value == "" {
			value = o.Defaults[""]
		}
		if strings.ContainsAny(value, "\x00\r\n") {
			return nil, fmt.Errorf("%s can't contain a line break", o.Label)
		}
		if strings.HasPrefix(value, "-") {
			return nil, fmt.Errorf("%s can't start with a dash", o.Label)
		}
		if value == "" && o.Required {
			return nil, fmt.Errorf("%s needs %s: pass --set %s=…", r.Name, o.Label, o.Key)
		}
		if value != "" {
			all[o.Key] = value
		}
	}
	return all, nil
}

func (r renderer) format(given string) (string, error) {
	if len(r.Formats) == 0 {
		if given != "" {
			return "", fmt.Errorf("%s takes its picture format from the project", r.Name)
		}
		return "", nil
	}
	if given == "" {
		return r.Formats[0], nil
	}
	if !slices.Contains(r.Formats, given) {
		return "", fmt.Errorf("%s can save %s here", r.Name, strings.Join(r.Formats, ", "))
	}
	return given, nil
}

var placeholder = regexp.MustCompile(`\{([a-z]+)(\??)\}`)

// arguments fills in the command line. Values are put in once and never
// looked at again, so a file name with braces stays as it is.
func (r renderer) arguments(values map[string]string) ([]string, error) {
	var args []string
	for _, group := range r.Args {
		filled, skip := make([]string, 0, len(group)), false
		var unknown error
		for _, part := range group {
			filled = append(filled, placeholder.ReplaceAllStringFunc(part, func(match string) string {
				name := placeholder.FindStringSubmatch(match)
				value, known := values[name[1]]
				if !known && !slices.ContainsFunc(r.Options, func(o option) bool { return o.Key == name[1] }) {
					unknown = fmt.Errorf("%s: unknown placeholder %s", r.ID, match)
				}
				if value == "" && name[2] == "" {
					skip = true
				}
				return value
			}))
		}
		if unknown != nil {
			return nil, unknown
		}
		if !skip {
			args = append(args, filled...)
		}
	}
	return args, nil
}

func (r renderer) uses(name string) bool {
	return slices.ContainsFunc(r.Args, func(group []string) bool {
		return slices.ContainsFunc(group, func(part string) bool { return strings.Contains(part, "{"+name+"}") })
	})
}
