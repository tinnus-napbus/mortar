package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tinnus-napbus/mortar/internal/mortar"
)

var version = "dev"

func main() {
	os.Exit(run())
}

func run() int {
	args := os.Args[1:]
	if len(args) == 0 {
		printUsage(os.Stdout)
		return 0
	}
	if args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		printUsage(os.Stdout)
		return 0
	}
	if (args[0] == "-version" || args[0] == "--version") && len(args) == 1 {
		fmt.Println(version)
		return 0
	}

	command := args[0]
	if command != "build" && command != "update" && command != "clean" {
		if strings.HasPrefix(command, "-") {
			fmt.Fprintf(os.Stderr, "mortar: option %q must follow a command\n\n", command)
		} else {
			fmt.Fprintf(os.Stderr, "mortar: unknown command %q\n\n", command)
		}
		printUsage(os.Stderr)
		return 2
	}
	args = args[1:]
	updateModule := ""
	if command == "update" && len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		updateModule = args[0]
		args = args[1:]
	}
	flags := flag.NewFlagSet("mortar "+command, flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	config := flags.String("config", "mortar.yaml", "path to the configuration file")
	var outputOverride, stateOverride *string
	if command == "build" || command == "clean" {
		outputOverride = flags.String("output", "", "override the output directory")
		stateOverride = flags.String("state", "", "override the state/cache directory")
	}
	showVersion := flags.Bool("version", false, "print the version")
	flags.Usage = func() {
		if command == "update" {
			fmt.Fprintln(os.Stderr, "Usage: mortar update [module] [options]")
		} else {
			fmt.Fprintf(os.Stderr, "Usage: mortar %s [options]\n", command)
		}
		flags.PrintDefaults()
		fmt.Fprintln(os.Stderr)
		printCommands(os.Stderr)
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *showVersion {
		fmt.Println(version)
		return 0
	}
	if command == "update" && flags.NArg() == 1 && updateModule == "" {
		updateModule = flags.Arg(0)
	} else if flags.NArg() != 0 {
		flags.Usage()
		return 2
	}

	if command == "update" {
		result, err := mortar.Update(context.Background(), *config, updateModule, os.Stderr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "mortar: %v\n", err)
			return 1
		}
		if len(result.Modules) == 0 {
			fmt.Println("No GitHub modules were found in the configuration; nothing to update.")
		} else if len(result.Modules) == 1 {
			fmt.Printf("Updated revision for GitHub module %q.\n", result.Modules[0])
		} else {
			fmt.Printf("Updated revisions for %d GitHub modules: %s.\n", len(result.Modules), strings.Join(result.Modules, ", "))
		}
		return 0
	}
	if command == "clean" {
		result, err := mortar.Clean(context.Background(), *config, os.Stderr, mortar.BuildOptions{
			Output: *outputOverride,
			State:  *stateOverride,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "mortar: %v\n", err)
			return 1
		}
		if !result.Removed {
			fmt.Printf("Output directory %q does not exist; nothing to clean.\n", result.Output)
		} else {
			fmt.Printf("Removed output directory %q.\n", result.Output)
		}
		return 0
	}
	result, err := mortar.Build(context.Background(), *config, os.Stderr, mortar.BuildOptions{
		Output: *outputOverride,
		State:  *stateOverride,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "mortar: %v\n", err)
		return 1
	}
	fmt.Printf("Built %d files from %d modules into %q.\n", result.Files, result.Modules, result.Output)
	return 0
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: mortar <command> [options]")
	fmt.Fprintln(w)
	printCommands(w)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Run \"mortar <command> --help\" for command-specific options.")
}

func printCommands(w io.Writer) {
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  build             Build the configured modules")
	fmt.Fprintln(w, "  update [module]   Update GitHub revision pins")
	fmt.Fprintln(w, "  clean             Remove an unchanged output directory")
}
