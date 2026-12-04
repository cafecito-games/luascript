package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

// Overridden at link time by the release build; see .goreleaser.yaml.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(arguments []string) int {
	flags := flag.NewFlagSet("luascript", flag.ContinueOnError)

	defaults := luascript.DefaultLimits()
	expression := flags.String("e", "", "Lua source string to execute")
	maxSourceBytes := flags.Int("max-source-bytes", defaults.MaxSourceBytes, "Maximum Lua source size in bytes")
	maxExecutionUnits := flags.Uint64("max-execution-units", defaults.MaxExecutionUnits, "Maximum metered execution units")
	maxMemoryBytes := flags.Uint64("max-memory-bytes", defaults.MaxMemoryBytes, "Maximum metered guest allocation in bytes")
	reservedGlobal := flags.Bool("reserved-global", false, "Treat Lua 5.5 'global' as a reserved keyword")
	showVersion := flags.Bool("version", false, "Print version information and exit")

	if err := flags.Parse(arguments); err != nil {
		return 2
	}

	if *showVersion {
		printVersion(os.Stdout)
		return 0
	}

	chunkName, source, err := loadSource(*expression, flags.Args())
	if err != nil {
		fmt.Fprintf(os.Stderr, "luascript: %v\n", err)
		return 1
	}

	limits := luascript.Limits{
		MaxSourceBytes:    *maxSourceBytes,
		MaxExecutionUnits: *maxExecutionUnits,
		MaxMemoryBytes:    *maxMemoryBytes,
	}

	chunk, err := luascript.Compile(chunkName, source, luascript.CompileOptions{
		MaxSourceBytes: limits.MaxSourceBytes,
		ReservedGlobal: *reservedGlobal,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "luascript: compile error: %v\n", err)
		return 1
	}

	instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	if err != nil {
		fmt.Fprintf(os.Stderr, "luascript: %v\n", err)
		return 1
	}

	result, err := instance.Eval(chunk, luascript.CallOptions{})
	if err != nil {
		fmt.Fprintf(os.Stderr, "luascript: runtime error: %v\n", err)
		return 1
	}

	for _, value := range result.Values {
		switch value.Kind() {
		case luascript.KindNil:
			fmt.Println("nil")
		case luascript.KindBool:
			val, _ := value.AsBool()
			fmt.Println(val)
		case luascript.KindInt:
			val, _ := value.AsInt()
			fmt.Println(val)
		case luascript.KindFloat:
			val, _ := value.AsFloat()
			fmt.Println(val)
		case luascript.KindString:
			val, _ := value.AsString()
			fmt.Println(val)
		default:
			fmt.Println(value.Kind())
		}
	}

	return 0
}

func printVersion(output io.Writer) {
	_, _ = fmt.Fprintf(output, "luascript %s (commit %s, built %s)\n", version, commit, date)
}

func loadSource(expression string, positional []string) (string, []byte, error) {
	if expression != "" {
		return "<expr>", []byte(expression), nil
	}
	if len(positional) == 0 {
		return "", nil, fmt.Errorf("provide a script path or -e <source>")
	}
	path := positional[0]
	source, err := os.ReadFile(path)
	if err != nil {
		return "", nil, err
	}
	return path, source, nil
}
