//go:build !unix

package lsp_test

import "testing"

func makeFIFO(t *testing.T, _ string) {
	t.Helper()
	t.Skip("named pipes need a Unix file system")
}
