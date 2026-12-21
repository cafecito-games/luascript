package main

import (
	"bytes"
	"debug/buildinfo"
	"debug/elf"
	"debug/macho"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/headless/parity"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

var (
	binaryFlag = flag.String("luascript", "", "path of a luascript binary to replay, smoke test and measure instead of building one")
	distFlag   = flag.String("dist", "", "GoReleaser dist directory whose binaries are verified instead of cross-building them")
)

// buildIdentity is the build metadata a binary reports. An empty field is
// one the verification has no expectation for.
type buildIdentity struct {
	version, commit, date string
	// revision is the full commit that the reported commit abbreviates,
	// for a build whose abbreviation is chosen by the release tooling.
	revision string
}

// shortRevisionLength is the least a commit abbreviation holds.
const shortRevisionLength = 7

// verificationIdentity is injected into the binaries the tests build, so
// that what a binary reports can be told apart from the defaults.
var verificationIdentity = buildIdentity{version: "0.0.0-verification", commit: "0123abc", date: "2026-01-02T03:04:05Z"}

type releaseTarget struct {
	goos, goarch string
}

func (target releaseTarget) String() string {
	return target.goos + "/" + target.goarch
}

func (target releaseTarget) native() bool {
	return target.goos == runtime.GOOS && target.goarch == runtime.GOARCH
}

// releaseTargets are the platforms the language server contract ships a
// binary for.
var releaseTargets = []releaseTarget{
	{"darwin", "amd64"},
	{"darwin", "arm64"},
	{"linux", "amd64"},
	{"linux", "arm64"},
}

// darwinSystemLibraries are the libraries a Darwin binary may load. Both
// ship with the operating system, and the Go standard library imports them
// for every program that uses package os: libSystem for system calls and
// libresolv through internal/syscall/unix. Anything else is a new platform
// dependency and has to be argued for here.
var darwinSystemLibraries = []string{"/usr/lib/libSystem.B.dylib", "/usr/lib/libresolv.9.dylib"}

// buildRelease compiles the command line for a target the way
// .goreleaser.yaml does and returns the binary's path.
func buildRelease(tb testing.TB, target releaseTarget, identity buildIdentity) string {
	tb.Helper()
	name := "luascript"
	if target.goos == "windows" {
		name += ".exe"
	}
	path := filepath.Join(tb.TempDir(), name)
	linkerFlags := fmt.Sprintf("-s -w -X main.version=%s -X main.commit=%s -X main.date=%s", identity.version, identity.commit, identity.date)
	build := exec.Command("go", "build", "-trimpath", "-ldflags", linkerFlags, "-o", path, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+target.goos, "GOARCH="+target.goarch)
	output, err := build.CombinedOutput()
	require.NoError(tb, err, "building %s: %s", target, output)
	return path
}

// nativeBinary returns a binary this machine can execute: the one named by
// -luascript, whose identity is not known in advance, the one GoReleaser
// built for this platform when -dist names its output, or a fresh release
// build.
func nativeBinary(tb testing.TB) (string, buildIdentity) {
	tb.Helper()
	if *binaryFlag != "" {
		path, err := filepath.Abs(*binaryFlag)
		require.NoError(tb, err)
		return path, buildIdentity{}
	}
	if *distFlag != "" {
		distributed, identity := distributedBinaries(tb, *distFlag)
		path := distributed[releaseTarget{runtime.GOOS, runtime.GOARCH}]
		require.NotEmpty(tb, path, "the dist directory holds no binary for this platform")
		return path, identity
	}
	return buildRelease(tb, releaseTarget{runtime.GOOS, runtime.GOARCH}, verificationIdentity), verificationIdentity
}

// linkage is what a binary asks of the system that loads it.
type linkage struct {
	format       string
	architecture string
	// interpreter is the dynamic loader an ELF binary requests.
	interpreter string
	// dynamic reports a dynamic section or, for Mach-O, any load command
	// for a library.
	dynamic   bool
	libraries []string
}

func (found linkage) String() string {
	switch {
	case !found.dynamic:
		return fmt.Sprintf("%s %s, statically linked, no interpreter, no libraries", found.format, found.architecture)
	case found.interpreter != "":
		return fmt.Sprintf("%s %s, interpreter %s, libraries %v", found.format, found.architecture, found.interpreter, found.libraries)
	default:
		return fmt.Sprintf("%s %s, libraries %v", found.format, found.architecture, found.libraries)
	}
}

// inspectLinkage reads the headers of a binary. It runs nothing, so it
// works for every target on any host.
func inspectLinkage(path string) (linkage, error) {
	if file, err := elf.Open(path); err == nil {
		defer func() { _ = file.Close() }()
		return inspectELF(file)
	}
	if file, err := macho.Open(path); err == nil {
		defer func() { _ = file.Close() }()
		return inspectMachO(file)
	}
	return linkage{}, fmt.Errorf("%s is neither an ELF nor a thin Mach-O binary", path)
}

func inspectELF(file *elf.File) (linkage, error) {
	found := linkage{format: "ELF", architecture: file.Machine.String()}
	switch file.Machine {
	case elf.EM_X86_64:
		found.architecture = "amd64"
	case elf.EM_AARCH64:
		found.architecture = "arm64"
	}
	for _, program := range file.Progs {
		switch program.Type {
		case elf.PT_DYNAMIC:
			found.dynamic = true
		case elf.PT_INTERP:
			found.dynamic = true
			data := make([]byte, program.Filesz)
			if _, err := program.ReadAt(data, 0); err != nil {
				return linkage{}, fmt.Errorf("reading the interpreter: %w", err)
			}
			found.interpreter = string(bytes.TrimRight(data, "\x00"))
		}
	}
	if file.Section(".dynamic") != nil {
		found.dynamic = true
	}
	libraries, err := file.ImportedLibraries()
	if err != nil {
		return linkage{}, fmt.Errorf("reading the imported libraries: %w", err)
	}
	found.libraries = libraries
	found.dynamic = found.dynamic || len(libraries) > 0
	return found, nil
}

func inspectMachO(file *macho.File) (linkage, error) {
	found := linkage{format: "Mach-O", architecture: file.Cpu.String()}
	switch file.Cpu {
	case macho.CpuAmd64:
		found.architecture = "amd64"
	case macho.CpuArm64:
		found.architecture = "arm64"
	}
	libraries, err := file.ImportedLibraries()
	if err != nil {
		return linkage{}, fmt.Errorf("reading the imported libraries: %w", err)
	}
	found.libraries = libraries
	found.dynamic = len(libraries) > 0
	return found, nil
}

// distributedBinaries returns the binaries of a GoReleaser dist directory
// by target, with the identity GoReleaser built them under.
func distributedBinaries(t testing.TB, dist string) (map[releaseTarget]string, buildIdentity) {
	t.Helper()
	dist, err := filepath.Abs(dist)
	require.NoError(t, err)
	var metadata struct {
		Version string `json:"version"`
		Commit  string `json:"commit"`
	}
	readJSONFile(t, filepath.Join(dist, "metadata.json"), &metadata)
	require.NotEmpty(t, metadata.Version, "metadata.json names no version")
	require.GreaterOrEqual(t, len(metadata.Commit), shortRevisionLength, "metadata.json names no commit")

	var artifacts []struct {
		Path string `json:"path"`
		Goos string `json:"goos"`
		Arch string `json:"goarch"`
		Type string `json:"type"`
	}
	readJSONFile(t, filepath.Join(dist, "artifacts.json"), &artifacts)
	binaries := map[releaseTarget]string{}
	for _, artifact := range artifacts {
		if artifact.Type != "Binary" {
			continue
		}
		target := releaseTarget{artifact.Goos, artifact.Arch}
		_, duplicate := binaries[target]
		require.False(t, duplicate, "artifacts.json lists two binaries for %s", target)
		path := artifact.Path
		if !filepath.IsAbs(path) {
			// GoReleaser records paths relative to the directory it ran in.
			path = filepath.Join(filepath.Dir(dist), path)
		}
		binaries[target] = path
	}
	// The linker flags of .goreleaser.yaml inject an abbreviation of the
	// commit, whose length GoReleaser takes from git, and the commit's own
	// date, which metadata.json does not hold and the repository does.
	return binaries, buildIdentity{version: metadata.Version, revision: metadata.Commit, date: commitDate(t, metadata.Commit)}
}

// commitDate returns when a commit of this repository was made, formatted
// as GoReleaser's CommitDate is. A dist directory can only be verified from
// a checkout that holds the commit it was built from.
func commitDate(t testing.TB, revision string) string {
	t.Helper()
	output, err := exec.Command("git", "show", "--no-patch", "--format=%ct", revision+"^{commit}").Output()
	require.NoError(t, err, "reading the date of commit %s from this checkout", revision)
	seconds, err := strconv.ParseInt(strings.TrimSpace(string(output)), 10, 64)
	require.NoError(t, err)
	return time.Unix(seconds, 0).UTC().Format(time.RFC3339)
}

func readJSONFile(t testing.TB, path string, value any) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, value), path)
}

