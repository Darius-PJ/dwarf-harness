package webread

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
)

// Request contains the client's fixed protocol headers and immutable payload.
// A POST has no GetBody, even when its payload is already in memory.
type Request struct {
	Method string
	Header http.Header
	Body   []byte
}

// Exchange performs one POST or DELETE to an explicitly listed HTTPS address.
// ctx must carry the exchange deadline. allow runs before lookup (false) and
// on the verified connection (true); only its second yes permits a write.
// After that yes even a transport failure does not prove the request unsent.
// receive may stream up to MaxBodyBytes and must not retain the reader.
func Exchange(ctx context.Context, a Address, request Request, allow func(verified bool) bool, receive func(int, http.Header, io.Reader)) *Failure {
	return reader{}.exchange(ctx, a, request, allow, receive)
}

func (r reader) exchange(ctx context.Context, a Address, request Request, allow func(bool) bool, receive func(int, http.Header, io.Reader)) *Failure {
	if _, ok := ctx.Deadline(); !ok || a.u == nil || a.site.Scheme != "https" || a.u.RawQuery != "" || a.u.ForceQuery ||
		allow == nil || receive == nil || request.Method != http.MethodPost && request.Method != http.MethodDelete {
		return &Failure{}
	}
	req := (&http.Request{
		Method: request.Method, URL: a.u, Host: a.u.Host, Close: true,
		Header: http.Header{"User-Agent": {"dwarf-harness/1"}, "Accept-Encoding": {"identity"}},
	}).WithContext(ctx)
	for name, values := range request.Header {
		if strings.EqualFold(name, "Idempotency-Key") || strings.EqualFold(name, "X-Idempotency-Key") {
			return &Failure{}
		}
		for _, v := range values {
			req.Header.Add(name, v)
		}
	}
	if len(request.Body) != 0 {
		req.Body = io.NopCloser(bytes.NewReader(request.Body))
		req.ContentLength = int64(len(request.Body))
	}
	conn, failure := r.connect(ctx, a.site, func(verified bool) *Failure {
		if ctx.Err() != nil {
			return &Failure{Cause: Unreachable, Site: a.site}
		}
		if !allow(verified) {
			return &Failure{}
		}
		return nil
	})
	if failure != nil {
		return failure
	}
	defer conn.Close()
	resp, err := roundTrip(req, conn)
	if err != nil {
		return &Failure{Cause: Unreachable, Site: a.site}
	}
	defer resp.Body.Close()
	body := &io.LimitedReader{R: resp.Body, N: MaxBodyBytes + 1}
	receive(resp.StatusCode, resp.Header, body)
	if body.N == 0 {
		return &Failure{Cause: TooLarge, Site: a.site}
	}
	return nil
}
