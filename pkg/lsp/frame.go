package lsp

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// ErrMalformedFrame reports input that is not a sequence of Content-Length
// framed messages. The stream cannot be resynchronized after it, so Serve
// stops and returns an error wrapping it.
var ErrMalformedFrame = errors.New("malformed frame")

const (
	// maxHeaderLineBytes bounds one header line, terminator included.
	maxHeaderLineBytes = 256
	// maxHeaderLines bounds the header lines of one frame.
	maxHeaderLines = 8

	contentLengthHeader = "content-length"
	// maxContentLengthDigits keeps a declared length inside an int64.
	maxContentLengthDigits = 18
)

// frameTooLargeError reports a well-formed frame whose body was skipped
// because it is longer than the message limit. The stream stays in sync.
type frameTooLargeError struct {
	length int64
	limit  int
}

func (tooLarge *frameTooLargeError) Error() string {
	return fmt.Sprintf("message is %d bytes, over the limit of %d bytes", tooLarge.length, tooLarge.limit)
}

// frameReader reads Content-Length framed message bodies. It holds at most
// one body of maxBytes in memory.
type frameReader struct {
	reader   *bufio.Reader
	maxBytes int
}

func newFrameReader(input io.Reader, maxBytes int) *frameReader {
	return &frameReader{reader: bufio.NewReaderSize(input, 4096), maxBytes: maxBytes}
}

// read returns the next body. It returns io.EOF when the input ends between
// frames, a *frameTooLargeError after skipping an oversize body, and an error
// wrapping ErrMalformedFrame for anything it cannot frame.
func (frames *frameReader) read() ([]byte, error) {
	length, err := frames.readHeader()
	if err != nil {
		return nil, err
	}
	if length > int64(frames.maxBytes) {
		if _, err := io.CopyN(io.Discard, frames.reader, length); err != nil {
			return nil, fmt.Errorf("%w: input ended inside a message body: %w", ErrMalformedFrame, unexpectedEnd(err))
		}
		return nil, &frameTooLargeError{length: length, limit: frames.maxBytes}
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(frames.reader, body); err != nil {
		return nil, fmt.Errorf("%w: input ended inside a message body: %w", ErrMalformedFrame, unexpectedEnd(err))
	}
	return body, nil
}

func (frames *frameReader) readHeader() (int64, error) {
	length := int64(-1)
	for lines := 0; ; lines++ {
		line, err := frames.readHeaderLine()
		if err != nil {
			if err != io.EOF {
				return 0, err
			}
			if lines == 0 {
				return 0, io.EOF
			}
			return 0, fmt.Errorf("%w: input ended inside a header: %w", ErrMalformedFrame, io.ErrUnexpectedEOF)
		}
		if line == "" {
			if length < 0 {
				return 0, fmt.Errorf("%w: the header has no Content-Length", ErrMalformedFrame)
			}
			return length, nil
		}
		if lines == maxHeaderLines {
			return 0, fmt.Errorf("%w: the header has more than %d lines", ErrMalformedFrame, maxHeaderLines)
		}
		name, value, found := strings.Cut(line, ":")
		if !found {
			return 0, fmt.Errorf("%w: header line %q has no colon", ErrMalformedFrame, line)
		}
		if strings.ToLower(strings.TrimSpace(name)) != contentLengthHeader {
			continue
		}
		if length >= 0 {
			return 0, fmt.Errorf("%w: the header repeats Content-Length", ErrMalformedFrame)
		}
		length, err = parseContentLength(strings.TrimSpace(value))
		if err != nil {
			return 0, err
		}
	}
}

// readHeaderLine returns one header line without its CRLF. It returns a bare
// io.EOF only when the input ends before the first byte of the line.
func (frames *frameReader) readHeaderLine() (string, error) {
	var line []byte
	for {
		character, err := frames.reader.ReadByte()
		if err != nil {
			if err == io.EOF && len(line) == 0 {
				return "", io.EOF
			}
			return "", fmt.Errorf("%w: input ended inside a header: %w", ErrMalformedFrame, unexpectedEnd(err))
		}
		if character == '\n' {
			if len(line) == 0 || line[len(line)-1] != '\r' {
				return "", fmt.Errorf("%w: a header line ends without CRLF", ErrMalformedFrame)
			}
			return string(line[:len(line)-1]), nil
		}
		if len(line) == maxHeaderLineBytes {
			return "", fmt.Errorf("%w: a header line is over %d bytes", ErrMalformedFrame, maxHeaderLineBytes)
		}
		line = append(line, character)
	}
}

func parseContentLength(value string) (int64, error) {
	if value == "" || len(value) > maxContentLengthDigits {
		return 0, fmt.Errorf("%w: Content-Length %q is not a supported length", ErrMalformedFrame, value)
	}
	for index := 0; index < len(value); index++ {
		if value[index] < '0' || value[index] > '9' {
			return 0, fmt.Errorf("%w: Content-Length %q is not a decimal number", ErrMalformedFrame, value)
		}
	}
	length, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: Content-Length %q is not a supported length", ErrMalformedFrame, value)
	}
	return length, nil
}

func unexpectedEnd(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// writeFrame writes one framed message with a single Write call, so a frame
// is never interleaved with another writer's output.
func writeFrame(output io.Writer, body []byte) error {
	frame := make([]byte, 0, len(body)+32)
	frame = append(frame, "Content-Length: "...)
	frame = strconv.AppendInt(frame, int64(len(body)), 10)
	frame = append(frame, "\r\n\r\n"...)
	frame = append(frame, body...)
	_, err := output.Write(frame)
	return err
}
