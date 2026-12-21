package parity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/headless"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

// Interface is one way of asking a fixture's query.
type Interface struct {
	name   string
	answer func(fixture *Case) (json.RawMessage, error)
}

// Name names the interface in a failure.
func (asked Interface) Name() string { return asked.name }

// Answer returns the raw JSON result of the fixture's query.
func (asked Interface) Answer(fixture *Case) (json.RawMessage, error) {
	if asked.answer == nil {
		return nil, errors.New("parity: the zero Interface answers nothing")
	}
	return asked.answer(fixture)
}

// Go answers through headless.Query.Answer in this process.
func Go() Interface {
	return Interface{name: "go", answer: func(fixture *Case) (json.RawMessage, error) {
		documentContext, err := fixture.ValidatedContext()
		if err != nil {
			return nil, err
		}
		return fixture.Query.Answer(headless.Input{
			Source: fixture.Source, Offset: fixture.Offset, URI: fixture.URI(), Arguments: fixture.Arguments, Context: documentContext,
		})
	}}
}

// Launch runs one luascript command line to completion: the arguments after
// the program name, its standard streams, and the exit code it ended with.
// The error is for a command that could not be run at all.
type Launch func(arguments []string, stdin io.Reader, stdout, stderr io.Writer) (exitCode int, err error)

// BinaryTimeout bounds one run of a Binary.
const BinaryTimeout = 2 * time.Minute

// Binary returns a Launch that runs the program at path as a process, with
// leading placed before the arguments of each run.
func Binary(path string, leading ...string) Launch {
	return func(arguments []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
		ctx, cancel := context.WithTimeout(context.Background(), BinaryTimeout)
		defer cancel()
		command := exec.CommandContext(ctx, path, append(append([]string(nil), leading...), arguments...)...)
		command.Stdin, command.Stdout, command.Stderr = stdin, stdout, stderr
		err := command.Run()
		var exit *exec.ExitError
		if errors.As(err, &exit) && ctx.Err() == nil {
			return exit.ExitCode(), nil
		}
		return 0, err
	}
}

// CommandLine answers by running the headless subcommand of the fixture's
// query: the profile and context as files, the offset as --offset, the
// fixture's URI as --uri when the query names the document, each argument
// as the flag its declaration names, with several offsets separated by
// commas, and the source on standard input.
func CommandLine(launch Launch) Interface {
	return Interface{name: "command line", answer: func(fixture *Case) (json.RawMessage, error) {
		files, err := writeInputs(fixture, true)
		if err != nil {
			return nil, err
		}
		defer files.remove()
		arguments := []string{fixture.Query.Name, "--json", "--profile", files.profile, "--context", files.context}
		if fixture.Query.Cursor {
			arguments = append(arguments, "--offset", strconv.Itoa(fixture.Offset))
		}
		if fixture.Query.URI {
			arguments = append(arguments, "--uri", fixture.URI())
		}
		for _, declared := range fixture.Query.Arguments {
			if value, given := fixture.Arguments[declared.Name]; given {
				// The joined form keeps a value that starts with a dash from
				// being read as a flag.
				arguments = append(arguments, fmt.Sprintf("--%s=%s", declared.Flag, flagValue(value)))
			}
		}
		arguments = append(arguments, "-")
		var stdout, stderr bytes.Buffer
		exitCode, err := launch(arguments, bytes.NewReader(fixture.Source), &stdout, &stderr)
		if err != nil {
			return nil, err
		}
		if exitCode != 0 {
			return nil, fmt.Errorf("%s exited with %d: %s", fixture.Query.Name, exitCode, bytes.TrimSpace(stderr.Bytes()))
		}
		return bytes.TrimSpace(stdout.Bytes()), nil
	}}
}

// flagValue writes the value of an argument as its flag takes it.
func flagValue(value any) string {
	offsets, several := value.([]int)
	if !several {
		return fmt.Sprint(value)
	}
	written := make([]string, len(offsets))
	for index, offset := range offsets {
		written[index] = strconv.Itoa(offset)
	}
	return strings.Join(written, ",")
}

