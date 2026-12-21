package analysis

import (
	"fmt"
	"strconv"
)

// ValidationError reports the first defect found in a profile, a document
// context or a host surface being converted. Path locates the offending value
// with a JSONPath-style expression rooted at "$", and Reason explains why the
// value was rejected.
//
// Go declarations and JSON input report the same paths, so a host can surface
// the error against either form.
type ValidationError struct {
	// Document is "profile", "context" or "host surface".
	Document string
	Path     string
	Reason   string
}

func (failure *ValidationError) Error() string {
	return fmt.Sprintf("%s: %s: %s", failure.Document, failure.Path, failure.Reason)
}

const rootPath = "$"

// memberPath extends a path with an object key. Keys that are not plain
// identifiers are quoted so a key containing a dot stays unambiguous.
func memberPath(parent, key string) string {
	if isPlainKey(key) {
		return parent + "." + key
	}
	return parent + "[" + strconv.Quote(key) + "]"
}

func elementPath(parent string, index int) string {
	return parent + "[" + strconv.Itoa(index) + "]"
}

func isPlainKey(key string) bool {
	if key == "" {
		return false
	}
	for index := 0; index < len(key); index++ {
		character := key[index]
		switch {
		case character == '_',
			character >= 'a' && character <= 'z',
			character >= 'A' && character <= 'Z':
		case character >= '0' && character <= '9':
			if index == 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}