// The release configuration has to keep building what this file verifies:
// the four targets, without cgo, with the build identity injected.
func TestReleaseConfigurationBuildsTheVerifiedTargets(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", ".goreleaser.yaml"))
	require.NoError(t, err)
	configuration := string(data)
	for _, required := range []string{
		"CGO_ENABLED=0",
		"- -trimpath",
		"-s -w",
		"-X main.version={{ .Version }}",
		"-X main.commit={{ .ShortCommit }}",
		"-X main.date={{ .CommitDate }}",
		"main: ./cmd/luascript",
	} {
		assert.Contains(t, configuration, required)
	}
	for _, target := range releaseTargets {
		assert.Contains(t, configuration, "- "+target.goos)
		assert.Contains(t, configuration, "- "+target.goarch)
	}
}

// Every release target builds without cgo and asks nothing of its system
// beyond what the operating system itself ships. The binary this machine
// can execute is also run, and has to report one build identity from
// describe, --version and the language server. A binary for another
// platform is inspected and never executed, which the log says.
//
// With -dist the binaries GoReleaser built are verified instead of fresh
// builds.
func TestReleaseBinariesAreSelfContained(t *testing.T) {
	if testing.Short() {
		t.Skip("cross-builds the command line")
	}
	var distributed map[releaseTarget]string
	identity := verificationIdentity
	if *distFlag != "" {
		distributed, identity = distributedBinaries(t, *distFlag)
	}
	for _, target := range releaseTargets {
		t.Run(target.goos+"_"+target.goarch, func(t *testing.T) {
			t.Parallel()
			var path string
			if distributed != nil {
				path = distributed[target]
				require.NotEmpty(t, path, "the dist directory holds no binary for %s", target)
			} else {
				path = buildRelease(t, target, identity)
			}

			found, err := inspectLinkage(path)
			require.NoError(t, err)
			assert.Equal(t, target.goarch, found.architecture)
			switch target.goos {
			case "linux":
				assert.Equal(t, "ELF", found.format)
				assert.False(t, found.dynamic, "a Linux binary must be statically linked: %s", found)
				assert.Empty(t, found.interpreter)
				assert.Empty(t, found.libraries)
			case "darwin":
				assert.Equal(t, "Mach-O", found.format)
				assert.Contains(t, found.libraries, darwinSystemLibraries[0])
				for _, library := range found.libraries {
					assert.Contains(t, darwinSystemLibraries, library, "a new platform dependency")
				}
			}

			information, err := buildinfo.ReadFile(path)
			require.NoError(t, err)
			settings := map[string]string{}
			for _, setting := range information.Settings {
				settings[setting.Key] = setting.Value
			}
			assert.Equal(t, "github.com/cafecito-games/luascript/cmd/luascript", information.Path)
			assert.Equal(t, "0", settings["CGO_ENABLED"])
			assert.Equal(t, target.goos, settings["GOOS"])
			assert.Equal(t, target.goarch, settings["GOARCH"])
			assert.Equal(t, "true", settings["-trimpath"])

			// The identity is linked into every binary as plain text, which
			// is all that can be said about one that cannot run here.
			contents, err := os.ReadFile(path)
			require.NoError(t, err)
			embeddedCommit := identity.commit
			if identity.revision != "" {
				embeddedCommit = identity.revision[:shortRevisionLength]
			}
			for _, embedded := range []string{identity.version, embeddedCommit, identity.date} {
				require.NotEmpty(t, embedded, "the expected build identity is incomplete")
				assert.True(t, bytes.Contains(contents, []byte(embedded)), "the binary does not embed %q", embedded)
			}

			executed := "not executed: this host is " + runtime.GOOS + "/" + runtime.GOARCH
			if target.native() {
				reported := smokeTest(t, path, identity)
				executed = fmt.Sprintf("executed: reports version %s, commit %s, built %s", reported.version, reported.commit, reported.date)
			}
			t.Logf("%s: %s; %s %s; %d bytes; %s", target, found, information.GoVersion, "CGO_ENABLED="+settings["CGO_ENABLED"], len(contents), executed)
		})
	}
}

