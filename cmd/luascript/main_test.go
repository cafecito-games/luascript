package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRunRequiresInput(t *testing.T) {
	exitCode := run(nil)
	assert.Equal(t, 1, exitCode)
}

func TestRunRejectsInvalidFlag(t *testing.T) {
	exitCode := run([]string{"--unknown-flag"})
	assert.Equal(t, 2, exitCode)
}

func TestRunRejectsOversizedExpression(t *testing.T) {
	exitCode := run([]string{"--max-source-bytes", "4", "-e", "return 12345"})
	assert.Equal(t, 1, exitCode)
}

func TestRunExecutesExpression(t *testing.T) {
	exitCode := run([]string{"-e", "return 40 + 2"})
	assert.Equal(t, 0, exitCode)
}

func TestRunPrintsVersion(t *testing.T) {
	exitCode := run([]string{"-version"})
	assert.Equal(t, 0, exitCode)
}

func TestPrintVersionReportsBuildInformation(t *testing.T) {
	var output strings.Builder
	printVersion(&output)
	assert.Equal(t, "luascript dev (commit none, built unknown)\n", output.String())
}