// StdioServer answers by running `lsp --profile <file>` over one complete
// session on its standard streams: a client that announces
// headless.ClientCapabilities opens the source under an opaque URI, pushes
// the fixture's context with luascript/setDocumentContext, sends the
// query's request with the params headless.Query.RequestParams builds from
// the fixture's markers and arguments, shuts down and exits.
// A code action request asks about the empty range at that position and
// sends every diagnostic of the source in its context, which is what a
// client holds once the server has published them.
func StdioServer(launch Launch) Interface {
	return Interface{name: "stdio language server", answer: func(fixture *Case) (json.RawMessage, error) {
		files, err := writeInputs(fixture, false)
		if err != nil {
			return nil, err
		}
		defer files.remove()
		return converse(fixture, func(input io.Reader, output io.Writer) error {
			var stderr bytes.Buffer
			exitCode, err := launch([]string{"lsp", "--profile", files.profile}, input, output, &stderr)
			if err == nil && exitCode != 0 {
				err = fmt.Errorf("lsp exited with %d: %s", exitCode, bytes.TrimSpace(stderr.Bytes()))
			}
			return err
		})
	}}
}

// Server answers like StdioServer through a language server of this
// process. The options configure it, except for the profile, which is the
// fixture's.
func Server(options lsp.Options) Interface {
	return Interface{name: "language server", answer: func(fixture *Case) (json.RawMessage, error) {
		documentContext, err := fixture.ValidatedContext()
		if err != nil {
			return nil, err
		}
		configured := options
		configured.Profile, configured.ProfileError = documentContext.Profile(), nil
		server, err := lsp.NewServer(configured)
		if err != nil {
			return nil, err
		}
		return converse(fixture, func(input io.Reader, output io.Writer) error {
			return server.Serve(context.Background(), input, output)
		})
	}}
}

type inputFiles struct {
	directory, profile, context string
}

func writeInputs(fixture *Case, withContext bool) (inputFiles, error) {
	directory, err := os.MkdirTemp("", "luascript-parity-")
	if err != nil {
		return inputFiles{}, err
	}
	files := inputFiles{directory: directory, profile: filepath.Join(directory, profileFile), context: filepath.Join(directory, contextFile)}
	err = os.WriteFile(files.profile, fixture.Profile, 0o600)
	if err == nil && withContext {
		err = os.WriteFile(files.context, fixture.Context, 0o600)
	}
	if err != nil {
		files.remove()
		return inputFiles{}, err
	}
	return files, nil
}

func (files inputFiles) remove() { _ = os.RemoveAll(files.directory) }

const (
	initializeID = 1
	queryID      = 2
	shutdownID   = 3
)

