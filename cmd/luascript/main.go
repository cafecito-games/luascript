package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/cafecito-games/luascript/internal/code"
	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/headless"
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
	return runCLI(arguments, os.Stdin, os.Stdout, os.Stderr)
}

type options struct {
	expression     string
	limits         luascript.Limits
	seed           uint64
	reservedGlobal bool
	strict         bool
	profile        bool
	profilePath    string
	contextPath    string
	offset         int
	documentURI    string
	json           bool
	luarc          bool
	definitions    bool
	surfacePath    string
	profileSchema  bool
	contextSchema  bool
	defaultProfile bool
	version        bool
	casesPath      string
	moduleRoot     string
	outputPath     string
}

// knownCommands lists every subcommand in the order help shows them. The
// headless queries come from the one list that defines them.
var knownCommands = slices.Concat([]string{"run", "check", "compile", "test", "describe", "lsp"}, queryNames(), []string{"help"})

func runCLI(arguments []string, input io.Reader, output, stderr io.Writer) int {
	command, arguments, legacy := selectCommand(arguments)
	if command == "lsp" {
		return runLanguageServer(arguments, input, output, stderr)
	}
	if query, found := headless.Lookup(command); found {
		return runQuery(query, arguments, input, output, stderr)
	}
	report := newReport(command)
	opts := options{limits: luascript.DefaultLimits()}
	if legacy && len(arguments) > 0 {
		if suggestion, ok := suggestCommand(arguments[0]); ok {
			_, jsonRequested := intersperseFlags(flag.NewFlagSet("luascript", flag.ContinueOnError), arguments[1:])
			report.Limits = limitsReport(opts.limits)
			report.fail("usage", "", unknownCommandError(arguments[0], suggestion))
			return renderReport(report, jsonRequested, 2, output, stderr)
		}
	}
	var flagOutput bytes.Buffer
	flags := newFlagSet(command, legacy, &opts, &flagOutput)

	var jsonRequested, versionRequested bool
	if legacy {
		jsonRequested, versionRequested = scanLegacyFlags(flags, arguments)
	} else {
		arguments, jsonRequested = intersperseFlags(flags, arguments)
	}
	if err := flags.Parse(arguments); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			report.Help = flagOutput.String()
			return renderReport(report, jsonRequested, 0, output, stderr)
		}
		if versionRequested {
			report.Command = "version"
		} else if command != "describe" && command != "help" {
			report.Limits = limitsReport(opts.limits)
		}
		report.fail("usage", "", err)
		return renderReport(report, jsonRequested, 2, output, stderr)
	}
	if command == "help" {
		return executeHelp(opts, flags, &report, output, stderr)
	}
	if opts.version {
		report.Command = "version"
		hasOtherFlags := false
		flags.Visit(func(option *flag.Flag) {
			if option.Name != "version" && option.Name != "json" {
				hasOtherFlags = true
			}
		})
		if flags.NArg() != 0 || hasOtherFlags {
			report.fail("usage", "", errors.New("version takes no script or other options"))
			return renderReport(report, opts.json, 2, output, stderr)
		}
		if opts.json {
			report.Version = &versionReport{
				Version:   version,
				Commit:    commit,
				BuildDate: date,
			}
			return renderReport(report, true, 0, output, stderr)
		}
		printVersion(output)
		return 0
	}
	if command == "describe" {
		if flags.NArg() != 0 {
			report.fail("usage", "", errors.New("describe takes no positional arguments"))
			return renderReport(report, opts.json, 2, output, stderr)
		}
		if err := validateDescribeMode(opts); err != nil {
			report.fail("usage", "", err)
			return renderReport(report, opts.json, 2, output, stderr)
		}
		info := describe()
		switch {
		case opts.luarc:
			if err := info.writeLuaRC(output); err != nil {
				_, _ = fmt.Fprintf(stderr, "luascript: writing luarc: %v\n", err)
				return 1
			}
			return 0
		case opts.profileSchema:
			return writeDescribeOutput(stderr, "profile schema", func() error {
				_, err := output.Write(analysis.ProfileSchema())
				return err
			})
		case opts.contextSchema:
			return writeDescribeOutput(stderr, "context schema", func() error {
				_, err := output.Write(analysis.DocumentContextSchema())
				return err
			})
		case opts.defaultProfile:
			return writeDescribeOutput(stderr, "default profile", func() error {
				return writeDefaultProfile(output)
			})
		case opts.definitions:
			var surface *luascript.HostSurface
			if opts.surfacePath != "" {
				loaded, err := loadHostSurface(input, opts.surfacePath, defaultMaxCasesBytes)
				if err != nil {
					_, _ = fmt.Fprintf(stderr, "luascript: reading surface: %v\n", err)
					return 1
				}
				surface = &loaded
			}
			if err := info.writeDefinitionsWithSurface(output, surface); err != nil {
				_, _ = fmt.Fprintf(stderr, "luascript: writing definitions: %v\n", err)
				return 1
			}
			return 0
		default:
			report.Capabilities = info
			return renderReport(report, opts.json, 0, output, stderr)
		}
	}

	exitCode := execute(command, opts, flags, legacy, arguments, input, &report)
	return renderReport(report, opts.json, exitCode, output, stderr)
}

