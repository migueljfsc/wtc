package wrap

import "bytes"

// lineWriter passes on what is written to it, line by line.
type lineWriter struct {
	line func(string)
	rest []byte // of a line that isn't complete
}

func (w *lineWriter) Write(p []byte) (int, error) {
	n := len(p)
	for {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			w.rest = append(w.rest, p...)
			return n, nil
		}
		w.line(string(bytes.TrimSuffix(append(w.rest, p[:i]...), []byte("\r"))))
		w.rest, p = w.rest[:0], p[i+1:]
	}
}

// flush passes on a last line without an end.
func (w *lineWriter) flush() {
	if len(w.rest) > 0 {
		w.line(string(w.rest))
		w.rest = nil
	}
}
