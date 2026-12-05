package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"text/tabwriter"
	"unicode/utf8"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

type commandReport struct {
	SchemaVersion int                  `json:"schema_version"`
	Command       string               `json:"command"`
	OK            bool                 `json:"ok"`
	Help          string               `json:"help,omitempty"`
	Version       *versionReport       `json:"version,omitempty"`
	Source        *sourceReport        `json:"source,omitempty"`
	Output        *sourceReport        `json:"output,omitempty"`
	Limits        *limitReport         `json:"limits,omitempty"`
	Seed          *uint64              `json:"seed,omitempty"`
	Usage         *resourceUsage       `json:"usage,omitempty"`
	Profile       []profileEntryReport `json:"profile,omitempty"`
	Returns       *[]encodedValue      `json:"returns,omitempty"`
	Diagnostics   []diagnostic         `json:"diagnostics,omitempty"`
	Cases         []caseReport         `json:"cases,omitempty"`
	Capabilities  *capabilities        `json:"capabilities,omitempty"`

	plainValues []luascript.Value
}

type versionReport struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildDate string `json:"build_date"`
}

type sourceReport struct {
	File  string `json:"file"`
	Bytes int    `json:"bytes"`
}

type limitReport struct {
	SourceBytes    int    `json:"source_bytes"`
	ExecutionUnits uint64 `json:"execution_units"`
	MemoryBytes    uint64 `json:"memory_bytes"`
}

func limitsReport(limits luascript.Limits) *limitReport {
	return &limitReport{
		SourceBytes:    limits.MaxSourceBytes,
		ExecutionUnits: limits.MaxExecutionUnits,
		MemoryBytes:    limits.MaxMemoryBytes,
	}
}

type resourceUsage struct {
	ExecutionUnits uint64 `json:"execution_units"`
	MemoryBytes    uint64 `json:"memory_bytes"`
}

func usageReport(usage luascript.Usage) *resourceUsage {
	return &resourceUsage{ExecutionUnits: usage.ExecutionUnits, MemoryBytes: usage.MemoryBytes}
}

type profileEntryReport struct {
	Source         string `json:"source"`
	Function       string `json:"function"`
	Line           int    `json:"line"`
	ExecutionUnits uint64 `json:"execution_units"`
	MemoryBytes    uint64 `json:"memory_bytes"`
}

func profileReport(entries []luascript.ProfileEntry) []profileEntryReport {
	if len(entries) == 0 {
		return nil
	}
	report := make([]profileEntryReport, len(entries))
	for i, entry := range entries {
		report[i] = profileEntryReport{
			Source:         entry.Source,
			Function:       entry.Function,
			Line:           entry.Line,
			ExecutionUnits: entry.ExecutionUnits,
			MemoryBytes:    entry.MemoryBytes,
		}
	}
	return report
}

func writeProfileTable(output io.Writer, entries []profileEntryReport, indent string) error {
	writer := tabwriter.NewWriter(output, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintf(writer, "%sSOURCE:LINE\tFUNCTION\tEXEC_UNITS\tMEM_BYTES\n", indent); err != nil {
		return err
	}
	for _, entry := range entries {
		location := entry.Source
		if entry.Line > 0 {
			location = fmt.Sprintf("%s:%d", entry.Source, entry.Line)
		}
		if _, err := fmt.Fprintf(writer, "%s%s\t%s\t%d\t%d\n", indent, location, entry.Function, entry.ExecutionUnits, entry.MemoryBytes); err != nil {
			return err
		}
	}
	return writer.Flush()
}

type diagnostic struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	File      string `json:"file,omitempty"`
	Line      int    `json:"line,omitempty"`
	Column    int    `json:"column,omitempty"`
	Traceback string `json:"traceback,omitempty"`
}

func newReport(command string) commandReport {
	return commandReport{SchemaVersion: 1, Command: command, OK: true}
}

func (report *commandReport) fail(code, file string, err error) {
	report.OK = false
	report.Diagnostics = append(report.Diagnostics, errorDiagnostic(code, file, err))
}

func errorDiagnostic(code, file string, err error) diagnostic {
	primary := primaryError(err)
	entry := diagnostic{Code: errorCode(primary, code), File: file, Message: primary.Error()}
	var compileErr *luascript.CompileError
	var limitErr *luascript.LimitError
	var runtimeErr *luascript.RuntimeError
	switch {
	case errors.As(primary, &compileErr):
		entry.File = compileErr.ChunkName
		entry.Line = compileErr.Line
		entry.Column = compileErr.Column
		entry.Message = compileErr.Message
	case errors.As(primary, &limitErr):
		if limitErr.ChunkName != "" {
			entry.File = limitErr.ChunkName
		}
		entry.Line = limitErr.Line
		entry.Traceback = limitErr.Traceback
	case errors.As(primary, &runtimeErr):
		entry.Message = runtimeErr.Message
		entry.Traceback = runtimeErr.Traceback
	}
	return entry
}

func primaryError(err error) error {
	var joined interface{ Unwrap() []error }
	for errors.As(err, &joined) {
		unwrapped := joined.Unwrap()
		if len(unwrapped) == 0 {
			break
		}
		err = unwrapped[0]
	}
	return err
}

func errorCode(err error, fallback string) string {
	switch {
	case errors.Is(err, luascript.ErrSourceTooLarge):
		return "source_too_large"
	case errors.Is(err, luascript.ErrInvalidLimits):
		return "invalid_limits"
	case errors.Is(err, luascript.ErrExecutionLimitExceeded):
		return "execution_limit_exceeded"
	case errors.Is(err, luascript.ErrMemoryLimitExceeded):
		return "memory_limit_exceeded"
	case errors.Is(err, luascript.ErrNotCallable):
		return "not_callable"
	case errors.Is(err, luascript.ErrNestingTooDeep):
		return "nesting_too_deep"
	case errors.Is(err, luascript.ErrUnsupportedValue):
		return "unsupported_value"
	case errors.Is(err, luascript.ErrInvalidChunk):
		return "invalid_chunk"
	case errors.Is(err, luascript.ErrUnsupportedChunkVersion):
		return "unsupported_chunk_version"
	default:
		return fallback
	}
}