func writeDescribeOutput(stderr io.Writer, name string, write func() error) int {
	if err := write(); err != nil {
		_, _ = fmt.Fprintf(stderr, "luascript: writing %s: %v\n", name, err)
		return 1
	}
	return 0
}

func newFlagSet(command string, legacy bool, opts *options, flagOutput *bytes.Buffer) *flag.FlagSet {
	flags := flag.NewFlagSet("luascript "+command, flag.ContinueOnError)
	flags.SetOutput(flagOutput)
	if command == "lsp" {
		flags.StringVar(&opts.profilePath, "profile", "", "Read the host profile from a JSON file")
		flags.Usage = func() {
			fmt.Fprintln(flagOutput, usageText(command, legacy))
			flags.PrintDefaults()
		}
		return flags
	}
	if query, found := headless.Lookup(command); found {
		flags.BoolVar(&opts.json, "json", false, "Emit the raw JSON result, which is the only output format")
		flags.StringVar(&opts.profilePath, "profile", "", "Read the host profile from a JSON file")
		flags.StringVar(&opts.contextPath, "context", "", "Read the document context from a JSON file")
		if query.Cursor {
			flags.IntVar(&opts.offset, "offset", 0, "Zero-based UTF-8 byte offset of the cursor; the end of the source is valid")
		}
		if query.URI {
			flags.StringVar(&opts.documentURI, "uri", headless.DefaultURI, "Name of the document in the result; it is never resolved or read")
		}
		defineQueryArguments(flags, query)
		flags.Usage = func() {
			fmt.Fprintln(flagOutput, usageText(command, legacy))
			flags.PrintDefaults()
		}
		return flags
	}
	flags.BoolVar(&opts.json, "json", false, "Emit a structured JSON report")
	if command == "describe" {
		flags.BoolVar(&opts.luarc, "luarc", false, "Emit a Lua Language Server (.luarc.json) configuration")
		flags.BoolVar(&opts.definitions, "definitions", false, "Emit Lua Language Server (---@meta) type definitions")
		flags.StringVar(&opts.surfacePath, "surface", "", "Read host surface JSON (or - for stdin) to include with --definitions")
		flags.BoolVar(&opts.profileSchema, "profile-schema", false, "Emit the JSON Schema for version 1 host profiles")
		flags.BoolVar(&opts.contextSchema, "context-schema", false, "Emit the JSON Schema for version 1 document contexts")
		flags.BoolVar(&opts.defaultProfile, "default-profile", false, "Emit the host profile used when none is supplied")
	}
	if command != "describe" && command != "help" {
		flags.StringVar(&opts.expression, "e", "", "Read Lua source from an argument")
		flags.IntVar(&opts.limits.MaxSourceBytes, "max-source-bytes", opts.limits.MaxSourceBytes, "Maximum Lua source size in bytes")
		flags.BoolVar(&opts.reservedGlobal, "reserved-global", false, "Treat Lua 5.5 'global' as a reserved keyword")
		flags.StringVar(&opts.moduleRoot, "module-root", "", "Directory root for resolving require() modules")
	}
	if command == "run" {
		flags.BoolVar(&opts.strict, "strict", false, "Reject lossy or unsupported Lua return values")
	}
	if command == "run" || command == "test" {
		flags.Uint64Var(&opts.limits.MaxExecutionUnits, "max-execution-units", opts.limits.MaxExecutionUnits, "Maximum metered execution units")
		flags.Uint64Var(&opts.limits.MaxMemoryBytes, "max-memory-bytes", opts.limits.MaxMemoryBytes, "Maximum metered guest allocation in bytes")
		flags.Uint64Var(&opts.seed, "seed", 0, "PRNG seed for math.random")
		flags.BoolVar(&opts.profile, "profile", false, "Attribute execution units and allocated memory to Lua source lines")
	}
	if command == "test" {
		flags.StringVar(&opts.casesPath, "cases", "", "Read test cases from a JSON file (or - for stdin)")
	}
	if command == "compile" {
		flags.StringVar(&opts.outputPath, "o", "", "Write compiled binary chunk to output file")
	}
	if legacy {
		flags.BoolVar(&opts.version, "version", false, "Print version information and exit")
	}
	flags.Usage = func() {
		fmt.Fprintln(flagOutput, usageText(command, legacy))
		flags.PrintDefaults()
	}
	return flags
}

