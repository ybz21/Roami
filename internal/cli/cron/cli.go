package croncli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/ybz21/Roami/internal/cli/help"
	"github.com/ybz21/Roami/internal/cli/instance"
	"github.com/ybz21/Roami/internal/cron"
)

func Run(args []string) int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return run(ctx, args, os.Stdout, os.Stderr)
}

type options struct {
	verb   string
	json   bool
	config cron.Config
	write  cron.WriteOptions
	limit  int
	names  []string
}

func run(ctx context.Context, args []string, out, stderr io.Writer) int {
	if len(args) == 0 {
		_ = help.GroupPage("cron").Render(out)
		return 0
	}
	opt, err := parse(args)
	if err != nil {
		fmt.Fprintln(stderr, err)
		if help.HasGuide("cron " + opt.verb) {
			_ = help.TerminalCommandPage("cron " + opt.verb).Render(stderr)
		}
		return 2
	}
	if opt.verb == "preview" {
		err = opt.preview(out)
	} else {
		err = opt.executeInInstance(ctx, out)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func parse(args []string) (options, error) {
	opt := options{verb: args[0], limit: 20}
	fs := flag.NewFlagSet("cron "+opt.verb, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&opt.json, "json", false, "")
	cfg := &opt.config
	var disabled bool
	var oldEnabled, scope string
	switch opt.verb {
	case "list", "ls":
		opt.verb = "ls"
	case "rm", "remove":
		opt.verb = "rm"
		fs.StringVar(&cfg.Name, "name", "", "")
	case "enable", "disable", "run", "runs":
		fs.StringVar(&cfg.Name, "name", "", "")
		if opt.verb == "runs" {
			fs.IntVar(&opt.limit, "limit", 20, "")
		}
	case "status":
	case "add":
		fs.StringVar(&cfg.Name, "name", "", "")
		fs.StringVar(&cfg.Cron, "cron", "", "")
		fs.StringVar(&cfg.Action, "action", "agent", "")
		fs.StringVar(&cfg.Provider, "provider", "", "")
		fs.StringVar(&cfg.Prompt, "prompt", "", "")
		fs.StringVar(&cfg.Workdir, "workdir", "", "")
		fs.BoolVar(&cfg.Interactive, "interactive", false, "")
		fs.StringVar(&cfg.Command, "command", "", "")
		fs.BoolVar(&cfg.Notify, "notify", false, "")
		fs.StringVar(&cfg.Artifact, "artifact", "", "")
		fs.BoolVar(&disabled, "disabled", false, "")
		fs.StringVar(&oldEnabled, "enabled", "", "")
	case "preview":
		fs.StringVar(&cfg.Cron, "cron", "", "")
		fs.IntVar(&opt.limit, "count", 5, "")
	case "tick":
		fs.StringVar(&scope, "names", "", "")
		fs.StringVar(&cfg.Name, "name", "", "")
	default:
		return opt, fmt.Errorf("unknown cron command %q", opt.verb)
	}
	if opt.verb == "add" || opt.verb == "preview" {
		fs.StringVar(&cfg.Timezone, "tz", "", "")
		fs.StringVar(&cfg.Timezone, "timezone", "", "")
	}
	flags, positional := splitArgs(fs, args[1:])
	if err := fs.Parse(flags); err != nil {
		return opt, err
	}
	provided := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { provided[f.Name] = true })
	switch opt.verb {
	case "add":
		opt.write.PreserveTimezone = !provided["tz"] && !provided["timezone"]
		if provided["disabled"] && provided["enabled"] {
			return opt, fmt.Errorf("use --disabled or --enabled")
		}
		if provided["disabled"] {
			enabled := !disabled
			opt.write.Enabled = &enabled
		} else if provided["enabled"] {
			enabled, err := strconv.ParseBool(oldEnabled)
			if err != nil {
				return opt, fmt.Errorf("--enabled requires a boolean")
			}
			opt.write.Enabled = &enabled
		}
		if strings.TrimSpace(cfg.Name) == "" || strings.TrimSpace(cfg.Cron) == "" {
			return opt, fmt.Errorf("--name and --cron are required")
		}
	case "rm", "enable", "disable", "run", "runs", "preview":
		value := &cfg.Name
		if opt.verb == "preview" {
			value = &cfg.Cron
		}
		if len(positional) == 1 && *value == "" {
			*value, positional = positional[0], nil
		}
		if strings.TrimSpace(*value) == "" || opt.limit < 1 || opt.verb == "preview" && opt.limit > 20 {
			return opt, fmt.Errorf("missing argument or invalid count")
		}
	case "tick":
		if provided["name"] && provided["names"] {
			return opt, fmt.Errorf("use --name or --names")
		}
		if provided["name"] {
			opt.names = []string{cfg.Name}
		} else if provided["names"] {
			if strings.HasPrefix(strings.TrimSpace(scope), "[") {
				if err := json.Unmarshal([]byte(scope), &opt.names); err != nil {
					return opt, err
				}
			} else {
				opt.names = strings.Split(scope, ",")
				for i, name := range opt.names {
					opt.names[i] = strings.TrimSpace(name)
				}
			}
		}
	}
	if len(positional) != 0 {
		return opt, fmt.Errorf("unexpected positional arguments: %v", positional)
	}
	return opt, nil
}

func splitArgs(fs *flag.FlagSet, args []string) (flags, positional []string) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return flags, append(positional, args[i+1:]...)
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			positional = append(positional, arg)
			continue
		}
		flags = append(flags, arg)
		name, _, assigned := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		f := fs.Lookup(name)
		if f == nil || assigned {
			continue
		}
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
			continue
		}
		if i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	return flags, positional
}