func (entry diagnostic) writeText(output io.Writer, prefix string) error {
	location := entry.File
	if entry.Line > 0 {
		location += ":" + strconv.Itoa(entry.Line)
		if entry.Column > 0 {
			location += ":" + strconv.Itoa(entry.Column)
		}
	}
	if location != "" {
		location += ": "
	}
	if _, err := fmt.Fprintf(output, "%s%s%s\n", prefix, location, entry.Message); err != nil {
		return err
	}
	if entry.Traceback != "" {
		_, err := fmt.Fprintln(output, entry.Traceback)
		return err
	}
	return nil
}

func (report commandReport) writeText(output, stderr io.Writer) error {
	if report.Help != "" {
		_, err := io.WriteString(output, report.Help)
		return err
	}
	for _, entry := range report.Diagnostics {
		if err := entry.writeText(stderr, "luascript: "); err != nil {
			return err
		}
	}
	if report.Capabilities != nil {
		return report.Capabilities.writeText(output)
	}
	for _, result := range report.Cases {
		status := "PASS"
		if !result.OK {
			status = "FAIL"
		}
		if _, err := fmt.Fprintf(output, "%s %s (%d execution units, %d memory bytes)\n",
			status, result.Name, result.Usage.ExecutionUnits, result.Usage.MemoryBytes); err != nil {
			return err
		}
		for _, entry := range result.Diagnostics {
			if err := entry.writeText(stderr, "  "); err != nil {
				return err
			}
		}
		if len(result.Profile) > 0 {
			if err := writeProfileTable(output, result.Profile, "  "); err != nil {
				return err
			}
		}
	}
	for _, value := range report.plainValues {
		if _, err := fmt.Fprintln(output, textValue(value)); err != nil {
			return err
		}
	}
	if len(report.Profile) > 0 {
		if err := writeProfileTable(output, report.Profile, ""); err != nil {
			return err
		}
	}
	return nil
}

func textValue(value luascript.Value) any {
	switch value.Kind() {
	case luascript.KindBool:
		item, _ := value.AsBool()
		return item
	case luascript.KindInt:
		item, _ := value.AsInt()
		return item
	case luascript.KindFloat:
		item, _ := value.AsFloat()
		return item
	case luascript.KindString:
		item, _ := value.AsString()
		return item
	case luascript.KindHandle:
		handle, _ := value.AsHandle()
		return fmt.Sprintf("handle(%s)", handle.Type)
	case luascript.KindUnsupported:
		if luaType, ok := value.UnsupportedType(); ok && luaType != "" {
			return luaType
		}
		return value.Kind()
	default:
		return value.Kind()
	}
}

type encodedValue struct {
	Type     string `json:"type"`
	Value    any    `json:"value"`
	Encoding string `json:"encoding,omitempty"`
}

func encodeValues(values []luascript.Value) ([]encodedValue, error) {
	encoded := make([]encodedValue, len(values))
	for i, value := range values {
		item, err := encodeValue(value)
		if err != nil {
			return nil, fmt.Errorf("value %d: %w", i+1, err)
		}
		encoded[i] = item
	}
	return encoded, nil
}

func encodeValue(value luascript.Value) (encodedValue, error) {
	item := encodedValue{Type: value.Kind().String()}
	switch value.Kind() {
	case luascript.KindNil:
	case luascript.KindBool:
		item.Value, _ = value.AsBool()
	case luascript.KindInt:
		number, _ := value.AsInt()
		item.Value = strconv.FormatInt(number, 10)
	case luascript.KindFloat:
		number, _ := value.AsFloat()
		item.Type = "float"
		if math.IsNaN(number) || math.IsInf(number, 0) {
			item.Value = strconv.FormatFloat(number, 'g', -1, 64)
		} else {
			item.Value = number
		}
	case luascript.KindString:
		str, _ := value.AsString()
		item.Value = str
		if !utf8.ValidString(str) {
			item.Value = base64.StdEncoding.EncodeToString([]byte(str))
			item.Encoding = "base64"
		}
	case luascript.KindList:
		list, _ := value.AsList()
		items, err := encodeValues(list)
		if err != nil {
			return encodedValue{}, err
		}
		item.Type = "list"
		item.Value = items
	case luascript.KindTable:
		fields, _ := value.AsTable()
		entries := make(map[string]encodedValue, len(fields))
		for _, key := range sortedKeys(fields) {
			if !utf8.ValidString(key) {
				return encodedValue{}, fmt.Errorf("%w: table key %q is not valid UTF-8", luascript.ErrUnsupportedValue, key)
			}
			entry, err := encodeValue(fields[key])
			if err != nil {
				return encodedValue{}, fmt.Errorf("table key %q: %w", key, err)
			}
			entries[key] = entry
		}
		item.Value = entries
	case luascript.KindHandle:
		handle, _ := value.AsHandle()
		if ref, ok := handle.Value.(fixtureHandleRef); ok {
			item.Value = map[string]string{"type": ref.Type, "id": ref.ID}
		} else {
			item.Value = map[string]string{"type": handle.Type}
		}
	default:
		return encodedValue{}, fmt.Errorf("%w: %s", luascript.ErrUnsupportedValue, value.Kind())
	}
	return item, nil
}
