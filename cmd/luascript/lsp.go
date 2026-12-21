package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/lsp"
)

// runLanguageServer serves one LSP session over input and output. In this
// mode output carries protocol messages only: usage errors, the reason a
// profile was rejected and the server's log all go to stderr.
func runLanguageServer(arguments []string, input io.Reader, output, stderr io.Writer) int {
	var opts options
	var flagOutput bytes.Buffer
	flags := newFlagSet("lsp", false, &opts, &flagOutput)
	arguments, _ = intersperseFlags(flags, arguments)
	if err := flags.Parse(arguments); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.Copy(output, &flagOutput)
			return 0
		}
		_, _ = fmt.Fprintf(stderr, "luascript: lsp: %v\n", err)
		return 2
	}
	profileGiven := false
	flags.Visit(func(option *flag.Flag) { profileGiven = profileGiven || option.Name == "profile" })
	switch {
	case flags.NArg() != 0:
		_, _ = fmt.Fprintln(stderr, "luascript: lsp takes no positional arguments")
		return 2
	case profileGiven && opts.profilePath == "":
		_, _ = fmt.Fprintln(stderr, "luascript: lsp: --profile needs a file path")
		return 2
	case opts.profilePath == "-":
		_, _ = fmt.Fprintln(stderr, "luascript: lsp: --profile cannot read stdin, which carries the protocol; name a file")
		return 2
	}

	serverOptions := lsp.Options{Version: version, Commit: commit, Log: stderr}
	if profileGiven {
		// An unusable profile does not stop the process: the client learns
		// why from the failure of its initialize request, and the session
		// serves nothing in the meantime.
		serverOptions.Profile, serverOptions.ProfileError = readProfileFile(opts.profilePath)
		if serverOptions.ProfileError != nil {
			_, _ = fmt.Fprintf(stderr, "luascript: lsp: %v\n", serverOptions.ProfileError)
		}
	}
	server, err := lsp.NewServer(serverOptions)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "luascript: %v\n", err)
		return 1
	}
	if err := server.Serve(context.Background(), input, output); err != nil {
		_, _ = fmt.Fprintf(stderr, "luascript: %v\n", err)
		return 1
	}
	return 0
}

// readProfileFile reads the one file the server is told to read.
func readProfileFile(path string) (*analysis.ValidatedProfile, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("reading the profile: %w", err)
	}
	defer func() { _ = file.Close() }()
	profile, err := analysis.ReadProfile(file)
	if err != nil {
		return nil, fmt.Errorf("profile %s: %w", path, err)
	}
	return profile, nil
}