func executeHelp(opts options, flags *flag.FlagSet, report *commandReport, output, stderr io.Writer) int {
	if flags.NArg() > 1 {
		report.fail("usage", "", errors.New("help takes at most one command name"))
		return renderReport(*report, opts.json, 2, output, stderr)
	}
	if flags.NArg() == 0 {
		report.Help = renderCommandHelp("run", true)
		return renderReport(*report, opts.json, 0, output, stderr)
	}
	target := flags.Arg(0)
	if slices.Contains(knownCommands, target) {
		report.Command = target
		report.Help = renderCommandHelp(target, false)
		return renderReport(*report, opts.json, 0, output, stderr)
	}
	suggestion, _ := suggestCommand(target)
	report.fail("usage", "", unknownCommandError(target, suggestion))
	return renderReport(*report, opts.json, 2, output, stderr)
}

func renderCommandHelp(command string, legacy bool) string {
	var flagOutput bytes.Buffer
	opts := options{limits: luascript.DefaultLimits()}
	flags := newFlagSet(command, legacy, &opts, &flagOutput)
	flags.Usage()
	return flagOutput.String()
}

func selectCommand(arguments []string) (command string, remaining []string, legacy bool) {
	if len(arguments) > 0 && slices.Contains(knownCommands, arguments[0]) {
		return arguments[0], arguments[1:], false
	}
	return "run", arguments, true
}

func suggestCommand(candidate string) (string, bool) {
	if candidate == "" || candidate == "-" || strings.HasPrefix(candidate, "-") ||
		strings.ContainsAny(candidate, "/\\") || strings.HasSuffix(candidate, ".lua") || strings.HasSuffix(candidate, ".luac") {
		return "", false
	}
	if _, err := os.Stat(candidate); err == nil {
		return "", false
	}
	lower := strings.ToLower(candidate)
	bestCommand := ""
	bestDistance := 3
	for _, known := range knownCommands {
		maxDistance := 2
		if len(known) <= 4 {
			maxDistance = 1
		}
		distance := damerauLevenshtein(lower, known)
		if distance > 0 && distance <= maxDistance && distance < bestDistance {
			bestDistance = distance
			bestCommand = known
		}
	}
	return bestCommand, bestCommand != ""
}

func unknownCommandError(candidate, suggestion string) error {
	if suggestion != "" {
		return fmt.Errorf("unknown command %q (did you mean %q?)", candidate, suggestion)
	}
	return fmt.Errorf("unknown command %q", candidate)
}

func damerauLevenshtein(left, right string) int {
	leftRunes := []rune(left)
	rightRunes := []rune(right)
	leftLength := len(leftRunes)
	rightLength := len(rightRunes)
	matrix := make([][]int, leftLength+1)
	for i := range matrix {
		matrix[i] = make([]int, rightLength+1)
		matrix[i][0] = i
	}
	for j := range matrix[0] {
		matrix[0][j] = j
	}
	for i := 1; i <= leftLength; i++ {
		for j := 1; j <= rightLength; j++ {
			cost := 1
			if leftRunes[i-1] == rightRunes[j-1] {
				cost = 0
			}
			best := min(
				matrix[i-1][j]+1,
				matrix[i][j-1]+1,
				matrix[i-1][j-1]+cost,
			)
			if i > 1 && j > 1 && leftRunes[i-1] == rightRunes[j-2] && leftRunes[i-2] == rightRunes[j-1] {
				best = min(best, matrix[i-2][j-2]+1)
			}
			matrix[i][j] = best
		}
	}
	return matrix[leftLength][rightLength]
}