// The binary named by -luascript, or a fresh release build, runs on this
// machine and reports one build identity everywhere.
func TestNativeBinaryReportsOneBuildIdentity(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the command line")
	}
	path, identity := nativeBinary(t)
	found, err := inspectLinkage(path)
	require.NoError(t, err)
	reported := smokeTest(t, path, identity)
	t.Logf("%s on %s/%s: %s; reports version %s, commit %s, built %s",
		path, runtime.GOOS, runtime.GOARCH, found, reported.version, reported.commit, reported.date)
}

// smokeTest executes a binary: it describes itself, prints its version,
// runs Lua and serves a language server session, and every one of them has
// to report the same build identity, which is the expected one where a
// field of it is known.
func smokeTest(t *testing.T, path string, expected buildIdentity) buildIdentity {
	t.Helper()
	launch := parity.Binary(path)
	execute := func(stdin string, arguments ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code, err := launch(arguments, strings.NewReader(stdin), &stdout, &stderr)
		require.NoError(t, err, "running %s %v", path, arguments)
		require.Zero(t, code, "%v: %s", arguments, stderr.String())
		return stdout.String()
	}

	var described commandReport
	require.NoError(t, json.Unmarshal([]byte(execute("", "describe", "--json")), &described))
	require.NotNil(t, described.Capabilities)
	reported := buildIdentity{
		version: described.Capabilities.Version,
		commit:  described.Capabilities.Commit,
		date:    described.Capabilities.BuildDate,
	}
	for _, field := range []struct{ name, expected, reported string }{
		{"version", expected.version, reported.version},
		{"commit", expected.commit, reported.commit},
		{"build date", expected.date, reported.date},
	} {
		assert.NotEmpty(t, field.reported, "describe reports no %s", field.name)
		if field.expected != "" {
			assert.Equal(t, field.expected, field.reported, "describe reports another %s", field.name)
		}
	}
	if expected.revision != "" {
		assert.GreaterOrEqual(t, len(reported.commit), shortRevisionLength, "describe reports commit %q", reported.commit)
		assert.True(t, strings.HasPrefix(expected.revision, reported.commit), "describe reports commit %q, which does not abbreviate %s", reported.commit, expected.revision)
	}

	assert.Equal(t,
		fmt.Sprintf("luascript %s (commit %s, built %s)\n", reported.version, reported.commit, reported.date),
		execute("", "--version"))
	assert.Equal(t, "3\n", execute("", "-e", "return 1 + 2"))

	session, err := lsptest.Transcript(
		initializeRequest(nil),
		lsptest.RequestMessage(2, "shutdown", nil),
		lsptest.NotificationMessage("exit", nil),
	)
	require.NoError(t, err)
	messages, err := lsptest.ReadMessages(strings.NewReader(execute(string(session), "lsp")))
	require.NoError(t, err)
	var initialized struct {
		ServerInfo struct {
			Version string `json:"version"`
		} `json:"serverInfo"`
		Capabilities struct {
			Experimental struct {
				LuaScript lsp.ExperimentalCapabilities `json:"luascript"`
			} `json:"experimental"`
		} `json:"capabilities"`
	}
	require.NoError(t, json.Unmarshal(response(t, messages, "1").Result, &initialized))
	assert.Equal(t, reported.version, initialized.ServerInfo.Version, "the server reports another version than describe")
	assert.Equal(t, reported.commit, initialized.Capabilities.Experimental.LuaScript.Commit, "the server reports another commit than describe")
	return reported
}

func TestLinkageInspectionRejectsWhatIsNoBinary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "luascript")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\nexec lua \"$@\"\n"), 0o600))
	_, err := inspectLinkage(path)
	require.ErrorContains(t, err, "neither an ELF nor a thin Mach-O binary")
	_, err = inspectLinkage(filepath.Join(t.TempDir(), "missing"))
	require.Error(t, err)
}

// A dynamically linked binary is what the Linux assertions exist to catch,
// so the inspection has to see one for what it is.
func TestLinkageInspectionSeesADynamicBinary(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("looks for a dynamically linked ELF binary")
	}
	for _, candidate := range []string{"/bin/sh", "/usr/bin/env"} {
		found, err := inspectLinkage(candidate)
		if err != nil || !found.dynamic {
			continue
		}
		assert.NotEmpty(t, found.interpreter, candidate)
		assert.NotEmpty(t, found.libraries, candidate)
		return
	}
	t.Skip("this host has no dynamically linked /bin/sh or /usr/bin/env")
}