func (o options) preview(out io.Writer) error {
	result, err := cron.Preview(o.config.Cron, o.config.Timezone, o.limit)
	if err != nil {
		return err
	}
	if o.json {
		return json.NewEncoder(out).Encode(result)
	}
	for _, at := range result.Next {
		if _, err := fmt.Fprintln(out, at); err != nil {
			return err
		}
	}
	return nil
}

func (o options) executeInInstance(ctx context.Context, out io.Writer) error {
	release, err := instance.Lease()
	if err != nil {
		return err
	}
	defer release()
	s, err := cron.Open("", instance.DataDir(), "")
	if err != nil {
		return err
	}
	show := func(value any) error {
		if o.json {
			return json.NewEncoder(out).Encode(value)
		}
		switch v := value.(type) {
		case cron.Status:
			fmt.Fprintf(out, "Scheduler running: %t\nEnabled jobs: %d/%d\n", v.Running, v.EnabledJobs, v.TotalJobs)
			if v.NextJob != "" {
				fmt.Fprintln(out, "Next:", v.NextJob, v.NextRunAt)
			}
		case cron.Job:
			fmt.Fprintf(out, "%s\t%s\t%s\n", v.Name, v.Cron, v.NextRunAt)
		default:
			fmt.Fprintln(out, value)
		}
		return nil
	}
	name := o.config.Name
	switch o.verb {
	case "status":
		v, err := s.Status()
		if err != nil {
			return err
		}
		return show(v)
	case "ls":
		jobs, err := s.List()
		if err != nil {
			return err
		}
		if o.json {
			return show(map[string]any{"jobs": jobs, "count": len(jobs)})
		}
		table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(table, "NAME\tCRON\tTIMEZONE\tACTION\tENABLED\tNEXT")
		for _, j := range jobs {
			fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%t\t%s\n", j.Name, j.Cron, j.Timezone, j.Action, j.Enabled, j.NextRunAt)
		}
		return table.Flush()
	case "add", "enable", "disable":
		var j cron.Job
		var err error
		if o.verb == "add" {
			j, err = s.AddOrUpdate(o.config, o.write)
		} else {
			j, err = s.SetEnabled(name, o.verb == "enable")
		}
		if err != nil {
			return err
		}
		return show(j)
	case "rm":
		if err := s.Remove(name); err != nil {
			return err
		}
		if o.json {
			return show(map[string]string{"removed": name})
		}
		_, err := fmt.Fprintln(out, "Removed", name)
		return err
	case "run":
		r, err := s.RunNow(ctx, name)
		if err != nil {
			return err
		}
		if o.json {
			return show(map[string]any{"fired": name, "result": r})
		}
		printRun(out, r)
	case "runs":
		if _, err := s.Get(name); err != nil {
			return err
		}
		runs, err := s.Runs(name, o.limit)
		if err != nil {
			return err
		}
		if o.json {
			return show(map[string]any{"runs": runs, "count": len(runs)})
		}
		for _, r := range runs {
			printRun(out, r)
		}
	case "tick":
		fired, err := s.Tick(ctx, o.names)
		if err != nil {
			return err
		}
		if o.json {
			return show(map[string]any{"fired": fired, "count": len(fired)})
		}
		_, err = fmt.Fprintf(out, "Fired %d job(s) %s\n", len(fired), strings.Join(fired, ", "))
		return err
	}
	return nil
}

func printRun(out io.Writer, r cron.Run) {
	state := "running"
	if r.DoneAt != 0 {
		state = "failed"
		if r.OK {
			state = "succeeded"
		}
	}
	fmt.Fprintln(out, r.AtStr, r.Name, r.Trigger, state)
	if r.Session != "" {
		fmt.Fprintln(out, "Session:", r.Session)
	}
	if r.Exit != nil {
		fmt.Fprintln(out, "Exit:", *r.Exit)
	}
	if r.Error != "" {
		fmt.Fprintln(out, r.Error)
	}
	if r.Output != "" {
		fmt.Fprintln(out, r.Output)
	}
}
