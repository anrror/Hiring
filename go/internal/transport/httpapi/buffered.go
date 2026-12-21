package httpapi

import (
	"errors"
	"net/http"
)

// errRollbackResponse signals that the handler already produced an error
// response; the transaction must roll back but the response must still be sent.
var errRollbackResponse = errors.New("httpapi: rollback response")

// bufferedResponse captures a handler's output so it can be withheld until the
// tenant transaction commits. WriteHeader is ignored after the first call, as
// with http.ResponseWriter.
type bufferedResponse struct {
	header http.Header
	status int
	body   []byte
	wrote  bool
}

func (b *bufferedResponse) Header() http.Header { return b.header }

func (b *bufferedResponse) WriteHeader(status int) {
	if b.wrote {
		return
	}
	b.wrote = true
	b.status = status
}

func (b *bufferedResponse) Write(p []byte) (int, error) {
	if !b.wrote {
		b.WriteHeader(http.StatusOK)
	}
	b.body = append(b.body, p...)
	return len(p), nil
}

// flush copies the buffered response to the real writer.
func (b *bufferedResponse) flush(w http.ResponseWriter) {
	for k, vs := range b.header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	status := b.status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = w.Write(b.body)
}