func usageText(command string, legacy bool) string {
	if legacy {
		return "Usage: luascript [flags] <script.lua | ->\n" +
			"       luascript [flags] -e <source>\n" +
			"       luascript <" + strings.Join(knownCommands, " | ") + "> --help"
	}
	if query, found := headless.Lookup(command); found {
		return queryUsage(query)
	}
	switch command {
	case "describe":
		return "Usage: luascript describe [--json | --luarc | --definitions [--surface <surface.json | ->] |\n" +
			"                           --profile-schema | --context-schema | --default-profile]"
	case "lsp":
		return "Usage: luascript lsp [--profile <profile.json>]\n" +
			"Serve the Language Server Protocol over stdin and stdout."
	case "help":
		return "Usage: luascript help [command] [--json]"
	case "compile":
		return "Usage: luascript compile [flags] <script.lua | -> -o <output.luac>\n" +
			"       luascript compile [flags] -e <source> -o <output.luac>"
	case "test":
		return "Usage: luascript test [flags] <script.lua | -> --cases <cases.json | ->"
	default:
		return fmt.Sprintf("Usage: luascript %s [flags] <script.lua | ->\n       luascript %s [flags] -e <source>", command, command)
	}
}

// The flag package stops at the first operand. Move flags and their values
// ahead of operands for subcommands while respecting the '--' delimiter.
func intersperseFlags(flags *flag.FlagSet, arguments []string) ([]string, bool) {
	var reordered, operands []string
	var jsonRequested bool
	for i := 0; i < len(arguments); i++ {
		arg := arguments[i]
		if arg == "--" {
			operands = append(operands, arguments[i+1:]...)
			break
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			operands = append(operands, arg)
			continue
		}
		reordered = append(reordered, arg)
		name, value, hasValue := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-"), "=")
		if name == "json" {
			if hasValue {
				if parsed, err := strconv.ParseBool(value); err == nil {
					jsonRequested = parsed
				}
			} else {
				jsonRequested = true
			}
		}
		if option := flags.Lookup(name); option != nil && !hasValue {
			if boolean, ok := option.Value.(interface{ IsBoolFlag() bool }); !ok || !boolean.IsBoolFlag() {
				if i+1 == len(arguments) {
					return reordered, jsonRequested
				}
				i++
				reordered = append(reordered, arguments[i])
			}
		}
	}
	if len(operands) == 0 {
		return reordered, jsonRequested
	}
	return append(append(reordered, "--"), operands...), jsonRequested
}

func scanLegacyFlags(flags *flag.FlagSet, arguments []string) (jsonRequested, versionRequested bool) {
	for index := 0; index < len(arguments); index++ {
		argument := arguments[index]
		if argument == "--" || argument == "-" || !strings.HasPrefix(argument, "-") {
			break
		}
		name, value, hasValue := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(argument, "-"), "-"), "=")
		switch name {
		case "json":
			if hasValue {
				if parsed, err := strconv.ParseBool(value); err == nil {
					jsonRequested = parsed
				}
			} else {
				jsonRequested = true
			}
			continue
		case "version":
			if hasValue {
				if parsed, err := strconv.ParseBool(value); err == nil {
					versionRequested = parsed
				}
			} else {
				versionRequested = true
			}
			continue
		}
		if option := flags.Lookup(name); option != nil && !hasValue {
			if boolean, ok := option.Value.(interface{ IsBoolFlag() bool }); !ok || !boolean.IsBoolFlag() {
				if index+1 == len(arguments) {
					break
				}
				index++
			}
		}
	}
	return jsonRequested, versionRequested
}

