package submit

import (
	"errors"
	"io"

	"felis.lolicon.best/internal/build"
)

// contextCheck passes an archive through and fails the final read when build.CheckContext refuses it, so stores roll back.
type contextCheck struct {
	r       io.Reader
	pipe    *io.PipeWriter
	done    chan struct{}
	refusal error
}

// newContextCheck starts a checking goroutine that ends with Close.
func newContextCheck(r io.Reader) *contextCheck {
	pr, pw := io.Pipe()
	c := &contextCheck{r: r, pipe: pw, done: make(chan struct{})}
	go func() {
		defer close(c.done)
		if c.refusal = build.CheckContext(pr); c.refusal != nil {
			pr.Close()
			return
		}
		_, _ = io.Copy(io.Discard, pr)
	}()
	return c
}

func (c *contextCheck) Close() error { return c.pipe.Close() }

func (c *contextCheck) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		if _, refused := c.pipe.Write(p[:n]); refused != nil && err == nil {
			err = readToEnd(c.r)
		}
	}
	if !errors.Is(err, io.EOF) {
		return n, err
	}
	c.pipe.Close()
	<-c.done
	if c.refusal != nil {
		return n, c.refusal
	}
	return n, io.EOF
}

// readToEnd returns io.EOF, or the error that a damaged or oversize source ends with.
func readToEnd(r io.Reader) error {
	if _, err := io.Copy(io.Discard, r); err != nil {
		return err
	}
	return io.EOF
}
