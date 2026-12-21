package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/headless"
	"github.com/cafecito-games/luascript/pkg/lsp"
)

// Exit codes of the headless queries. A query that ran exits 0 whatever it
// found.
const (
	exitOperationalFailure = 1
	exitInvalidInput       = 2
)

// maxQuerySourceBytes bounds the source a headless query reads. It is the
// largest message the language server accepts by default, so any text a
// client could open there can be asked about here. The analysis applies the
// active source limit itself and reports text over it as source-limit.
var maxQuerySourceBytes = lsp.DefaultLimits().MaxMessageBytes

func queryNames() []string {
	queries := headless.Queries()
	names := make([]string, len(queries))
	for index, query := range queries {
		names[index] = query.Name
	}
	return names
}

func queryUsage(query headless.Query) string {
	var inputs strings.Builder
	if query.Cursor {
		inputs.WriteString(" --offset <bytes>")
	}
	if query.URI {
		inputs.WriteString(" [--uri <uri>]")
	}
	for _, argument := range query.Arguments {
		usage := "--" + argument.Flag
		if argument.Kind != headless.ArgumentBoolean {
			usage += " <" + argument.Kind.String() + ">"
		}
		if !argument.Required {
			usage = "[" + usage + "]"
		}
		inputs.WriteString(" " + usage)
	}
	return fmt.Sprintf("Usage: luascript %s [--json] [--profile <profile.json>] [--context <context.json>]%s <script.lua | ->\n%s",
		query.Name, inputs.String(), query.Summary)
}

// defineQueryArguments gives each argument a query declares its flag. The
// flag set holds the values, which queryArguments reads back.
func defineQueryArguments(flags *flag.FlagSet, query headless.Query) {
	for _, argument := range query.Arguments {
		switch argument.Kind {
		case headless.ArgumentString:
			flags.String(argument.Flag, "", argument.Summary)
		case headless.ArgumentBoolean:
			flags.Bool(argument.Flag, false, argument.Summary)
		case headless.ArgumentInteger, headless.ArgumentOffset:
			flags.Int(argument.Flag, 0, argument.Summary)
		case headless.ArgumentOffsets:
			flags.Var(&offsetList{allowEmpty: !argument.Required}, argument.Flag, argument.Summary)
		}
	}
}

// offsetList is the value of a flag that takes byte offsets separated by
// commas. A flag given again replaces the list.
type offsetList struct {
	offsets    []int
	allowEmpty bool
}

func (list *offsetList) String() string {
	written := make([]string, len(list.offsets))
	for index, offset := range list.offsets {
		written[index] = strconv.Itoa(offset)
	}
	return strings.Join(written, ",")
}

func (list *offsetList) Set(text string) error {
	if text == "" && list.allowEmpty {
		list.offsets = []int{}
		return nil
	}
	parts := strings.Split(text, ",")
	offsets := make([]int, len(parts))
	for index, part := range parts {
		offset, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil {
			return fmt.Errorf("%q is not a byte offset; give integers separated by commas", part)
		}
		offsets[index] = offset
	}
	list.offsets = offsets
	return nil
}

func (list *offsetList) Get() any { return list.offsets }

// queryArguments collects the arguments whose flags were given. A flag left
// out leaves its argument absent, which is an error only when the query
// requires it.
func queryArguments(query headless.Query, flags *flag.FlagSet, given map[string]bool) (headless.Arguments, error) {
	arguments := headless.Arguments{}
	for _, argument := range query.Arguments {
		if !given[argument.Flag] {
			if argument.Required {
				return nil, invalidInput("--%s is required: %s", argument.Flag, argument.Summary)
			}
			continue
		}
		value, readable := flags.Lookup(argument.Flag).Value.(flag.Getter)
		if !readable {
			return nil, fmt.Errorf("the flag --%s holds no readable value", argument.Flag)
		}
		arguments[argument.Name] = value.Get()
	}
	return arguments, nil
}

// invalidInputError marks a failure the caller fixes by changing what it
// passed, as opposed to one of the machine the command ran on.
type invalidInputError struct{ reason error }

func (failure *invalidInputError) Error() string { return failure.reason.Error() }
func (failure *invalidInputError) Unwrap() error { return failure.reason }

func invalidInput(format string, arguments ...any) error {
	return &invalidInputError{reason: fmt.Errorf(format, arguments...)}
}