// converse runs one session over a transcript written ahead of time. A
// server finishes the work it accepted before it exits, so its complete
// output holds the answer: the response to the query's request, or the last
// publication for the document, which is the one computed from the pushed
// context.
func converse(fixture *Case, serve func(input io.Reader, output io.Writer) error) (json.RawMessage, error) {
	uri := fixture.URI()
	publishes := fixture.Query.Method == headless.MethodPublishDiagnostics
	sourceMap, err := analysis.NewSourceMap(fixture.Source)
	if err != nil {
		return nil, err
	}
	params, err := fixture.Query.RequestParams(uri, sourceMap, fixture.Offset, fixture.Arguments)
	if err != nil {
		return nil, err
	}
	if fixture.Query.Method == headless.MethodPrepareCallHierarchy || fixture.Query.PrepareMethod == headless.MethodPrepareCallHierarchy {
		return converseHierarchy(fixture, params, serve)
	}
	initialize := map[string]any{"capabilities": headless.ClientCapabilities()}
	if value, given := fixture.Arguments[headless.InlayTypeHintsArgument]; given {
		initialize["initializationOptions"] = map[string]any{headless.InlayTypeHintsArgument: value}
	}
	messages := []any{
		lsptest.RequestMessage(initializeID, "initialize", initialize),
		lsptest.NotificationMessage("initialized", map[string]any{}),
		lsptest.NotificationMessage("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{"uri": uri, "languageId": "lua", "version": 1, "text": string(fixture.Source)},
		}),
		lsptest.NotificationMessage(lsp.MethodSetDocumentContext, map[string]any{"uri": uri, "context": json.RawMessage(fixture.Context)}),
	}
	if !publishes {
		if fixture.Query.Method == methodCodeAction {
			held, err := heldDiagnostics(fixture)
			if err != nil {
				return nil, err
			}
			position := params["position"]
			params = map[string]any{
				"textDocument": params["textDocument"],
				"range":        map[string]any{"start": position, "end": position},
				"context":      map[string]any{"diagnostics": held},
			}
		}
		messages = append(messages, lsptest.RequestMessage(queryID, fixture.Query.Method, params))
	}
	messages = append(messages, lsptest.RequestMessage(shutdownID, "shutdown", nil), lsptest.NotificationMessage("exit", nil))
	transcript, err := lsptest.Transcript(messages...)
	if err != nil {
		return nil, err
	}
	var output bytes.Buffer
	if err := serve(bytes.NewReader(transcript), &output); err != nil {
		return nil, err
	}
	received, err := lsptest.ReadMessages(&output)
	if err != nil {
		return nil, err
	}

	var answer json.RawMessage
	answered := false
	for _, message := range received {
		switch {
		case message.IsResponse() && message.Error != nil:
			return nil, fmt.Errorf("request %s failed: %w", message.ID, message.Error)
		case message.IsResponse() && !publishes && string(message.ID) == strconv.Itoa(queryID):
			answer, answered = message.Result, true
		case message.Method == "window/showMessage":
			// The server reports a notification it did not apply this way,
			// such as a context it rejected, and then answers from the
			// state it kept.
			return nil, fmt.Errorf("the server reported: %s", message.Params)
		case publishes && message.Method == headless.MethodPublishDiagnostics:
			var publication struct {
				URI         string          `json:"uri"`
				Version     *int            `json:"version"`
				Diagnostics json.RawMessage `json:"diagnostics"`
			}
			if err := json.Unmarshal(message.Params, &publication); err != nil {
				return nil, err
			}
			if publication.URI != uri || publication.Version == nil || *publication.Version != 1 {
				return nil, fmt.Errorf("unexpected publication: %s", message.Params)
			}
			answer, answered = publication.Diagnostics, true
		}
	}
	if !answered {
		return nil, fmt.Errorf("the server sent no answer to %s in %d messages", fixture.Query.Method, len(received))
	}
	return answer, nil
}

const methodCodeAction = "textDocument/codeAction"

// heldDiagnostics returns the diagnostics a client holds for the fixture's
// source: the array the diagnose query answers with, which is the one a
// language server publishes.
func heldDiagnostics(fixture *Case) (json.RawMessage, error) {
	diagnose, found := headless.Lookup("diagnose")
	if !found {
		return nil, errors.New("parity: there is no diagnose query to take the held diagnostics from")
	}
	documentContext, err := fixture.ValidatedContext()
	if err != nil {
		return nil, err
	}
	return diagnose.Answer(headless.Input{Source: fixture.Source, Context: documentContext})
}

// Equal reports whether two JSON documents hold the same value. Arrays are
// equal only in the same order, numbers only as the same text, and objects
// whatever the order of their members.
func Equal(left, right []byte) (bool, error) {
	leftValue, err := decodeValue(left)
	if err != nil {
		return false, err
	}
	rightValue, err := decodeValue(right)
	if err != nil {
		return false, err
	}
	return reflect.DeepEqual(leftValue, rightValue), nil
}

// Verify asks every interface the fixture's query and compares each answer
// with the expected result. It reports every interface that failed or
// differed.
func Verify(fixture *Case, interfaces ...Interface) error {
	var failures []error
	for _, asked := range interfaces {
		actual, err := asked.Answer(fixture)
		if err != nil {
			failures = append(failures, fmt.Errorf("fixture %s: %s: %w", fixture.Name, asked.Name(), err))
			continue
		}
		equal, err := Equal(actual, fixture.Expected)
		if err != nil {
			failures = append(failures, fmt.Errorf("fixture %s: %s: the answer is not one JSON value: %w: %s", fixture.Name, asked.Name(), err, actual))
			continue
		}
		if !equal {
			failures = append(failures, fmt.Errorf("fixture %s: %s: the answer differs from the expected result\n got: %s\nwant: %s",
				fixture.Name, asked.Name(), compact(actual), compact(fixture.Expected)))
		}
	}
	return errors.Join(failures...)
}

func compact(document []byte) []byte {
	var compacted bytes.Buffer
	if err := json.Compact(&compacted, document); err != nil {
		return document
	}
	return compacted.Bytes()
}