func execute(command string, opts options, flags *flag.FlagSet, legacy bool, rawArguments []string, input io.Reader, report *commandReport) int {
	report.Limits = limitsReport(opts.limits)
	if err := opts.limits.Validate(); err != nil {
		report.fail("invalid_limits", "", err)
		return 2
	}

	var expressionSet bool
	flags.Visit(func(option *flag.Flag) {
		if option.Name == "e" {
			expressionSet = true
		}
	})
	paths := flags.Args()
	if len(paths) > 1 || (expressionSet && len(paths) > 0) {
		report.fail("usage", "", errors.New("provide exactly one script path, - for stdin, or -e <source>"))
		return 2
	}
	if !expressionSet && len(paths) == 0 {
		report.fail("usage", "", errors.New("provide a script path, - for stdin, or -e <source>"))
		return 2
	}

	var path string
	if len(paths) > 0 {
		path = paths[0]
		if legacy && !expressionSet && !slices.Contains(rawArguments, "--") {
			if suggestion, ok := suggestCommand(path); ok {
				report.fail("usage", "", unknownCommandError(path, suggestion))
				return 2
			}
		}
	}
	if command == "compile" && opts.outputPath == "" {
		report.fail("usage", "", errors.New("compile requires -o <output.luac>"))
		return 2
	}
	if command == "test" {
		if opts.casesPath == "" {
			report.fail("usage", "", errors.New("test requires --cases <cases.json>"))
			return 2
		}
		if !expressionSet && path == "-" && opts.casesPath == "-" {
			report.fail("usage", "", errors.New("stdin can supply either Lua source or test cases"))
			return 2
		}
	}

	allowBinary := !expressionSet && (command == "run" || command == "test")
	name, source, isBinary, err := loadInput(input, path, opts.expression, expressionSet, opts.limits.MaxSourceBytes, allowBinary)
	if err != nil {
		report.fail("read_source", name, err)
		return 1
	}
	report.Source = &sourceReport{File: name, Bytes: len(source)}

	var chunk *luascript.Chunk
	if isBinary {
		chunk, err = luascript.LoadChunk(source)
		if err != nil {
			report.fail("invalid_chunk", name, err)
			return 1
		}
	} else {
		chunk, err = luascript.Compile(name, source, luascript.CompileOptions{
			MaxSourceBytes: opts.limits.MaxSourceBytes,
			ReservedGlobal: opts.reservedGlobal,
		})
		if err != nil {
			report.fail("compile_error", name, err)
			return 1
		}
	}
	switch command {
	case "check":
		if opts.moduleRoot != "" {
			compileOptions := luascript.CompileOptions{
				MaxSourceBytes: opts.limits.MaxSourceBytes,
				ReservedGlobal: opts.reservedGlobal,
			}
			if failCode, failFile, checkErr := checkModuleRoot(opts.moduleRoot, compileOptions); checkErr != nil {
				report.fail(failCode, failFile, checkErr)
				return 1
			}
		}
		return 0
	case "compile":
		return executeCompile(chunk, opts, report)
	case "test":
		return executeTests(input, opts, chunk, report)
	default:
		return executeRun(chunk, opts, report)
	}
}

func executeCompile(chunk *luascript.Chunk, opts options, report *commandReport) int {
	encoded, err := chunk.MarshalBinary()
	if err != nil {
		report.fail("compile_error", chunk.Name(), err)
		return 1
	}
	if err := os.WriteFile(opts.outputPath, encoded, 0o644); err != nil {
		report.fail("write_output", opts.outputPath, err)
		return 1
	}
	report.Output = &sourceReport{File: opts.outputPath, Bytes: len(encoded)}
	return 0
}

func executeRun(chunk *luascript.Chunk, opts options, report *commandReport) int {
	vmOptions := luascript.VMOptions{Limits: opts.limits}
	if opts.moduleRoot != "" {
		resolver, err := newDirModuleResolver(opts.moduleRoot, luascript.CompileOptions{
			MaxSourceBytes: opts.limits.MaxSourceBytes,
			ReservedGlobal: opts.reservedGlobal,
		})
		if err != nil {
			report.fail("read_source", opts.moduleRoot, err)
			return 1
		}
		vmOptions.ModuleLoader = resolver.load
	}
	newVM := luascript.NewVM
	if opts.strict {
		newVM = luascript.NewStrictVM
	}
	instance, err := newVM(vmOptions)
	if err != nil {
		report.fail("runtime_error", chunk.Name(), err)
		return 1
	}
	result, err := instance.Eval(chunk, luascript.CallOptions{
		RandomSeed: opts.seed,
		Profile:    opts.profile,
	})
	seed := result.RandomSeed
	report.Seed = &seed
	report.Usage = usageReport(result.Usage)
	report.Profile = profileReport(result.Profile)
	if err != nil {
		report.fail("runtime_error", chunk.Name(), err)
		return 1
	}
	if !opts.json {
		report.plainValues = result.Values
		return 0
	}
	returns, err := encodeValues(result.Values)
	if err != nil {
		report.fail("unsupported_value", chunk.Name(), err)
		return 1
	}
	report.Returns = &returns
	return 0
}

