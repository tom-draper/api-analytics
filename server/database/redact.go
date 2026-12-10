package database

import (
	"io"
	"regexp"
)

// uuidPattern matches API keys and user IDs, both of which grant access to a
// user's data and so must never be written to logs in full.
var uuidPattern = regexp.MustCompile(`(?i)\b([0-9a-f]{8})-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)

// RedactingWriter wraps w so that every UUID written through it is cut to its
// first 8 hex characters. That prefix is enough to correlate log lines for one
// user but leaves 96 unknown bits, so a leaked log can't be used to read
// anyone's data. It expects whole log lines per Write, as zerolog produces.
func RedactingWriter(w io.Writer) io.Writer {
	return redactingWriter{w: w}
}

type redactingWriter struct {
	w io.Writer
}

func (r redactingWriter) Write(p []byte) (int, error) {
	if _, err := r.w.Write(uuidPattern.ReplaceAll(p, []byte("${1}-****"))); err != nil {
		return 0, err
	}
	return len(p), nil
}
