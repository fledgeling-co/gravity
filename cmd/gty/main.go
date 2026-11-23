// Command gty is Gravity: a coding agent for Gemini models. This first slice
// starts the terminal UI — the launch sequence and the first-run screen. The
// agent loop, model backend and subcommands arrive in later milestones (PRD §23).
package main

import (
	"fmt"
	"os"
	"strconv"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/lprhodes/gravity/internal/perf"
	"github.com/lprhodes/gravity/internal/theme"
	"github.com/lprhodes/gravity/internal/tui"
	"github.com/lprhodes/gravity/internal/tui/splash"
)

const version = "0.0.0-dev"

func main() {
	// bound GC headroom, the one memory cost inherent to Go (PERF-8)
	perf.ApplyMemLimit(perf.DefaultGoMemLimitBytes)
	args := os.Args[1:]
	noSplash := false
	rest := args[:0]
	for _, a := range args {
		switch a {
		case "--no-splash":
			noSplash = true
		case "--version", "version":
			fmt.Println("gty", version)
			return
		case "-h", "--help", "help":
			usage()
			return
		default:
			rest = append(rest, a)
		}
	}

	if len(rest) > 0 && rest[0] == "splash" {
		runSplashDemo(rest[1:])
		return
	}

	p := tea.NewProgram(tui.New(noSplash), tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		os.Exit(1)
	}
}

// runSplashDemo renders the launch sequence to stdout without the alt-screen:
// `gty splash` animates it once; `gty splash --frame N` prints a single frame.
func runSplashDemo(args []string) {
	caps := theme.Detect()
	a := splash.New(72, 16)

	for i := 0; i < len(args); i++ {
		if args[i] == "--frame" && i+1 < len(args) {
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n < 0 || n >= a.Frames() {
				fmt.Fprintln(os.Stderr, "gty splash: --frame must be 0..", a.Frames()-1)
				os.Exit(1)
			}
			fmt.Println(a.RenderANSI(n, caps))
			return
		}
	}

	// animate once, redrawing in place
	for f := 0; f < a.Frames(); f++ {
		if f > 0 {
			fmt.Printf("\x1b[%dA", 16) // cursor up 16 rows
		}
		fmt.Println(a.RenderANSI(f, caps))
		time.Sleep(time.Second / 30)
	}
}

func usage() {
	fmt.Print(`gty — a coding agent for Gemini models

usage:
  gty                 start the terminal UI
  gty --no-splash     start without the launch animation
  gty splash          play the launch animation in place (demo)
  gty splash --frame N  print one frame of the launch animation
  gty version         print the version
`)
}
