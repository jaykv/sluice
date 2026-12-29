package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

// command is one word (or two) after `sluice`.
type command struct {
	name   string
	args   string // what follows, for the usage line
	text   string
	hidden bool
	run    func(*call) (int, error)
}

// call is one run of a command. Flags are declared first, then parse is called.
type call struct {
	*flag.FlagSet
	command command
	raw     []string
	words   []string // what is left once the flags are taken out
	app     *App
}

var errUsage = errors.New("usage")

func newCall(app *App, c command, raw []string) *call {
	set := flag.NewFlagSet("sluice "+c.name, flag.ContinueOnError)
	set.SetOutput(io.Discard)
	return &call{FlagSet: set, command: c, raw: raw, app: app}
}

// parse takes flags wherever they stand, and wants between least and most other words. most
// below 0 means any number.
func (c *call) parse(least, most int) error {
	rest := c.raw
	for {
		if err := c.FlagSet.Parse(rest); err != nil {
			return c.usage(err)
		}
		// Parse stops at the first word that is no flag, or right after `--`.
		used := len(rest) - c.NArg()
		if used > 0 && rest[used-1] == "--" {
			c.words = append(c.words, c.Args()...)
			break
		}
		if c.NArg() == 0 {
			break
		}
		c.words = append(c.words, c.Arg(0))
		rest = c.Args()[1:]
	}
	if len(c.words) < least || most >= 0 && len(c.words) > most {
		return c.usage(nil)
	}
	return nil
}

func (c *call) usage(problem error) error {
	out := os.Stderr
	if errors.Is(problem, flag.ErrHelp) {
		out, problem = os.Stdout, nil
	}
	if problem != nil {
		fmt.Fprintln(out, "sluice:", problem)
	}
	fmt.Fprintf(out, "%s\n\nUsage: sluice %s\n", c.command.text, strings.TrimSpace(c.command.name+" "+c.command.args))
	c.SetOutput(out)
	c.PrintDefaults()
	return errUsage
}

// several is a flag that may be given more than once.
type several []string

func (s *several) String() string     { return strings.Join(*s, ", ") }
func (s *several) Set(v string) error { *s = append(*s, v); return nil }

func find(commands []command, args []string) (command, []string, bool) {
	for _, c := range commands {
		words := strings.Fields(c.name)
		if len(args) >= len(words) && slices.Equal(args[:len(words)], words) {
			return c, args[len(words):], true
		}
	}
	return command{}, nil, false
}