// runQuery answers one headless query. Standard output carries the raw
// JSON result and nothing else, so it is empty unless the query ran, and
// every failure is one line on stderr.
func runQuery(query headless.Query, arguments []string, input io.Reader, output, stderr io.Writer) int {
	var opts options
	var flagOutput bytes.Buffer
	flags := newFlagSet(query.Name, false, &opts, &flagOutput)
	arguments, _ = intersperseFlags(flags, arguments)
	if err := flags.Parse(arguments); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.Copy(output, &flagOutput)
			return 0
		}
		return failQuery(query, stderr, invalidInput("%w", err))
	}
	result, err := answerQuery(query, opts, flags, input)
	if err != nil {
		return failQuery(query, stderr, err)
	}
	if _, err := output.Write(append(result, '\n')); err != nil {
		return failQuery(query, stderr, fmt.Errorf("writing the result: %w", err))
	}
	return 0
}

func failQuery(query headless.Query, stderr io.Writer, err error) int {
	_, _ = fmt.Fprintf(stderr, "luascript: %s: %v\n", query.Name, err)
	var invalid *invalidInputError
	if errors.As(err, &invalid) || errors.Is(err, headless.ErrInvalidInput) {
		return exitInvalidInput
	}
	return exitOperationalFailure
}

func answerQuery(query headless.Query, opts options, flags *flag.FlagSet, input io.Reader) ([]byte, error) {
	given := map[string]bool{}
	flags.Visit(func(option *flag.Flag) { given[option.Name] = true })
	switch {
	case given["json"] && !opts.json:
		return nil, invalidInput("--json=false is not supported: the result is always JSON")
	case flags.NArg() != 1:
		return nil, invalidInput("provide exactly one script path, or - for stdin")
	case query.Cursor && !given["offset"]:
		return nil, invalidInput("--offset is required: the zero-based byte offset of the cursor")
	case given["uri"] && opts.documentURI == "":
		return nil, invalidInput("--uri needs the name of the document")
	}
	arguments, err := queryArguments(query, flags, given)
	if err != nil {
		return nil, err
	}
	for _, file := range []struct{ flag, path string }{{"profile", opts.profilePath}, {"context", opts.contextPath}} {
		switch {
		case given[file.flag] && file.path == "":
			return nil, invalidInput("--%s needs a file path", file.flag)
		case file.path == "-":
			return nil, invalidInput("--%s cannot read stdin; name a file", file.flag)
		}
	}

	profile, err := queryProfile(opts.profilePath)
	if err != nil {
		return nil, err
	}
	documentContext, err := queryContext(profile, opts.contextPath)
	if err != nil {
		return nil, err
	}
	source, err := querySource(input, flags.Arg(0))
	if err != nil {
		return nil, err
	}
	return query.Answer(headless.Input{
		Source: source, Offset: opts.offset, URI: opts.documentURI, Arguments: arguments, Context: documentContext,
	})
}

// queryProfile returns the named profile, or the default profile when none
// is named. A profile that does not validate is never replaced.
func queryProfile(path string) (*analysis.ValidatedProfile, error) {
	if path == "" {
		return analysis.ValidateProfile(analysis.DefaultProfile())
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("reading the profile: %w", err)
	}
	defer func() { _ = file.Close() }()
	profile, err := analysis.ReadProfile(file)
	if err != nil {
		return nil, contractFileError("profile", path, err)
	}
	return profile, nil
}

func queryContext(profile *analysis.ValidatedProfile, path string) (*analysis.ValidatedContext, error) {
	if path == "" {
		return profile.ValidateContext(analysis.EmptyDocumentContext())
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("reading the context: %w", err)
	}
	defer func() { _ = file.Close() }()
	documentContext, err := profile.ReadContext(file)
	if err != nil {
		return nil, contractFileError("context", path, err)
	}
	return documentContext, nil
}

// contractFileError tells a document the reader rejected, which is invalid
// input, from a file that could not be read to its end.
func contractFileError(document, path string, err error) error {
	var rejected *analysis.ValidationError
	if errors.As(err, &rejected) {
		return invalidInput("%s %s: %w", document, path, err)
	}
	return fmt.Errorf("reading the %s %s: %w", document, path, err)
}

func querySource(input io.Reader, path string) ([]byte, error) {
	name := path
	if path == "-" {
		name = "<stdin>"
	} else {
		file, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("reading the source: %w", err)
		}
		defer func() { _ = file.Close() }()
		input = file
	}
	tooLarge := invalidInput("%s is over the %d bytes a query reads", name, maxQuerySourceBytes)
	source, err := readBounded(input, maxQuerySourceBytes, func() error { return tooLarge })
	switch {
	case errors.Is(err, tooLarge):
		return nil, err
	case err != nil:
		return nil, fmt.Errorf("reading the source %s: %w", name, err)
	}
	return source, nil
}