func printVersion(output io.Writer) {
	_, _ = fmt.Fprintf(output, "luascript %s (commit %s, built %s)\n", version, commit, date)
}

func loadInput(input io.Reader, path, expression string, expressionSet bool, sourceLimit int, allowBinary bool) (string, []byte, bool, error) {
	if expressionSet {
		if len(expression) > sourceLimit {
			return "<expr>", nil, false, sourceTooLarge(sourceLimit)
		}
		return "<expr>", []byte(expression), false, nil
	}
	if path == "-" {
		data, isBinary, err := readInput(input, sourceLimit, allowBinary)
		return "<stdin>", data, isBinary, err
	}
	file, err := os.Open(path)
	if err != nil {
		return path, nil, false, err
	}
	defer func() { _ = file.Close() }()
	data, isBinary, err := readInput(file, sourceLimit, allowBinary)
	return path, data, isBinary, err
}

func readInput(input io.Reader, sourceLimit int, allowBinary bool) ([]byte, bool, error) {
	if !allowBinary {
		source, err := readSource(input, sourceLimit)
		return source, false, err
	}
	var prefix [4]byte
	n, err := io.ReadFull(input, prefix[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, false, err
	}
	if n == len(code.BinaryMagic) && bytes.Equal(prefix[:], code.BinaryMagic[:]) {
		restLimit := luascript.DefaultMaxChunkBytes - n
		rest, err := readBounded(input, restLimit, func() error {
			return fmt.Errorf("%w: chunk exceeds %d bytes", luascript.ErrInvalidChunk, luascript.DefaultMaxChunkBytes)
		})
		if err != nil {
			return nil, true, err
		}
		combined := make([]byte, n+len(rest))
		copy(combined, prefix[:n])
		copy(combined[n:], rest)
		return combined, true, nil
	}
	if n > sourceLimit {
		return nil, false, sourceTooLarge(sourceLimit)
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return append([]byte(nil), prefix[:n]...), false, nil
	}
	rest, err := readSource(input, sourceLimit-n)
	if err != nil {
		return nil, false, err
	}
	combined := make([]byte, n+len(rest))
	copy(combined, prefix[:n])
	copy(combined[n:], rest)
	return combined, false, nil
}

func readSource(input io.Reader, limit int) ([]byte, error) {
	return readBounded(input, limit, func() error {
		return sourceTooLarge(limit)
	})
}

func readBounded(input io.Reader, limit int, onTooLarge func() error) ([]byte, error) {
	reader := &io.LimitedReader{R: input, N: int64(limit)}
	source, err := io.ReadAll(reader)
	if err != nil || reader.N > 0 {
		return source, err
	}
	// Probe one more byte without overflowing limit+1 or buffering excess source.
	var probe [1]byte
	n, err := io.ReadFull(input, probe[:])
	if n != 0 {
		return nil, onTooLarge()
	}
	if err == io.EOF {
		err = nil
	}
	return source, err
}

func sourceTooLarge(limit int) error {
	return fmt.Errorf("%w: limit %d bytes", luascript.ErrSourceTooLarge, limit)
}

func renderReport(report commandReport, asJSON bool, exitCode int, output, stderr io.Writer) int {
	if asJSON {
		if err := json.NewEncoder(output).Encode(report); err != nil {
			_, _ = fmt.Fprintf(stderr, "luascript: writing report: %v\n", err)
			return 1
		}
		return exitCode
	}
	if err := report.writeText(output, stderr); err != nil {
		_, _ = fmt.Fprintf(stderr, "luascript: writing report: %v\n", err)
		return 1
	}
	return exitCode
}
