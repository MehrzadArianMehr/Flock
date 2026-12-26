// flock-render spreads the frames of one project over renderers on this
// computer and on others reached through SSH.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const usage = `flock-render spreads the frames of a project over your computers.

  render     --project FILE --output FOLDER [--frames 1:240]   render a project
  renderers  what Flock can use, and what is installed here
  info       --project FILE    frame range and choices, where the file tells
  check      --renderer ID --ssh HOST    ask whether a computer is ready
  pack       --project A.blend --output B.blend    copy with its resources
  worker     used by Flock itself on the computers that render
  version

Add -h to a command for its options.`

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "render":
		return render(ctx, args[1:])
	case "renderers":
		return list(args[1:])
	case "info":
		return info(ctx, args[1:])
	case "check":
		return check(ctx, args[1:])
	case "pack":
		return pack(ctx, args[1:])
	case "worker":
		flags := flag.NewFlagSet("worker", flag.ContinueOnError)
		program := flags.String("program", "", "the renderer's executable")
		flags.StringVar(program, "blender", "", "same as --program")
		local := flags.Bool("local", false, "started by Flock on the same computer")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		// Writing to a coordinator that is gone must fail, not end the worker
		// before it has cleaned up.
		signal.Ignore(syscall.SIGPIPE)
		return serve(ctx, *program, *local, bufio.NewReaderSize(os.Stdin, 64<<10), os.Stdout)
	case "version":
		fmt.Println("Flock " + flockVersion)
		return nil
	case "help", "-h", "--help":
		fmt.Println(usage)
		return nil
	}
	return fmt.Errorf("unknown command: %s\n\n%s", args[0], usage)
}

func list(args []string) error {
	flags := flag.NewFlagSet("renderers", flag.ContinueOnError)
	asJSON := flags.Bool("json", false, "print JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}
	all, err := renderers()
	if err != nil {
		return err
	}
	type entry struct {
		renderer
		Path string `json:"path,omitempty"`
	}
	entries := make([]entry, 0, len(all))
	for _, r := range all {
		path, _ := r.find("")
		r.Args, r.Script, r.Places = nil, "", nil
		entries = append(entries, entry{r, path})
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(entries)
	}
	for _, e := range entries {
		place := e.Path
		if place == "" {
			place = "not found here"
		}
		fmt.Printf("%-13s %-17s .%-22s %s\n", e.ID, e.Name, strings.Join(e.Files, " ."), place)
		for _, o := range e.Options {
			need := ""
			if o.Required {
				need = ", needed"
			}
			fmt.Printf("%14s--set %s=…  %s%s\n", "", o.Key, o.Label, need)
		}
	}
	return nil
}

func check(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("check", flag.ContinueOnError)
	id := flags.String("renderer", "", "renderer to look for")
	hosts := flags.String("ssh", "", "comma-separated SSH hosts; none for this computer")
	asJSON := flags.Bool("json", false, "print events as JSON lines")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *id == "" {
		return errors.New("provide --renderer ID")
	}
	kind, err := pick(*id, "")
	if err != nil {
		return err
	}
	computers, err := names(*hosts)
	if err != nil {
		return err
	}
	if len(computers) == 0 {
		computers = []string{thisComputer}
	}
	report, missing := reporter{*asJSON}, 0
	for _, name := range computers {
		limited, cancel := context.WithTimeout(ctx, 90*time.Second)
		w, version, err := dial(limited, name, kind, "")
		if err != nil {
			missing++
			report.tell(event{Event: "unavailable", Worker: name, Message: err.Error()})
		} else {
			w.close()
			report.tell(event{Event: "ready", Worker: name, Version: version})
		}
		cancel()
	}
	if missing > 0 {
		return fmt.Errorf("%d of %d computers can't help", missing, len(computers))
	}
	return nil
}

func pack(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("pack", flag.ContinueOnError)
	project := flags.String("project", "", "source .blend file")
	output := flags.String("output", "", "new packed .blend file")
	program := flags.String("blender", "", "Blender's executable")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if filepath.Ext(*project) != ".blend" || filepath.Ext(*output) != ".blend" {
		return errors.New("provide --project SOURCE.blend and --output NEW.blend")
	}
	kind, err := pick("blender", "")
	if err != nil {
		return err
	}
	blender, err := kind.find(*program)
	if err != nil {
		return err
	}
	if err := packBlend(ctx, blender, *project, *output); err != nil {
		return err
	}
	fmt.Printf("Packed resources into %s\n", *output)
	return nil
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		cancel()
		os.Exit(1)
	}
}
